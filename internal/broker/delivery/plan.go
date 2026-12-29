package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"sort"
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/google/uuid"
)

// A plan is immutable after commit. A replay uses the same message and target
// identities, never a fresh match against a different set of subscribers.
type publishPlan struct {
	reservedAt    time.Time // Process-local only. Never persist a monotonic timestamp.
	ID            uuid.UUID
	Created       time.Time
	Expires       int64
	Topic, Source string
	Route         RouteResult
	Wake          []ClientPlan     `json:",omitempty"`
	SharedWake    []ShareGroupTask `json:",omitempty"`
	Failure       string           `json:",omitempty"`
	RetryAt       int64            `json:",omitempty"`
}

type planExecutor struct {
	journal  persistence.PlanJournal
	node     uint64
	mu       sync.Mutex
	queues   map[string][]publishPlan
	capacity chan struct{}
	active   chan struct{}
	run      func(context.Context, publishPlan)
	ctx      context.Context
	cancel   context.CancelFunc
	workers  sync.WaitGroup
}

func (p *Publisher) Start(ctx context.Context) error {
	e := &p.executor
	var pending []publishPlan
	err := e.journal.PendingPlans(ctx, e.node, func(b []byte) error {
		var plan publishPlan
		if err := json.Unmarshal(b, &plan); err != nil {
			return err
		}
		if plan.ID == uuid.Nil || (!HasDeliveryRoutes(&plan.Route) && len(plan.Wake) == 0 && len(plan.SharedWake) == 0 && plan.Failure == "") {
			return errors.New("invalid pending delivery plan")
		}
		pending = append(pending, plan)
		return nil
	})
	if err != nil {
		return fmt.Errorf("load pending plans: %w", err)
	}
	sort.SliceStable(pending, func(i, j int) bool { return pending[i].Created.Before(pending[j].Created) })
	e.ctx, e.cancel = context.WithCancel(ctx)
	e.queues = make(map[string][]publishPlan)
	// Keep only one execution window queued per cluster node. Backpressure
	// reaches the publisher before writing more bodies, never by dropping work.
	limit := 4096
	if _, cluster := p.taskStore.(*QueueWriter); cluster {
		limit = 64
	}
	e.capacity = make(chan struct{}, limit)
	e.active = make(chan struct{}, 64)
	e.run = p.executePlan
	for _, plan := range pending {
		if err := e.reserve(ctx); err != nil {
			p.Stop()
			return err
		}
		plan.reservedAt = time.Now()
		if err := e.schedule(plan); err != nil {
			p.Stop()
			return err
		}
	}
	return nil
}
func (p *Publisher) Stop() {
	if p.executor.cancel != nil {
		p.executor.mu.Lock()
		p.executor.cancel()
		p.executor.mu.Unlock()
		p.executor.workers.Wait()
	}
}

func (e *planExecutor) reserve(ctx context.Context) error {
	defer metric.ObserveEnqueueStage("plan_wait", time.Now())
	if e.ctx == nil {
		return errors.New("delivery executor not started")
	}
	select {
	case e.capacity <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-e.ctx.Done():
		return e.ctx.Err()
	}
}

func (e *planExecutor) schedule(plan publishPlan) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ctx.Err(); err != nil {
		return err
	}
	q, running := e.queues[plan.Source]
	e.queues[plan.Source] = append(q, plan)
	if !running {
		e.workers.Add(1)
		go e.drain(plan.Source)
	}
	return nil
}

// Only publications from the same source share a FIFO. A slow source cannot
// block an unrelated client merely because their hashes collide.
func (e *planExecutor) drain(source string) {
	defer e.workers.Done()
	for e.ctx.Err() == nil {
		e.mu.Lock()
		q := e.queues[source]
		if len(q) == 0 {
			delete(e.queues, source)
			e.mu.Unlock()
			return
		}
		plan := q[0]
		q[0] = publishPlan{}
		e.queues[source] = q[1:]
		e.mu.Unlock()
		select {
		case e.active <- struct{}{}:
		case <-e.ctx.Done():
			return
		}
		e.run(e.ctx, plan)
		if !plan.reservedAt.IsZero() {
			metric.ObserveEnqueueStage("plan_hold", plan.reservedAt)
		}
		<-e.active
		<-e.capacity
	}
}

