package client

import (
	"context"
	"time"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/internal/broker/delivery"
	"github.com/BAN1ce/skyTree/logger"
	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/google/uuid"
)

// ClientDeliveryRunner drains the delivery_task queue for an online client and writes PUBLISH packets to the socket.
// This is the runtime counterpart of the client-centric delivery pipeline.

type outgoingReplayCursor struct {
	TaskTS     time.Time
	TaskID     uuid.UUID
	Generation int64
}

// runnerQueue 在 CONNECT 完成后绑定同一连接的 ID 和会话版本。
// 后续投递不再为读取 ID 等待入站包处理锁。接管后旧协程仍使用原版本校验。
type runnerQueue struct {
	storage  delivery.CursorStore
	clientID string
	epoch    uint64
}

func (q runnerQueue) readTasks(ctx context.Context, seq int64, ts time.Time, taskID uuid.UUID, limit int) ([]*store.DeliveryTask, error) {
	return q.storage.ReadTasks(ctx, store.DeliveryReadRequest{
		ClientID:           q.clientID,
		ExpectedStateEpoch: q.epoch,
		AfterSeq:           seq,
		AfterTS:            ts,
		AfterTaskID:        taskID,
		Limit:              limit,
	})
}

// StartClientDeliveryRunner registers the per-client delivery listener and starts the
// background runner goroutine (idempotent). The runner drains the client's delivery
// task queue and writes PUBLISH packets to the socket.
func (c *Client) StartClientDeliveryRunner() {
	if c == nil {
		return
	}
	// Avoid calling exported Client getters here (GetID/MetaString/Close/etc.) because they may re-lock c.mux and deadlock.
	clientID := c.getID()
	c.deliveryListenerOnce.Do(func() {
		c.deliveryWakeCh = make(chan struct{}, 1)
		c.deliveryProgressCh = make(chan struct{}, 1)
		if c.component != nil && c.component.clientDeliveryEvent != nil && clientID != "" {
			if id, _, err := c.component.clientDeliveryEvent.AddListener(c.ctx, clientID, c.onClientDeliveryNotify); err == nil {
				c.deliveryListenerID = id
			} else {
				logger.Logger.Warn().Err(err).Str("client", c.metaString()).Msg("register client delivery listener failed")
			}
		}
	})
	// Always start the client-centric delivery runner; legacy topic delivery is intentionally disabled.
	c.deliveryRunnerOnce.Do(func() {
		go c.runClientDeliveryRunner(clientID, c.getStateEpoch())
	})
}

// WakeDeliveryRunner nudges the runner to re-check the delivery store immediately.
// The wake channel is buffered with size 1, so signals coalesce and never block.
func (c *Client) WakeDeliveryRunner() {
	if c == nil || c.deliveryWakeCh == nil {
		return
	}
	select {
	case c.deliveryWakeCh <- struct{}{}:
	default:
	}
}

// runClientDeliveryRunner is the main event-driven delivery loop for an online client.
// It loads the persisted cursor, then repeatedly waits for wake/tick, reads a batch of
// delivery tasks from the cursor position, and sends them in order while honoring the
// downlink Receive Maximum window and inflight retransmission.
func (c *Client) runClientDeliveryRunner(clientID string, epoch uint64) {
	// Best-effort: if components are missing, just exit.
	if c.component == nil || c.component.deliveryCursorStore == nil {
		return
	}
	cursorStore := c.component.deliveryCursorStore
	queue := runnerQueue{storage: cursorStore, clientID: clientID, epoch: epoch}

	// Event-driven loop. Avoid per-client polling at scale.
	const (
		batchSize    = 200
		errorBackoff = 1 * time.Second
	)

	runnerCfg := c.getDeliveryRunnerConfig()
	lastTS, lastTask := c.loadClientDeliveryCursor(queue)
	c.alignDeliveryCursorBeforeRunner(queue, batchSize, errorBackoff, &lastTS, &lastTask)

	for {
		if c.ctx.Err() != nil {
			return
		}
		// Time-based commit of downlink progress to the session store, bounding post-crash replay.
		if err := c.flushDeliveryProgress(c.ctx, cursorStore); err != nil {
			if !c.waitInflightTick(runnerCfg) {
				return
			}
			continue
		}
		c.maybeTimedOutgoingCommit(runnerCfg)
		switch c.prepareDeliveryRunnerProbe(runnerCfg) {
		case deliveryRunnerExit:
			return
		case deliveryRunnerContinue:
			continue
		}
		// While progress is uncommitted, cap the idle wait so the loop wakes in time to honor
		// OutgoingCommitInterval even when the client is idle (all messages sent, none new).
		probeCfg := c.cappedProbeConfig(runnerCfg)
		tasks, exit := c.readDeliveryTasksForRunner(queue, probeCfg, batchSize, lastTS, lastTask)
		if exit {
			return
		}
		if len(tasks) == 0 {
			continue
		}
		c.deliverClientDeliveryTasks(cursorStore, tasks, errorBackoff, &lastTS, &lastTask)
	}
}

