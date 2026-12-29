package scyllastore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/BAN1ce/skyTree/config"
	brokerstore "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"
	"github.com/gocql/gocql"
)

const defaultBucketDuration = time.Hour

type StoreOptions struct {
	schemaInitializer uint64
	BucketDuration    time.Duration
}

type Option func(*StoreOptions)

type DeliveryQueueStore struct {
	verifyOnly     bool
	raftQueue      bool
	shards         []*queueBatcher
	sessions       brokerstore.DeliverySessionReader
	keyspace       string
	writers        appendWriters
	hints          queueHints
	cleanup        *progressCleaner
	receiptTTL     time.Duration
	session        cqlSession
	bucketDuration time.Duration
}

var _ brokerstore.DeliveryQueueStore = (*DeliveryQueueStore)(nil)
var _ brokerstore.DeliveryBacklogSummaryStore = (*DeliveryQueueStore)(nil)
var _ brokerstore.SharedSubscriptionStore = (*DeliveryQueueStore)(nil)
var _ brokerstore.ClientStateTransitionStore = (*DeliveryQueueStore)(nil)

// WithSchemaInitializer 指定由其他节点建表，本节点只等待读取完整结构。
func WithSchemaInitializer(id uint64) Option {
	return func(o *StoreOptions) { o.schemaInitializer = id }
}

func WithBucketDuration(bucketDuration time.Duration) Option {
	return func(o *StoreOptions) {
		if bucketDuration > 0 {
			o.BucketDuration = bucketDuration
		}
	}
}

func conditionalWriteLimit(configured, connections int) int {
	if configured > 0 {
		return configured
	}
	return max(1, connections)
}

func NewDeliveryQueueStore(cfg config.Cassandra, opts ...Option) (*DeliveryQueueStore, error) {
	return NewDeliveryQueueStoreWithContext(context.Background(), cfg, opts...)
}

func NewDeliveryQueueStoreWithContext(ctx context.Context, cfg config.Cassandra, opts ...Option) (*DeliveryQueueStore, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.ConditionalWriteLimit < 0 {
		return nil, fmt.Errorf("conditional_write_limit must be non-negative")
	}
	if len(cfg.Hosts) == 0 {
		return nil, fmt.Errorf("scylla hosts is empty")
	}
	if cfg.Keyspace == "" {
		return nil, fmt.Errorf("scylla keyspace is empty")
	}
	if cfg.Port == 0 {
		cfg.Port = 9042
	}

	cluster := gocql.NewCluster(cfg.Hosts...)
	cluster.Port = cfg.Port
	cluster.Keyspace = cfg.Keyspace
	cluster.Consistency = gocql.Quorum
	cluster.Timeout = cfg.Timeout
	cluster.ConnectTimeout = cfg.ConnectTimeout
	if cfg.NumConns > 0 {
		cluster.NumConns = cfg.NumConns
	}
	if cfg.Username != "" {
		cluster.Authenticator = gocql.PasswordAuthenticator{
			Username: cfg.Username,
			Password: cfg.Password,
		}
	}
	cluster.PoolConfig.HostSelectionPolicy = gocql.TokenAwareHostPolicy(gocql.RoundRobinHostPolicy())

	session, err := cluster.CreateSession()
	if err != nil {
		return nil, fmt.Errorf("create scylla session: %w", err)
	}
	options := newStoreOptions(opts...)
	store := newStoreWithSession(&gocqlSession{session: session, conditional: make(chan struct{}, conditionalWriteLimit(cfg.ConditionalWriteLimit, cluster.NumConns))}, options)
	store.keyspace = cfg.Keyspace
	store.raftQueue = cfg.RaftQueue
	store.verifyOnly = !cfg.AutoCreateTable || options.schemaInitializer != 0
	if cfg.AutoCreateTable {
		budget := schemaInitTimeout(cfg)
		// 建表节点分别为队列表和正文表分配初始化时限。等待节点需要覆盖两个阶段。
		if options.schemaInitializer != 0 {
			budget *= 2
		}
		schemaCtx, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		if options.schemaInitializer != 0 {
			err = store.waitForDeliverySchema(schemaCtx, options.schemaInitializer)
			if err == nil {
				err = session.AwaitSchemaAgreement(schemaCtx)
			}
		} else {
			err = store.EnsureDeliverySchema(schemaCtx)
		}
		if err != nil {
			session.Close()
			return nil, fmt.Errorf("ensure scylla delivery schema: %w", err)
		}
	} else if err := store.verifyDeliverySchema(ctx); err != nil {
		session.Close()
		return nil, err
	}
	store.cleanup = startProgressCleaner(store.session)
	return store, nil
}

