package scyllastore

import (
	"context"
	"time"

	"github.com/BAN1ce/skyTree/pkg/metric"

	"github.com/gocql/gocql"
)

var errNotFound = gocql.ErrNotFound

type cqlSession interface {
	Query(stmt string, values ...any) cqlQuery
	ExecuteBatchCAS(ctx context.Context, statements []cqlBatchStatement) (bool, error)
	Close()
}

// cqlBatchStatement 描述 conditional batch 中的一条 CQL 及其绑定参数。
// 调用方必须确保所有语句属于同一张表、同一分区；Scylla 不允许带条件 batch 跨表。
type cqlBatchStatement struct {
	Query  string
	Values []any
}

type cqlQuery interface {
	RoutingKey([]byte) cqlQuery
	WithContext(ctx context.Context) cqlQuery
	Exec() error
	Scan(dest ...any) error
	Iter() cqlIter
	MapScanCAS(dest map[string]any) (bool, error)
}

type cqlIter interface {
	Scan(dest ...any) bool
	Close() error
}

type gocqlSession struct {
	session *gocql.Session
	// Each conditional write starts a Paxos round. Share one admission budget
	// across queue, cursor, handshake and session transactions on this node.
	conditional chan struct{}
}

func (s *gocqlSession) Query(stmt string, values ...any) cqlQuery {
	return &gocqlQuery{query: s.session.Query(stmt, values...), session: s, ctx: context.Background()}
}

func (s *gocqlSession) acquire(ctx context.Context) error {
	// A cancelled request must not randomly win a ready channel send.
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case s.conditional <- struct{}{}:
		return nil
	default:
	}
	metric.ConditionalWaiting.Inc()
	defer metric.ConditionalWaiting.Dec()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case s.conditional <- struct{}{}:
		if err := ctx.Err(); err != nil {
			s.release()
			return err
		}
		return nil
	}
}

func (s *gocqlSession) release() { <-s.conditional }

// Both query and batch LWTs draw from the same budget. Keep the permit
// through iter.Close, which can still report an ambiguous write failure.
func (s *gocqlSession) runConditional(ctx context.Context, execute func() (bool, error)) (applied bool, err error) {
	start := time.Now()
	if err = s.acquire(ctx); err != nil {
		metric.ConditionalResults.WithLabelValues("cancelled").Inc()
		return false, err
	}
	granted := time.Now()
	metric.ConditionalActive.Inc()
	defer func() {
		s.release()
		metric.ConditionalActive.Dec()
		metric.ConditionalHold.Observe(time.Since(granted).Seconds())
	}()
	metric.ConditionalWait.Observe(granted.Sub(start).Seconds())
	applied, err = execute()
	outcome := "applied"
	if err != nil {
		outcome = "error"
	} else if !applied {
		outcome = "rejected"
	}
	metric.ConditionalResults.WithLabelValues(outcome).Inc()
	return applied, err
}

// ExecuteBatchCAS 使用 logged batch 执行单分区 LWT，并返回条件是否应用。
// iter.Close 同样可能报告服务端错误，因此必须合并到最终返回值，不能只检查执行调用。
func (s *gocqlSession) ExecuteBatchCAS(ctx context.Context, statements []cqlBatchStatement) (bool, error) {
	return s.runConditional(ctx, func() (bool, error) {
		batch := s.session.NewBatch(gocql.LoggedBatch).WithContext(ctx)
		for _, statement := range statements {
			batch.Query(statement.Query, statement.Values...)
		}
		applied, iter, err := s.session.MapExecuteBatchCAS(batch, map[string]any{})
		if iter != nil {
			if closeErr := iter.Close(); err == nil {
				err = closeErr
			}
		}
		return applied, err
	})
}

func (s *gocqlSession) Close() {
	if s == nil || s.session == nil {
		return
	}
	s.session.Close()
}

type gocqlQuery struct {
	query   *gocql.Query
	session *gocqlSession
	ctx     context.Context
}

func (q *gocqlQuery) WithContext(ctx context.Context) cqlQuery {
	q.ctx = ctx
	q.query = q.query.WithContext(ctx)
	return q
}

func (q *gocqlQuery) RoutingKey(key []byte) cqlQuery {
	q.query = q.query.RoutingKey(key)
	return q
}

func (q *gocqlQuery) Exec() error {
	return q.query.Exec()
}

func (q *gocqlQuery) Scan(dest ...any) error {
	return q.query.Scan(dest...)
}

func (q *gocqlQuery) Iter() cqlIter {
	return q.query.Iter()
}

func (q *gocqlQuery) MapScanCAS(dest map[string]any) (bool, error) {
	return q.session.runConditional(q.ctx, func() (bool, error) {
		return q.query.MapScanCAS(dest)
	})
}