// cappedProbeConfig shortens the idle WakeMaxWait to OutgoingCommitInterval when an outgoing
// progress commit is pending, so an idle client still commits within the configured interval.
func (c *Client) cappedProbeConfig(runnerCfg config.DeliveryRunner) config.DeliveryRunner {
	if runnerCfg.OutgoingCommitInterval > 0 &&
		runnerCfg.OutgoingCommitInterval < runnerCfg.WakeMaxWait &&
		c.hasPendingOutgoingCommit() {
		runnerCfg.WakeMaxWait = runnerCfg.OutgoingCommitInterval
	}
	return runnerCfg
}

type deliveryRunnerDecision byte

const (
	deliveryRunnerProbe deliveryRunnerDecision = iota
	deliveryRunnerContinue
	deliveryRunnerExit
)

func (c *Client) alignDeliveryCursorBeforeRunner(
	queue runnerQueue,
	batchSize int,
	errorBackoff time.Duration,
	lastTS *time.Time,
	lastTask *uuid.UUID,
) {
	// If a downlink inflight message was restored from session state, align the in-memory cursor
	// to the newest restored delivery task to avoid resending it before ACK arrives.
	if c.outgoingReplayCursor == nil && c.outgoingInflight != nil && c.outgoingInflight.Len() > 0 {
		if e, ok := c.outgoingInflight.LastTask(); ok && e != nil && !e.Retained && e.Seq == 0 {
			*lastTS = e.TaskTS
			*lastTask = e.TaskID
		}
		return
	}

	// First connection probe. Do not retry; if empty, wait for wake.
	tasks, err := queue.readTasks(c.ctx, c.scanSeq, *lastTS, *lastTask, batchSize)
	if err != nil {
		logger.Logger.Warn().Err(err).Str("client", c.MetaString()).Msg("initial read delivery tasks failed")
		return
	}
	if len(tasks) > 0 {
		c.deliverClientDeliveryTasks(queue.storage, tasks, errorBackoff, lastTS, lastTask)
	}
}

// prepareDeliveryRunnerProbe runs before each store probe. It drives retransmission of
// restored/unacked inflight messages and blocks new sends while the downlink Receive
// Maximum window is full, returning whether the loop should probe, continue, or exit.
func (c *Client) prepareDeliveryRunnerProbe(runnerCfg config.DeliveryRunner) deliveryRunnerDecision {
	if c.hasDeferredRestoredOutgoingInflight() {
		c.maybeRetransmitOutgoingInflight(runnerCfg)
		if c.hasDeferredRestoredOutgoingInflight() {
			if c.waitInflightTick(runnerCfg) {
				return deliveryRunnerContinue
			}
			return deliveryRunnerExit
		}
	}

	// If the negotiated downlink Receive Maximum window is full, wait for an ACK.
	if !c.canSendMoreDownlink() {
		c.maybeRetransmitOutgoingInflight(runnerCfg)
		if !c.waitInflightTick(runnerCfg) {
			return deliveryRunnerExit
		}
		if !c.canSendMoreDownlink() {
			return deliveryRunnerContinue
		}
		// waitInflightTick 可能刚消费了唯一的 ACK 唤醒信号。窗口释放后直接读队列，
		// 否则后续消息会一直等到下次发布或兜底轮询。恢复中的旧包优先于新消息。
		if c.hasDeferredRestoredOutgoingInflight() {
			return deliveryRunnerContinue
		}
		c.WakeDeliveryRunner()
	}
	return deliveryRunnerProbe
}

