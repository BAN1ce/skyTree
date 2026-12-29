package scyllastore

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"syscall"
	"time"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/gocql/gocql"
	"github.com/google/uuid"
)

// The plan shard is the Paxos contention boundary. Distribute independent
// publisher handshakes separately from the shared queue index.
const planShardCount = 256

func planShard(id uuid.UUID) int { return int(crc32.ChecksumIEEE(id[:]) % planShardCount) }

// The receipt and its pending row must be in the same table and partition.
// A receipt survives completion so that a repeated PUBREL cannot route again.
func (s *DeliveryQueueStore) CommitPlan(ctx context.Context, node uint64, id uuid.UUID, body []byte, freshQoS1ID bool) (bool, error) {
	shard := planShard(id)
	key := mustCQLUUID(id)
	// A new UUID has exactly one writer. The receipt and pending index
	// are still one atomic partition mutation, without a Paxos round.
	if freshQoS1ID {
		err := retryPlanMutation(ctx, func() error {
			return s.session.Query(`BEGIN UNLOGGED BATCH
  INSERT INTO publish_plan (shard,owner,id,body) VALUES (?, -1, ?, ?) USING TTL ?;
  INSERT INTO publish_plan (shard,owner,id,body) VALUES (?,?,?,?);
  APPLY BATCH`, shard, key, []byte{1}, int(s.receiptTTL/time.Second), shard, int64(node), key, body).WithContext(ctx).Exec()
		})
		return err == nil, err
	}
	return s.session.ExecuteBatchCAS(ctx, []cqlBatchStatement{
		{Query: "INSERT INTO publish_plan (shard,owner,id,body) VALUES (?, -1, ?, ?) IF NOT EXISTS USING TTL ?", Values: []any{shard, key, []byte{1}, int(s.receiptTTL / time.Second)}},
		{Query: "INSERT INTO publish_plan (shard,owner,id,body) VALUES (?,?,?,?)", Values: []any{shard, int64(node), key, body}},
	})
}
func (s *DeliveryQueueStore) HasPlan(ctx context.Context, id uuid.UUID) (bool, error) {
	var b []byte
	err := s.session.Query("SELECT body FROM publish_plan WHERE shard=? AND owner=-1 AND id=?", planShard(id), mustCQLUUID(id)).WithContext(ctx).Scan(&b)
	if errors.Is(err, errNotFound) {
		return false, nil
	}
	return err == nil, err
}
func (s *DeliveryQueueStore) FinishPlan(ctx context.Context, node uint64, id uuid.UUID) error {
	return retryPlanMutation(ctx, func() error {
		return s.session.Query("DELETE FROM publish_plan WHERE shard=? AND owner=? AND id=?", planShard(id), int64(node), mustCQLUUID(id)).WithContext(ctx).Exec()
	})
}

// Retry only a fresh plan before scheduling, or deletion of that exact plan.
// Replaying an existing plan's INSERT could overwrite a newer checkpoint.
// Never retry a conditional claim here: the caller must resolve its receipt.
func retryPlanMutation(ctx context.Context, write func() error) error {
	const attempts = 4
	for n := 1; ; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := write()
		if !transientPlanError(err) {
			return err
		}
		if n == attempts {
			return fmt.Errorf("%w: plan mutation: %w", persistence.ErrRetryable, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond << (n - 1)):
		}
	}
}

func transientPlanError(err error) bool {
	return persistence.IsRetryable(err) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, gocql.ErrConnectionClosed) ||
		errors.Is(err, gocql.ErrNoConnections) || errors.Is(err, gocql.ErrTimeoutNoResponse)

}
func (s *DeliveryQueueStore) PendingPlans(ctx context.Context, node uint64, visit func([]byte) error) error {
	for shard := 0; shard < planShardCount; shard++ {
		it := s.session.Query("SELECT body FROM publish_plan WHERE shard=? AND owner=?", shard, int64(node)).WithContext(ctx).Iter()
		var body []byte
		for it.Scan(&body) {
			if err := visit(body); err != nil {
				return errors.Join(err, it.Close())
			}
		}
		if err := it.Close(); err != nil {
			return err
		}
	}
	return nil
}
func (s *DeliveryQueueStore) SetReceiptTTL(ttl time.Duration) {
	if ttl > 0 {
		s.receiptTTL = ttl
	}
}

func (s *DeliveryQueueStore) CheckpointPlan(ctx context.Context, node uint64, id uuid.UUID, b []byte) error {
	ok, err := s.session.Query("UPDATE publish_plan SET body=? WHERE shard=? AND owner=? AND id=? IF EXISTS", b, planShard(id), int64(node), mustCQLUUID(id)).WithContext(ctx).MapScanCAS(map[string]any{})
	if err == nil && !ok {
		return errors.New("pending plan already released")
	}
	return err
}
func (s *DeliveryQueueStore) PendingPlan(ctx context.Context, node uint64, id uuid.UUID) ([]byte, error) {
	var b []byte
	err := s.session.Query("SELECT body FROM publish_plan WHERE shard=? AND owner=? AND id=?", planShard(id), int64(node), mustCQLUUID(id)).WithContext(ctx).Scan(&b)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	return b, err
}
