package factory

import (
	"context"
	"fmt"
	"time"

	"github.com/BAN1ce/skyTree/config"
	brokerstore "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	raft2 "github.com/BAN1ce/skyTree/pkg/cluster/raft"
	"github.com/BAN1ce/skyTree/pkg/storage/delivery/combined"
	messagepayload_badger "github.com/BAN1ce/skyTree/pkg/storage/delivery/messagepayload/badger"
	messagepayload_cqlstore "github.com/BAN1ce/skyTree/pkg/storage/delivery/messagepayload/cqlstore"
	metadata_badgerstore "github.com/BAN1ce/skyTree/pkg/storage/delivery/metadata/badgerstore"
	metadata_scyllastore "github.com/BAN1ce/skyTree/pkg/storage/delivery/metadata/scyllastore"
)

// 同一空库只允许一个初始成员执行 DDL。不能随 Raft 选主变化切换建表者，
// 否则两个协调节点可能给同名表分配不同的 ID。已有库不依赖该节点在线。
func schemaInitializer(c config.Cluster) uint64 {
	var first uint64
	for id := range c.Member {
		if id > 0 && (first == 0 || id < first) {
			first = id
		}
	}
	return first
}

func waitForInitializer(cfg config.AppConfig, cluster *raft2.Cluster) bool {
	// 独立的 schema 管理入口没有运行中的 Raft 集群。
	return cluster != nil && cfg.Cluster.Enable && cfg.Storage.Cassandra.AutoCreateTable &&
		cfg.Cluster.LocalNodeID != schemaInitializer(cfg.Cluster)
}

func BuildMessagePayloadStore(cfg config.AppConfig, cluster *raft2.Cluster) (brokerstore.MessagePayloadStore, error) {
	return BuildMessagePayloadStoreWithContext(context.Background(), cfg, cluster)
}

func BuildMessagePayloadStoreWithContext(ctx context.Context, cfg config.AppConfig, cluster *raft2.Cluster) (brokerstore.MessagePayloadStore, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.Storage.Cassandra.RaftQueue && !cfg.Cluster.Enable {
		return nil, fmt.Errorf("raft_queue requires cluster mode")
	}
	spec, err := cfg.ResolveClientDeliverySpec()
	if err != nil {
		return nil, err
	}
	ttl := messagePayloadTTL(cfg)
	switch spec.PayloadType {
	case config.ClientDeliveryPayloadTypeScylla:
		if waitForInitializer(cfg, cluster) {
			cfg.Storage.Cassandra.AutoCreateTable = false
		}
		return messagepayload_cqlstore.NewMessagePayloadStoreWithContext(ctx, cfg.Storage.Cassandra, ttl)
	case config.ClientDeliveryPayloadTypeSingleNodeBadger:
		return messagepayload_badger.NewMessagePayloadStore(cfg.Storage.Badger.Path, cfg.Cluster.LocalNodeID, ttl)
	default:
		return nil, fmt.Errorf(
			"unsupported payload store type=%q (supported: %s, %s)",
			spec.PayloadType,
			config.ClientDeliveryPayloadTypeSingleNodeBadger,
			config.ClientDeliveryPayloadTypeScylla,
		)
	}
}

func messagePayloadTTL(cfg config.AppConfig) time.Duration {
	if cfg.Storage.MessageExpired <= 0 {
		return 0
	}
	ttl := time.Duration(cfg.Storage.MessageExpired) * 24 * time.Hour
	sessionMax := cfg.Broker.Limits.SessionExpiryMaxSeconds
	if sessionMax == 0 {
		return ttl
	}
	sessionTTL := time.Duration(sessionMax) * time.Second
	if ttl <= 0 || ttl < sessionTTL {
		return sessionTTL
	}
	return ttl
}

func BuildDeliveryMetadataStore(cfg config.AppConfig, cluster *raft2.Cluster) (brokerstore.DeliveryQueueStore, error) {
	return BuildDeliveryMetadataStoreWithContext(context.Background(), cfg, cluster)
}

func BuildDeliveryMetadataStoreWithContext(ctx context.Context, cfg config.AppConfig, cluster *raft2.Cluster) (brokerstore.DeliveryQueueStore, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	spec, err := cfg.ResolveClientDeliverySpec()
	if err != nil {
		return nil, err
	}
	switch spec.QueueType {
	case config.ClientDeliveryQueueTypeScylla:
		// Scylla 是当前 delivery metadata 的分布式后端：多个 broker 节点共享
		// task/cursor/share-group 状态，并依赖 StateEpoch fence 隔离旧连接。
		opts := []metadata_scyllastore.Option{metadata_scyllastore.WithBucketDuration(cfg.Storage.DeliveryQueue.BucketDuration)}
		if waitForInitializer(cfg, cluster) {
			opts = append(opts, metadata_scyllastore.WithSchemaInitializer(schemaInitializer(cfg.Cluster)))
		}
		db, err := metadata_scyllastore.NewDeliveryMetadataStoreWithContext(ctx, cfg.Storage.Cassandra, opts...)
		if err != nil {
			return nil, err
		}
		// delivery-schema uses a nil cluster only to initialize or verify DDL.
		if cfg.Storage.Cassandra.RaftQueue && cluster != nil {
			if err = db.StartQueueShards(cluster, cfg.Cluster); err != nil {
				_ = db.Close()
				return nil, err
			}
		}
		return db, nil
	case config.ClientDeliveryQueueTypeSingleNodeBadger:
		// Badger 只用于 cluster.enable=false 的单节点模式；配置校验会拒绝集群模式，
		// 避免多个 broker 节点各自持有不可见的本地 delivery queue。
		return metadata_badgerstore.NewLocalDeliveryMetadataStore(cfg.Storage.Badger.Path, cfg.Cluster.LocalNodeID)
	default:
		return nil, fmt.Errorf(
			"unsupported delivery queue store type=%q (supported: %s, %s)",
			spec.QueueType,
			config.ClientDeliveryQueueTypeSingleNodeBadger,
			config.ClientDeliveryQueueTypeScylla,
		)
	}
}

func BuildClientDeliveryStore(cfg config.AppConfig, cluster *raft2.Cluster) (brokerstore.ClientDeliveryStore, error) {
	return BuildClientDeliveryStoreWithContext(context.Background(), cfg, cluster)
}

func BuildClientDeliveryStoreWithContext(ctx context.Context, cfg config.AppConfig, cluster *raft2.Cluster) (brokerstore.ClientDeliveryStore, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Resolve first so misconfiguration is rejected early with a clear message.
	if _, err := cfg.ResolveClientDeliverySpec(); err != nil {
		return nil, err
	}

	metadataStore, err := BuildDeliveryMetadataStoreWithContext(ctx, cfg, cluster)
	if err != nil {
		return nil, err
	}
	if journal, ok := metadataStore.(interface{ SetReceiptTTL(time.Duration) }); ok {
		journal.SetReceiptTTL(messagePayloadTTL(cfg))
	}
	payload, err := BuildMessagePayloadStoreWithContext(ctx, cfg, cluster)
	if err != nil {
		return nil, err
	}

	s, err := combined.NewClientDeliveryStoreWithRetention(metadataStore, payload, messagePayloadTTL(cfg))
	if err != nil {
		return nil, err
	}
	return s, nil
}