// waitInflightTick waits for a wake signal or the inflight safety tick while the client
// has unacked inflight messages. It returns false only when the client context is done.
func (c *Client) waitInflightTick(runnerCfg config.DeliveryRunner) bool {
	// 等待窗口、重试提交时不能消费新任务通知，避免 ACK 与发布交错时丢唤醒。
	wake := c.deliveryProgressCh
	if wake == nil {
		wake = c.deliveryWakeCh
	}
	if wake == nil {
		time.Sleep(runnerCfg.InflightWaitTick)
		return true
	}
	select {
	case <-c.ctx.Done():
		return false
	case <-wake:
	case <-time.After(runnerCfg.InflightWaitTick):
	}
	return true
}

// readDeliveryTasksForRunner waits for a wake or fallback timeout, then reads one batch of
// delivery tasks strictly after scanSeq. On a wake-triggered read failure it
// retries with backoff to tolerate async write visibility. The bool return signals ctx exit.
func (c *Client) readDeliveryTasksForRunner(
	queue runnerQueue,
	runnerCfg config.DeliveryRunner,
	batchSize int,
	lastTS time.Time,
	lastTask uuid.UUID,
) ([]*store.DeliveryTask, bool) {
	// Wait for wake or fallback timeout, then probe once.
	event := c.waitForDeliveryWake(runnerCfg.WakeMaxWait)
	switch event {
	case runnerStopped:
		return nil, true
	case progressReady:
		return nil, false // 回到主循环提交进度，不做空查询。
	}

	tasks, err := queue.readTasks(c.ctx, c.scanSeq, lastTS, lastTask, batchSize)
	if err == nil {
		return tasks, false
	}
	// Only retry reads after a wake-triggered failure to handle async write visibility.
	if event == tasksReady {
		var exit bool
		tasks, exit = c.recheckClientDeliveryTasksAfterWakeReadError(queue, lastTS, lastTask, batchSize, runnerCfg)
		return tasks, exit
	}
	logger.Logger.Warn().Err(err).Str("client", c.MetaString()).Msg("fallback read delivery tasks failed")
	return nil, false
}

// getDeliveryRunnerConfig returns delivery runner config with safe defaults.
// Some tests may not initialize global config; avoid panics by falling back to DefaultDeliveryRunner.
func (c *Client) getDeliveryRunnerConfig() config.DeliveryRunner {
	cfg := config.DefaultDeliveryRunner()
	cfg = c.deliveryRuntimeConfig()
	// Basic sanitization.
	if cfg.WakeMaxWait <= 0 {
		cfg.WakeMaxWait = 3 * time.Minute
	}
	if cfg.InflightWaitTick <= 0 {
		cfg.InflightWaitTick = 1 * time.Second
	}
	if cfg.InflightRetransmitInterval <= 0 {
		cfg.InflightRetransmitInterval = 5 * time.Second
	}
	if cfg.InflightMaxRetries < 0 {
		cfg.InflightMaxRetries = 0
	}
	if cfg.InflightMaxAge <= 0 {
		cfg.InflightMaxAge = 2 * time.Minute
	}
	if cfg.WakeReadRetryMaxAttempts < 0 {
		cfg.WakeReadRetryMaxAttempts = 0
	}
	if cfg.WakeReadRetryBackoffInitial <= 0 {
		cfg.WakeReadRetryBackoffInitial = 50 * time.Millisecond
	}
	if cfg.WakeReadRetryBackoffMax <= 0 {
		cfg.WakeReadRetryBackoffMax = 1 * time.Second
	}
	// Negative values are meaningless; treat them as 0 (disabled) for the progress-commit knobs.
	if cfg.OutgoingCommitInterval < 0 {
		cfg.OutgoingCommitInterval = 0
	}
	if cfg.OutgoingCommitMaxAcks < 0 {
		cfg.OutgoingCommitMaxAcks = 0
	}
	return cfg
}