// system_schema 和版本查询可能命中不同的副本。只重试版本表尚未传播的错误，
// 不能将其他无效查询、权限错误或版本冲突当作启动中的正常状态。
func pendingSchema(err error) bool {
	if errors.Is(err, errNotFound) {
		return true
	}
	var request gocql.RequestError
	return errors.As(err, &request) && request.Code() == gocql.ErrCodeInvalid &&
		strings.EqualFold(request.Message(), "unconfigured table delivery_schema_version")
}

// 仅等待尚未创建的表或版本行，权限错误、版本冲突等必须直接返回。
func (s *DeliveryQueueStore) waitForDeliverySchema(ctx context.Context, initializer uint64) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := s.verifyDeliverySchema(ctx)
		if !pendingSchema(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for delivery schema from node %d (%v): %w", initializer, err, ctx.Err())
		case <-ticker.C:
		}
	}
}

func (s *DeliveryQueueStore) verifyTable(ctx context.Context, table string) error {
	var name string
	err := s.session.Query("SELECT table_name FROM system_schema.tables WHERE keyspace_name=? AND table_name=?", s.keyspace, table).WithContext(ctx).Scan(&name)
	if err != nil {
		return fmt.Errorf("verify delivery table %s: %w", table, err)
	}
	return nil
}

// A marker alone cannot prove that every DDL statement has completed.
func (s *DeliveryQueueStore) verifyDeliverySchema(ctx context.Context) error {
	if err := s.verifyTable(ctx, "delivery_schema_version"); err != nil {
		return err
	}
	version, err := s.readDeliverySchemaVersion(ctx)
	if err != nil {
		return fmt.Errorf("read delivery schema version: %w", err)
	}
	if version == 0 {
		return fmt.Errorf("delivery schema version: %w", errNotFound)
	}
	if version != s.schemaVersion() {
		return fmt.Errorf("delivery schema version %d, expected %d", version, s.schemaVersion())
	}
	for _, table := range []string{"delivery_queue", "share_group_task_state", "publish_plan", "share_group_cursor", "message_body"} {
		if err := s.verifyTable(ctx, table); err != nil {
			return err
		}
	}
	return nil
}

func newStoreOptions(opts ...Option) StoreOptions {
	options := StoreOptions{BucketDuration: defaultBucketDuration}
	for _, opt := range opts {
		opt(&options)
	}
	if options.BucketDuration <= 0 {
		options.BucketDuration = defaultBucketDuration
	}
	return options
}

func newStoreWithSession(session cqlSession, options StoreOptions) *DeliveryQueueStore {
	if options.BucketDuration <= 0 {
		options.BucketDuration = defaultBucketDuration
	}
	return &DeliveryQueueStore{
		hints:   newQueueHints(),
		session: session, receiptTTL: 24 * time.Hour,
		bucketDuration: options.BucketDuration,
	}
}

func (s *DeliveryQueueStore) Close() error {
	if s == nil || s.session == nil {
		return nil
	}
	for _, shard := range s.shards {
		shard.close()
	}
	if s.cleanup != nil {
		s.cleanup.stop()
	}
	s.session.Close()
	return nil
}

func (s *DeliveryQueueStore) EnsureDeliverySchema(ctx context.Context) error {
	if s == nil || s.session == nil {
		return fmt.Errorf("scylla session is nil")
	}
	// 运行时装配还会再次调用 EnsureDeliverySchema，等待节点始终只读。
	if s.verifyOnly {
		return s.verifyDeliverySchema(ctx)
	}
	if err := s.session.Query(deliverySchemaMarkerStatement).WithContext(ctx).Exec(); err != nil {
		return fmt.Errorf("ensure delivery schema marker: %w", err)
	}
	version, err := s.readDeliverySchemaVersion(ctx)
	if err != nil {
		return fmt.Errorf("read delivery schema version: %w", err)
	}
	if version != 0 && version != s.schemaVersion() {
		return fmt.Errorf("unsupported delivery schema %d: use a fresh keyspace", version)
	}
	if version == 0 {
		for _, table := range []string{"delivery_queue", "share_group_task_state", "publish_plan", "client_delivery_task"} {
			var name string
			err := s.session.Query("SELECT table_name FROM system_schema.tables WHERE keyspace_name=? AND table_name=?", s.keyspace, table).WithContext(ctx).Scan(&name)
			if errors.Is(err, errNotFound) {
				continue
			}
			if err != nil {
				return fmt.Errorf("inspect delivery schema: %w", err)
			}
			// Another node may have initialized the same empty keyspace concurrently.
			version, err = s.readDeliverySchemaVersion(ctx)
			if err != nil {
				return err
			}
			if version != s.schemaVersion() {
				return fmt.Errorf("unversioned table %s: use a fresh keyspace", name)
			}
			break
		}
		if version == 0 {
			ok, err := s.session.Query(`INSERT INTO delivery_schema_version (name,version,updated_at) VALUES (?,?,?) IF NOT EXISTS`, deliverySchemaVersionName, s.schemaVersion(), time.Now().UTC()).WithContext(ctx).MapScanCAS(map[string]any{})
			if err != nil {
				return fmt.Errorf("initialize schema version: %w", err)
			}
			if !ok {
				version, err = s.readDeliverySchemaVersion(ctx)
				if err != nil {
					return err
				}
				if version != s.schemaVersion() {
					return fmt.Errorf("concurrent schema version %d", version)
				}
			}
		}
	}
	for _, stmt := range deliverySchemaStatements {
		if err := s.session.Query(stmt).WithContext(ctx).Exec(); err != nil {
			return fmt.Errorf("ensure delivery schema: %w", err)
		}
	}
	return nil
}

