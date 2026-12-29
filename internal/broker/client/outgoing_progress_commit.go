package client

import (
	"context"
	"time"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/proto/proto_session"
)

// Periodic in-flight commit of downlink delivery progress.
//
// 在线定期保存 QoS 1/2 的报文标识和握手阶段，断开时再保存最终状态。
// 断开前进程意外退出时，只能恢复最近一次成功提交的快照。

// recordOutgoingTerminalAcks counts downlink terminal ACKs (QoS1 PUBACK / QoS2 PUBCOMP) and
// triggers a count-based commit once OutgoingCommitMaxAcks is reached.
func (c *Client) recordOutgoingTerminalAcks(n int, cfg config.DeliveryRunner) {
	if c == nil || n <= 0 {
		return
	}
	pending := c.outgoingAcksSinceCommit.Add(int64(n))
	if cfg.OutgoingCommitMaxAcks > 0 && pending >= int64(cfg.OutgoingCommitMaxAcks) {
		c.maybeCommitOutgoingProgress()
	}
}

// maybeTimedOutgoingCommit triggers a time-based commit when at least one ACK has accumulated and
// OutgoingCommitInterval has elapsed since the last commit. It is called from the delivery runner
// loop, which is woken frequently enough (inflight tick, or a capped idle wait) to honor the interval.
func (c *Client) maybeTimedOutgoingCommit(cfg config.DeliveryRunner) {
	if c == nil || cfg.OutgoingCommitInterval <= 0 {
		return
	}
	if c.outgoingAcksSinceCommit.Load() <= 0 {
		return
	}
	last := c.lastOutgoingCommitUnixNano.Load()
	if last != 0 && time.Since(time.Unix(0, last)) < cfg.OutgoingCommitInterval {
		return
	}
	c.maybeCommitOutgoingProgress()
}

// hasPendingOutgoingCommit reports whether downlink progress has advanced since the last commit.
func (c *Client) hasPendingOutgoingCommit() bool {
	return c != nil && c.outgoingAcksSinceCommit.Load() > 0
}

// maybeCommitOutgoingProgress starts an asynchronous progress commit unless one is already running.
// The single-in-flight guard coalesces bursts of triggers into one raft write at a time.
func (c *Client) maybeCommitOutgoingProgress() {
	if c == nil {
		return
	}
	lifecycleCtx := c.brokerLifecycleContext()
	select {
	case <-lifecycleCtx.Done():
		return
	default:
	}
	if !c.outgoingCommitInFlight.CompareAndSwap(false, true) {
		return
	}
	var wg interface {
		Add(int)
		Done()
	}
	if c.component != nil && c.component.backgroundTaskWG != nil {
		wg = c.component.backgroundTaskWG
		wg.Add(1)
	}
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		c.commitOutgoingProgressToSession(lifecycleCtx)
	}()
}

// commitOutgoingProgressToSession snapshots the current downlink progress and writes it to the
// session store. It runs in its own goroutine and never blocks the ACK path. On success it reduces
// the pending-ack counter by the amount observed at snapshot time, so ACKs that arrive during the
// write are preserved for the next commit.
func (c *Client) commitOutgoingProgressToSession(baseCtx context.Context) {
	defer c.outgoingCommitInFlight.Store(false)

	if c == nil || c.component == nil || c.component.sessionCenter == nil {
		return
	}
	clientID := c.getID()
	if clientID == "" {
		return
	}
	acks := c.outgoingAcksSinceCommit.Load()
	if acks <= 0 {
		return
	}

	unfinished := c.collectOutgoingUnfinishedMessages()
	if unfinished == nil {
		unfinished = make([]*proto_session.UnfinishedMessage, 0)
	}

	if baseCtx == nil {
		baseCtx = c.brokerLifecycleContext()
	}
	select {
	case <-baseCtx.Done():
		return
	default:
	}
	ctx, cancel := context.WithTimeout(baseCtx, 3*time.Second)
	defer cancel()

	if err := c.component.sessionCenter.CommitOutgoingProgress(ctx, &proto_session.CommitOutgoingProgressRequest{
		ClientID:           clientID,
		UnfinishedMessages: unfinished,
		OwnerToken:         c.getOwnerToken(),
		NowUnixNano:        time.Now().UnixNano(),
	}); err != nil {
		logger.Logger.Debug().
			Err(err).
			Str("client", c.metaString()).
			Msg("failed to commit outgoing delivery progress to session")
		return
	}

	c.lastOutgoingCommitUnixNano.Store(time.Now().UnixNano())
	c.outgoingAcksSinceCommit.Add(-acks)
}

func (c *Client) flushOutgoingProgressBeforeClose(baseCtx context.Context) {
	if c == nil || !c.hasPendingOutgoingCommit() {
		return
	}
	if !c.outgoingCommitInFlight.CompareAndSwap(false, true) {
		return
	}
	c.commitOutgoingProgressToSession(baseCtx)
}