func (e *planExecutor) commit(ctx context.Context, plan publishPlan, freshQoS1ID bool) error {
	scheduled := false
	defer func() {
		if !scheduled {
			<-e.capacity
		}
	}()
	enqueue := func(plan publishPlan) error { err := e.schedule(plan); scheduled = err == nil; return err }
	if e.ctx == nil {
		return errors.New("delivery executor not started")
	}
	body, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	started := time.Now()
	added, err := e.journal.CommitPlan(ctx, e.node, plan.ID, body, freshQoS1ID)
	metric.ObserveEnqueueStage("plan_save", started)
	if err != nil {
		// Resolve an ambiguous storage response against this exact ID.
		check, cancel := context.WithTimeout(e.ctx, 5*time.Second)
		defer cancel()
		accepted, readErr := e.journal.HasPlan(check, plan.ID)
		if !accepted || readErr != nil {
			return errors.Join(err, readErr)
		}
		saved, readErr := e.journal.PendingPlan(check, e.node, plan.ID)
		if readErr != nil {
			return errors.Join(err, readErr)
		}
		if len(saved) == 0 {
			return nil
		}
		var committed publishPlan
		if err := json.Unmarshal(saved, &committed); err != nil {
			return err
		}
		committed.reservedAt = plan.reservedAt
		return enqueue(committed)
	}
	if !added {
		return nil
	}
	return enqueue(plan)
}

// Progress is checkpointed on failure. If an interruption precedes the
// checkpoint, the queue's task identity makes replay of the snapshot safe.
func (p *Publisher) executePlan(ctx context.Context, plan publishPlan) {
	delay := 20 * time.Millisecond
	for ctx.Err() == nil {
		if plan.Expires > 0 && p.cfg.Now().UnixNano() >= plan.Expires {
			plan.Route = RouteResult{}
			plan.Wake = nil
			plan.SharedWake = nil
		}
		failure := p.deliverRemaining(ctx, &plan)
		if failure == nil {
			started := time.Now()
			failure = p.executor.journal.FinishPlan(ctx, p.executor.node, plan.ID)
			metric.ObserveEnqueueStage("plan_finish", started)
		}
		if failure == nil || ctx.Err() != nil {
			return
		}
		retry := persistence.IsRetryable(failure) || persistence.IsConflict(failure)
		plan.Failure = failure.Error()
		plan.RetryAt = 0
		if retry {
			plan.RetryAt = p.cfg.Now().Add(delay).UnixNano()
		}
		b, err := json.Marshal(plan)
		if err == nil {
			err = p.executor.journal.CheckpointPlan(ctx, p.executor.node, plan.ID, b)
		}
		logger.Logger.Error().Err(errors.Join(failure, err)).Str("message_id", plan.ID.String()).Int64("retry_at", plan.RetryAt).Msg("delivery plan remains pending")
		if !retry {
			return
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(5*time.Second, delay*2)
	}
}

func (p *Publisher) deliverRemaining(ctx context.Context, plan *publishPlan) error {
	var unresolved RouteResult
	var failure error
	targets := plan.Route.Plans
	errs := make([]error, len(targets))
	appendAt := func(i int) { errs[i] = p.appendClientTasks(ctx, plan.Created, plan.Topic, plan.ID, targets[i:i+1]) }
	if _, remote := p.taskStore.(*QueueWriter); remote && len(targets) > 1 {
		var wg sync.WaitGroup
		n := min(8, len(targets))
		for worker := 0; worker < n; worker++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := worker; i < len(targets); i += n {
					appendAt(i)
				}
			}()
		}
		wg.Wait()
	} else {
		for i := range targets {
			appendAt(i)
		}
	}
	for i, target := range targets {
		if errs[i] != nil {
			unresolved.Plans = append(unresolved.Plans, target)
			failure = errors.Join(failure, errs[i])
		} else {
			// The durable task owns the body now. A wake-only retry needs no payload.
			target.InlinePayload = nil
			plan.Wake = append(plan.Wake, target)
		}
	}
	if len(plan.Wake) > 0 {
		started := time.Now()
		err := p.dispatcher.WakeClients(ctx, plan.Topic, plan.Wake)
		metric.ObserveEnqueueStage("plan_wake", started)
		if err != nil {
			failure = errors.Join(failure, err)
		} else {
			plan.Wake = nil
		}
	}
	for _, target := range plan.Route.ShareGroupTasks {
		if p.shared == nil {
			return errors.New("shared subscription store is nil")
		}
		task := NewPendingShareGroupTask(plan.Created, plan.ID, target)
		if err := p.shared.AppendShareGroupTask(ctx, plan.Created, task); err != nil {
			unresolved.ShareGroupTasks = append(unresolved.ShareGroupTasks, target)
			failure = errors.Join(failure, err)
		} else {
			plan.SharedWake = append(plan.SharedWake, target)
		}
	}
	var pending []ShareGroupTask
	for _, target := range plan.SharedWake {
		if err := p.dispatcher.WakeSharedTask(ctx, NewPendingShareGroupTask(plan.Created, plan.ID, target)); err != nil {
			pending = append(pending, target)
			failure = errors.Join(failure, err)
		}
	}
	plan.SharedWake = pending
	plan.Route = unresolved
	return failure
}