func (s *DeliveryQueueStore) EnsureSchema(ctx context.Context) error {
	return s.EnsureDeliverySchema(ctx)
}

func bucketStartNano(ts time.Time, bucketDuration time.Duration) int64 {
	if bucketDuration <= 0 {
		bucketDuration = defaultBucketDuration
	}
	return ts.Truncate(bucketDuration).UnixNano()
}

func schemaInitTimeout(cfg config.Cassandra) time.Duration {
	if cfg.ConnectTimeout > 0 {
		return cfg.ConnectTimeout
	}
	if cfg.Timeout > 0 {
		return cfg.Timeout
	}
	return 10 * time.Second
}

func parseConsistency(v string) gocql.Consistency {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "ANY":
		return gocql.Any
	case "ONE":
		return gocql.One
	case "TWO":
		return gocql.Two
	case "THREE":
		return gocql.Three
	case "QUORUM":
		return gocql.Quorum
	case "ALL":
		return gocql.All
	case "LOCAL_QUORUM":
		return gocql.LocalQuorum
	case "EACH_QUORUM":
		return gocql.EachQuorum
	case "LOCAL_ONE":
		return gocql.LocalOne
	default:
		return gocql.LocalQuorum
	}
}

const (
	currentDeliverySchemaVersion = 4
	deliverySchemaVersionName    = "delivery_metadata"
)

const deliverySchemaMarkerStatement = `CREATE TABLE IF NOT EXISTS delivery_schema_version (
  name text PRIMARY KEY,
  version int,
  updated_at timestamp
)`

func (s *DeliveryQueueStore) readDeliverySchemaVersion(ctx context.Context) (int, error) {
	var version int
	err := s.session.Query(`SELECT version FROM delivery_schema_version WHERE name = ? LIMIT 1`, deliverySchemaVersionName).WithContext(ctx).Scan(&version)
	if errors.Is(err, errNotFound) {
		return 0, nil
	}
	return version, err
}

var deliverySchemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS publish_plan (shard int,owner bigint,id uuid,body blob,PRIMARY KEY ((shard),owner,id))`,
	`CREATE TABLE IF NOT EXISTS delivery_queue (
 client_id text, kind text, epoch bigint, seq bigint, task_key text,
 current_epoch bigint, active boolean, tail bigint, ack bigint, body blob,
 PRIMARY KEY ((client_id),kind,epoch,seq,task_key))`,
	`CREATE TABLE IF NOT EXISTS share_group_cursor (
  share_group text PRIMARY KEY,
  last_processed_ts_nano bigint,
  last_processed_task_id uuid,
  leader_node_id bigint,
  last_renewal timestamp
)`,
	// 共享任务使用一张统一表保存三类逻辑行：
	//   row_kind=task：canonical 状态；
	//   row_kind=status_*：按状态恢复扫描的索引；
	//   row_kind=message：MessageID 幂等索引。
	// 三类行共享 ((share_group, shard)) 分区，满足 Scylla conditional batch
	// “同表、同分区”的限制，避免 canonical 与索引出现半状态。
	`CREATE TABLE IF NOT EXISTS share_group_task_state (
  share_group text,
  shard int,
  row_kind text,
  lookup_id uuid,
  task_id uuid,
  status text,
  ts_nano bigint,
  topic_filter text, generation bigint,expires bigint,
  message_id uuid,
  publish_qos int,
  publisher_client text,
  delivery_qos int,
  subscription_ids text,
  winner_no_local boolean,
  winner_rap boolean,
  assigned_client_id text,
  assigned_owner_node_id bigint, assigned_epoch bigint,
  processed_at_nano bigint,
  PRIMARY KEY ((share_group, shard), row_kind, lookup_id)
)`,
}

func statusString(status sharedsubscription.TaskStatus) string {
	if status == "" {
		return string(sharedsubscription.TaskStatusPending)
	}
	return string(status)
}

func (s *DeliveryQueueStore) schemaVersion() int {
	if s.raftQueue {
		return 5
	}
	return currentDeliverySchemaVersion
}
