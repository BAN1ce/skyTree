package delivery

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	pb "github.com/BAN1ce/skyTree/proto/proto_session"
)

// WithBatchedWakeOwners coalesces only cluster wake reads. Publish fencing
// and direct QoS 0 routing continue to use their own checks.
func WithBatchedWakeOwners(reader SessionOwnerReader) DispatcherOption {
	return func(d *dispatcher) {
		if reader != nil {
			d.wakeOwners = &wakeOwnerBatcher{reader: reader}
		}
	}
}

const maxWakeBatch = 64

type wakeOwnerBatcher struct {
	reader  SessionOwnerReader
	mu      sync.Mutex
	pending *wakeBatch
}

type wakeBatch struct {
	ids   []string
	done  chan struct{}
	nodes map[string]uint64
	err   error
}

// A caller may share a read only before that read starts. In particular,
// a post-takeover wake must never join an earlier in-flight lookup.
func (b *wakeOwnerBatcher) resolve(ctx context.Context, ids []string) (map[string]uint64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	// A fan-out is already a batch. Keep its original cancellation boundary.
	if len(ids) > 1 {
		return b.read(ctx, CollectUniqueClientIDs(ids))
	}
	b.mu.Lock()
	batch := b.pending
	if batch == nil {
		batch = &wakeBatch{done: make(chan struct{})}
		b.pending = batch
		time.AfterFunc(time.Millisecond, func() { b.flush(batch) })
	}
	batch.ids = append(batch.ids, ids[0])
	if len(batch.ids) == maxWakeBatch {
		b.pending = nil
		go b.execute(batch)
	}
	b.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-batch.done:
		return batch.nodes, batch.err
	}
}

func (b *wakeOwnerBatcher) flush(batch *wakeBatch) {
	b.mu.Lock()
	if b.pending != batch {
		b.mu.Unlock()
		return
	}
	b.pending = nil
	b.mu.Unlock()
	b.execute(batch)
}

func (b *wakeOwnerBatcher) execute(batch *wakeBatch) {
	// No single caller owns the shared read. Bound it even if all callers exit.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	batch.nodes, batch.err = b.read(ctx, CollectUniqueClientIDs(batch.ids))
	close(batch.done)
}

func (b *wakeOwnerBatcher) read(ctx context.Context, ids []string) (map[string]uint64, error) {
	resp, err := b.reader.GetSessionOwners(ctx, &pb.ReadSessionOwnersRequest{ClientIDs: ids})
	if err != nil {
		return nil, fmt.Errorf("%w: wake owners: %w", persistence.ErrRetryable, err)
	}
	// The session state machine returns one item per ID, including absent
	// sessions. A missing result must not complete the durable wake plan.
	nodes := make(map[string]uint64, len(ids))
	for _, item := range resp.GetItems() {
		owner := item.GetOwner()
		if item.GetExist() && (owner == nil || (owner.GetOnline() && owner.GetNodeID() == 0)) {
			return nil, fmt.Errorf("%w: invalid wake owner", persistence.ErrRetryable)
		}
		var node uint64
		if item.GetExist() && owner.GetOnline() {
			node = owner.GetNodeID()
		}
		nodes[item.GetClientID()] = node
	}
	for _, id := range ids {
		node, ok := nodes[id]
		if !ok {
			return nil, fmt.Errorf("%w: incomplete wake owners", persistence.ErrRetryable)
		}
		if node == 0 {
			delete(nodes, id)
		}
	}
	return nodes, nil
}
