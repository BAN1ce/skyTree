package scyllastore

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/lni/dragonboat/v3/statemachine"
)

type queueProposer interface {
	Write(context.Context, []byte) (statemachine.Result, error)
}
type proposal struct {
	submitted, collected time.Time
	cmd                  queueCommand
	done                 chan struct{}
	result               queueResult
	err                  error
}
type queueBatcher struct {
	proposer queueProposer
	ctx      context.Context
	cancel   context.CancelFunc
	pending  chan *proposal
	workers  sync.WaitGroup
}

func newQueueBatcher(p queueProposer) *queueBatcher {
	ctx, cancel := context.WithCancel(context.Background())
	q := &queueBatcher{proposer: p, ctx: ctx, cancel: cancel, pending: make(chan *proposal, 256)}
	q.workers.Add(1)
	go q.run()
	return q
}
func (q *queueBatcher) close() { q.cancel(); q.workers.Wait() }

// Cancellation after admission is ambiguous. Keep the immutable command
// alive until commit and let the durable plan retry using the same ID.
func (q *queueBatcher) submit(ctx context.Context, c queueCommand) (queueResult, error) {
	if err := ctx.Err(); err != nil {
		return queueResult{}, err
	}
	r := &proposal{submitted: time.Now(), cmd: c, done: make(chan struct{})}
	select {
	case <-ctx.Done():
		return queueResult{}, ctx.Err()
	case <-q.ctx.Done():
		return queueResult{}, q.ctx.Err()
	case q.pending <- r:
	}
	select {
	case <-ctx.Done():
		return queueResult{}, ctx.Err()
	case <-q.ctx.Done():
		return queueResult{}, q.ctx.Err()
	case <-r.done:
		return r.result, r.err
	}
}
func (q *queueBatcher) run() {
	defer q.workers.Done()
	slots := make(chan struct{}, 4)
	for {
		var first *proposal
		select {
		case <-q.ctx.Done():
			return
		case first = <-q.pending:
		}
		first.collected = time.Now()
		batch := []*proposal{first}
		deadline := time.NewTimer(time.Millisecond)
	collect:
		for len(batch) < 32 {
			select {
			case r := <-q.pending:
				r.collected = time.Now()
				batch = append(batch, r)
			case <-deadline.C:
				break collect
			case <-q.ctx.Done():
				deadline.Stop()
				return
			}
		}
		deadline.Stop()
		sealed := time.Now()
		select {
		case slots <- struct{}{}:
		case <-q.ctx.Done():
			return
		}
		granted := time.Now()
		q.workers.Add(1)
		go func() {
			defer q.workers.Done()
			defer func() { <-slots }()
			results, err := q.commit(batch)
			completed := time.Now()
			for i, r := range batch {
				if err == nil {
					r.result = results[i]
				}
				r.err = err
				close(r.done)
				// Per-command durations, including time shared with other commands.
				metric.EnqueueStageSeconds.WithLabelValues("raft_pending").Observe(r.collected.Sub(r.submitted).Seconds())
				metric.EnqueueStageSeconds.WithLabelValues("raft_collect").Observe(sealed.Sub(r.collected).Seconds())
				metric.EnqueueStageSeconds.WithLabelValues("raft_slot").Observe(granted.Sub(sealed).Seconds())
				metric.EnqueueStageSeconds.WithLabelValues("raft_commit").Observe(completed.Sub(granted).Seconds())
			}
		}()
	}
}
func (q *queueBatcher) commit(batch []*proposal) ([]queueResult, error) {
	cmds := make([]queueCommand, len(batch))
	for i, r := range batch {
		cmds[i] = r.cmd
	}
	raw, err := json.Marshal(cmds)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(q.ctx, 5*time.Second)
	defer cancel()
	reply, err := q.proposer.Write(ctx, raw)
	if err != nil {
		return nil, err
	}
	var out []queueResult
	if err = json.Unmarshal(reply.Data, &out); err != nil {
		return nil, err
	}
	if len(out) != len(batch) {
		return nil, errors.New("incomplete queue commit")
	}
	return out, nil
}