// canSendMoreDownlink reports whether the negotiated downlink Receive Maximum window has
// room for another QoS1/QoS2 send (or, without a flow bucket, whether nothing is inflight).
func (c *Client) canSendMoreDownlink() bool {
	if c == nil {
		return false
	}
	p := &c.deliveryProgress
	// 前面的 ACK 长时间不到时，对后续已完成但不能提交的记录做背压。
	p.Lock()
	blocked := len(p.done) >= 1024
	p.Unlock()
	if blocked {
		return false
	}
	if c.publishBucket != nil {
		return c.publishBucket.RemainingToken() > 0
	}
	return c.outgoingInflight == nil || c.outgoingInflight.Len() == 0
}

func (c *Client) hasDeferredRestoredOutgoingInflight() bool {
	if c == nil || c.outgoingInflight == nil {
		return false
	}
	_, ok := c.outgoingInflight.firstUnacked(true)
	return ok
}

// loadClientDeliveryCursor loads the persisted delivery cursor if present.
func (c *Client) loadClientDeliveryCursor(queue runnerQueue) (time.Time, uuid.UUID) {
	lastTS := time.UnixMicro(0)
	lastTask := uuid.Nil

	if c == nil || queue.storage == nil {
		return lastTS, lastTask
	}
	if cur, err := queue.storage.ReadCursor(c.ctx, store.DeliveryCursorReadRequest{
		ClientID:           queue.clientID,
		ExpectedStateEpoch: queue.epoch,
	}); err == nil && cur != nil {
		c.scanSeq = cur.AckSeq
		lastTS = cur.LastTS
		lastTask = cur.LastTaskID
	}
	if replay := c.outgoingReplayCursor; replay != nil && c.scanSeq == 0 {
		replayStart := replay.TaskTS.Add(-time.Microsecond)
		if replayStart.Before(time.UnixMicro(0)) {
			replayStart = time.UnixMicro(0)
		}
		lastTS = replayStart
		lastTask = uuid.Nil
		logger.Logger.Debug().
			Str("client", c.MetaString()).
			Str("task_id", replay.TaskID.String()).
			Int64("generation", replay.Generation).
			Msg("loaded qos1 replay cursor")
	}
	return lastTS, lastTask
}

type deliveryWake uint8

const (
	runnerStopped deliveryWake = iota
	tasksReady
	progressReady
	probeTimeout
)

func (c *Client) waitForDeliveryWake(maxWait time.Duration) deliveryWake {
	if maxWait <= 0 {
		maxWait = 3 * time.Minute
	}
	select {
	case <-c.ctx.Done():
		return runnerStopped
	case <-c.deliveryWakeCh:
		return tasksReady
	case <-c.deliveryProgressCh:
		return progressReady
	case <-time.After(maxWait):
		return probeTimeout
	}
}

// recheckClientDeliveryTasksAfterWakeReadError retries only after a wake-triggered ReadTasks failure.
// It stops retrying once ReadTasks succeeds (even if it returns empty) to avoid DB pressure.
func (c *Client) recheckClientDeliveryTasksAfterWakeReadError(
	queue runnerQueue,
	lastTS time.Time,
	lastTask uuid.UUID,
	batchSize int,
	cfg config.DeliveryRunner,
) ([]*store.DeliveryTask, bool) {
	maxAttempts := cfg.WakeReadRetryMaxAttempts
	if maxAttempts <= 0 {
		return nil, false
	}
	backoff := cfg.WakeReadRetryBackoffInitial
	if backoff <= 0 {
		backoff = 50 * time.Millisecond
	}
	maxBackoff := cfg.WakeReadRetryBackoffMax
	if maxBackoff <= 0 {
		maxBackoff = 1 * time.Second
	}

	for attempt := 0; attempt < maxAttempts; attempt++ {
		if c.ctx.Err() != nil {
			return nil, true
		}
		select {
		case <-c.ctx.Done():
			return nil, true
		case <-time.After(backoff):
		}

		tasks, err := queue.readTasks(c.ctx, c.scanSeq, lastTS, lastTask, batchSize)
		if err == nil {
			// Success (may be empty): stop retrying immediately.
			return tasks, false
		}

		// Increase backoff up to maxBackoff.
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
	return nil, false
}
