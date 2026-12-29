package scyllastore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"time"

	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/metric"
)

func (s *DeliveryQueueStore) propose(ctx context.Context, c queueCommand) (queueResult, error) {
	if len(s.shards) == 0 {
		return queueResult{}, errors.New("missing delivery raft shards")
	}
	shard := crc32.ChecksumIEEE([]byte(c.Client)) % uint32(len(s.shards))
	return s.shards[shard].submit(ctx, c)
}

// Return the last QUORUM-confirmed projection or zero on cache miss.
// A DB read alone cannot certify that the last write reached quorum.
func (s *DeliveryQueueStore) projectionBase(ctx context.Context, key progressKey) (tail int64, create bool, err error) {
	if v, ok := s.hints.tails.Get(key); ok {
		return v.(int64), false, nil
	}
	start := time.Now()
	h, err := s.head(ctx, key.client)
	metric.ObserveEnqueueStage("scylla_head", start)
	if err != nil && !errors.Is(err, errNotFound) {
		return 0, false, err
	}
	if h.epoch > key.epoch || h.epoch == key.epoch && !h.active {
		return 0, false, store.ErrDeliveryStateStale
	}
	if h.epoch == key.epoch {
		return 0, false, nil
	}
	if s.sessions == nil {
		return 0, false, errors.New("missing authoritative session reader")
	}
	session, err := s.currentEpoch(ctx, key.client, key.epoch)
	if err != nil {
		return 0, false, err
	}
	if session.GetSessionExpiryInterval() != 0 {
		return 0, false, errors.New("persistent queue activation pending")
	}
	return 0, true, nil
}

