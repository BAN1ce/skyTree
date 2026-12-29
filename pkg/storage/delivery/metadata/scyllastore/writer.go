package scyllastore

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/google/uuid"
)

type appendWriters struct {
	mu      sync.Mutex
	waiting map[string][]*appendRequest
}

type appendRequest struct {
	queuedAt time.Time
	task     store.DeliveryTask
	ctx      context.Context
	done     chan struct{}
	status   store.DeliveryAppendStatus
	err      error
}

// AppendDeliveryTask serializes the partition writer. While a conditional write
// is in flight, concurrent requests accumulate for the next transaction.
func (s *DeliveryQueueStore) AppendDeliveryTask(ctx context.Context, t store.DeliveryTask) (store.DeliveryAppendStatus, error) {
	if t.ClientID == "" || t.TaskID == uuid.Nil || t.MessageID == uuid.Nil || t.TS.IsZero() {
		return 0, errors.New("invalid delivery task")
	}
	r := &appendRequest{queuedAt: time.Now(), ctx: ctx, task: t, done: make(chan struct{})}
	w := &s.writers
	w.mu.Lock()
	if w.waiting == nil {
		w.waiting = make(map[string][]*appendRequest)
	}
	list, busy := w.waiting[t.ClientID]
	w.waiting[t.ClientID] = append(list, r)
	if !busy {
		go s.drainAppends(t.ClientID)
	}
	w.mu.Unlock()
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-r.done:
		return r.status, r.err
	}
}

func (s *DeliveryQueueStore) drainAppends(id string) {
	w := &s.writers
	for {
		w.mu.Lock()
		q := w.waiting[id]
		if len(q) == 0 {
			delete(w.waiting, id)
			w.mu.Unlock()
			return
		}
		n := 1
		for n < len(q) && n < 32 && q[n].task.StateEpoch == q[0].task.StateEpoch {
			n++
		}
		w.waiting[id] = q[n:]
		w.mu.Unlock()
		batch := q[:n:n]
		if s.raftQueue {
			for _, r := range batch {
				metric.ObserveEnqueueStage("writer_wait", r.queuedAt)
				r.status, r.err = s.raftAppend(r.ctx, r.task)
			}
		} else if len(batch) == 1 {
			r := batch[0]
			r.status, r.err = s.appendOne(r.ctx, r.task)
		} else {
			s.appendBatch(batch)
		}
		for _, r := range batch {
			close(r.done)
		}
	}
}

func (s *DeliveryQueueStore) appendBatch(batch []*appendRequest) {
	first := batch[0]
	id, epoch := first.task.ClientID, first.task.StateEpoch
	ctx, cancel := context.WithTimeout(context.WithoutCancel(first.ctx), 10*time.Second)
	defer cancel()
	head, header, err := s.appendHead(ctx, id, epoch, int64(len(batch)))
	if err != nil {
		for _, r := range batch {
			r.err = err
			if errors.Is(err, store.ErrDeliveryStateStale) {
				r.status = store.DeliveryAppendStale
			}
		}
		return
	}
	statements := []cqlBatchStatement{header}
	for i, r := range batch {
		task := r.task
		task.Seq = head.tail + int64(i) + 1
		body, e := json.Marshal(task)
		if e != nil {
			for _, req := range batch {
				req.err = e
			}
			return
		}
		seen := cqlBatchStatement{Query: "INSERT INTO delivery_queue (client_id,kind,epoch,seq,task_key,tail) VALUES (?,'seen',?,0,?,?) IF NOT EXISTS", Values: []any{id, epoch, task.TaskID.String(), task.Seq}}
		if task.Retention > 0 {
			seen.Query += " USING TTL ?"
			seen.Values = append(seen.Values, int(task.Retention/time.Second)+1)
		}
		statements = append(statements, seen, cqlBatchStatement{Query: "INSERT INTO delivery_queue (client_id,kind,epoch,seq,task_key,body) VALUES (?,'task',?,?,'',?)", Values: []any{id, epoch, task.Seq, body}})
	}
	// Duplicate IDs in a batch cannot both consume a sequence number.
	seen := make(map[uuid.UUID]struct{}, len(batch))
	for _, r := range batch {
		seen[r.task.TaskID] = struct{}{}
	}
	applied := false
	if len(seen) == len(batch) {
		applied, err = s.session.ExecuteBatchCAS(ctx, statements)
		if applied && err == nil && head.epoch == 0 {
			err = s.confirmFirstAppend(ctx, id, epoch)
		}
	}
	key := progressKey{id, epoch}
	if applied && err == nil {
		s.hints.tails.Add(key, head.tail+int64(len(batch)))
	} else {
		s.hints.tails.Remove(key)
	}
	for _, r := range batch {
		switch {
		case err != nil:
			r.err = err
			if errors.Is(err, store.ErrDeliveryStateStale) {
				r.status = store.DeliveryAppendStale
			}
		case applied:
			r.status = store.DeliveryAppendInserted
		default:
			// CAS rejected the entire group. Resolve duplicate/stale identities individually.
			r.status, r.err = s.appendOne(r.ctx, r.task)
		}
	}
}