// Check identity AFTER choosing the expected tail. Any intervening append
// changes that tail and forces a retry. A marker ahead of our proven prefix
// may come from a timed-out write, so ask Raft for its canonical decision.
func (s *DeliveryQueueStore) alreadyProjected(ctx context.Context, t store.DeliveryTask, tail int64) (bool, error) {
	if tail == 0 {
		return false, nil
	}
	defer metric.ObserveEnqueueStage("scylla_seen", time.Now())
	var seen int64
	err := s.session.Query("SELECT tail FROM delivery_queue WHERE client_id=? AND kind='seen' AND epoch=? AND seq=0 AND task_key=?", t.ClientID, t.StateEpoch, t.TaskID.String()).WithContext(ctx).Scan(&seen)
	if errors.Is(err, errNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if seen <= 0 || seen > tail {
		return false, nil
	}
	_, err = s.activeHead(ctx, t.ClientID, t.StateEpoch)
	return err == nil, err
}

func (s *DeliveryQueueStore) raftAppend(ctx context.Context, t store.DeliveryTask) (store.DeliveryAppendStatus, error) {
	if t.StateEpoch == 0 {
		return 0, errors.New("missing delivery epoch")
	}
	defer metric.ObserveEnqueueStage("writer_service", time.Now())
	status, err := s.commitTask(ctx, t)
	if errors.Is(err, store.ErrDeliveryStateStale) {
		return store.DeliveryAppendStale, err
	}
	if err != nil {
		return 0, fmt.Errorf("%w: project queue task: %w", store.ErrRetryable, err)
	}
	return status, nil
}

// A different writer may have committed and then failed before projection.
// Complete its immutable decision before allowing a later sequence.
func (s *DeliveryQueueStore) commitTask(ctx context.Context, t store.DeliveryTask) (store.DeliveryAppendStatus, error) {
	key := progressKey{t.ClientID, t.StateEpoch}
	for attempt := 0; attempt < queueAttempts; attempt++ {
		tail, create, err := s.projectionBase(ctx, key)
		if err != nil {
			return 0, err
		}
		duplicate, err := s.alreadyProjected(ctx, t, tail)
		if err != nil {
			return 0, err
		}
		if duplicate {
			return store.DeliveryAppendDuplicate, nil
		}
		t.Seq = tail + 1
		body, err := json.Marshal(t)
		if err != nil {
			return 0, err
		}
		submitted := time.Now()
		r, err := s.propose(ctx, queueCommand{Kind: queueAppend, Client: key.client, Epoch: key.epoch, Expected: tail, Create: create, ID: t.TaskID, Body: body})
		metric.ObserveEnqueueStage("raft_submit", submitted)
		if err != nil {
			return 0, err
		}
		if r.Code == queueStale {
			return store.DeliveryAppendStale, store.ErrDeliveryStateStale
		}
		if r.Code == queueInvalid || r.Head.Epoch != key.epoch || !r.Head.Active || r.Head.Tail < tail {
			return 0, errors.New("invalid delivery raft decision")
		}
		if err = s.project(ctx, key.client, r.Head); err != nil {
			return 0, err
		}
		if r.Head.Tail == 1 && s.sessions != nil {
			if err = s.confirmFirstAppend(ctx, key.client, key.epoch); err != nil {
				return 0, err
			}
		}
		s.hints.tails.Add(key, r.Head.Tail)
		switch r.Code {
		case queueBehind:
			continue
		case queueReplay:
			return store.DeliveryAppendDuplicate, nil
		case queueAccepted:
			return store.DeliveryAppendInserted, nil
		default:
			return 0, errors.New("unknown delivery decision")
		}
	}
	return 0, errors.New("delivery projection contention")
}

func (s *DeliveryQueueStore) raftTransition(ctx context.Context, id string, epoch uint64, active bool) (store.ClientStateTransitionApplyStatus, error) {
	kind := queueRetire
	if active {
		kind = queueActivate
	}
	r, err := s.propose(ctx, queueCommand{Kind: kind, Client: id, Epoch: epoch})
	if err != nil {
		return 0, err
	}
	if r.Code == queueStale {
		return store.ClientStateTransitionStale, nil
	}
	if r.Code != queueAccepted && r.Code != queueReplay {
		return 0, errors.New("invalid delivery transition")
	}
	if err = s.project(ctx, id, r.Head); err != nil {
		return 0, err
	}
	if r.Code == queueReplay {
		return store.ClientStateTransitionAlreadyApplied, nil
	}
	return store.ClientStateTransitionApplied, nil
}

// All mutations share a partition and revision. Explicit logical timestamps
// keep delayed retries below newer heads and below wall-clock ACK tombstones.
// This timestamp domain is exclusive to schema 5. Never mix with LWT heads.
func (s *DeliveryQueueStore) project(ctx context.Context, id string, h queueDecision) error {
	const head = "INSERT INTO delivery_queue (client_id,kind,epoch,seq,task_key,current_epoch,active,tail,ack) VALUES (?,'head',0,0,'',?,?,?,0); "
	stmt := "BEGIN UNLOGGED BATCH USING TIMESTAMP ? " + head
	args := []any{h.Revision, id, h.Epoch, h.Active, h.Tail}
	if h.Previous != 0 {
		for _, kind := range []string{"task", "seen", "progress"} {
			stmt += "DELETE FROM delivery_queue WHERE client_id=? AND kind=? AND epoch=?; "
			args = append(args, id, kind, h.Previous)
		}
	}
	if h.Tail > 0 {
		var t store.DeliveryTask
		if err := json.Unmarshal(h.Body, &t); err != nil {
			return err
		}
		if t.Seq != h.Tail || t.ClientID != id || t.StateEpoch != h.Epoch || t.TaskID != h.ID {
			return fmt.Errorf("invalid projection for seq %d", h.Tail)
		}
		stmt += "INSERT INTO delivery_queue (client_id,kind,epoch,seq,task_key,tail) VALUES (?,'seen',?,0,?,?)"
		args = append(args, id, h.Epoch, h.ID.String(), h.Tail)
		if t.Retention > 0 {
			stmt += " USING TTL ?"
			args = append(args, int(t.Retention/time.Second)+1)
		}
		stmt += "; INSERT INTO delivery_queue (client_id,kind,epoch,seq,task_key,body) VALUES (?,'task',?,?,'',?); "
		args = append(args, id, h.Epoch, h.Tail, h.Body)
	}
	// All statements use the same single text partition key. Pass the
	// complete internal client ID, without a composite-key length prefix.
	defer metric.ObserveEnqueueStage("scylla_write", time.Now())
	return s.session.Query(stmt+"APPLY BATCH", args...).WithContext(ctx).RoutingKey([]byte(id)).Exec()
}
