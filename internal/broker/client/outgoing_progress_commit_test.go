package client

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/proto/proto_session"
)

func waitForCommits(t *testing.T, center *countingSessionCenter, want int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for center.commitCount() < want && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
}

// TestRecordOutgoingTerminalAcksCommitsByCount verifies the count-based trigger fires once the
// configured ACK threshold is reached, and that bumping the counter does not double-commit while
// a commit is in flight.
func TestRecordOutgoingTerminalAcksCommitsByCount(t *testing.T) {
	center := &countingSessionCenter{fakeSessionCenter: &fakeSessionCenter{}}
	c := NewClient(&bufferConn{}, WithSessionCenter(center))
	c.ID = "client-commit-count"

	cfg := config.DeliveryRunner{OutgoingCommitMaxAcks: 3}

	c.recordOutgoingTerminalAcks(2, cfg) // below threshold, no commit
	if got := center.commitCount(); got != 0 {
		t.Fatalf("expected no commit below threshold, got %d", got)
	}

	c.recordOutgoingTerminalAcks(1, cfg) // reaches threshold -> commit
	waitForCommits(t, center, 1)
	if got := center.commitCount(); got != 1 {
		t.Fatalf("expected exactly 1 commit at threshold, got %d", got)
	}
	if len(center.commits) > 0 && center.commits[0].GetClientID() != c.ID {
		t.Fatalf("commit carried wrong client id: %s", center.commits[0].GetClientID())
	}
}

// TestMaybeTimedOutgoingCommit verifies the time-based trigger fires when ACKs are pending and the
// interval has elapsed, and stays silent when nothing has changed since the last commit.
func TestMaybeTimedOutgoingCommit(t *testing.T) {
	center := &countingSessionCenter{fakeSessionCenter: &fakeSessionCenter{}}
	c := NewClient(&bufferConn{}, WithSessionCenter(center))
	c.ID = "client-commit-timed"

	// No pending acks -> no commit even with a tiny interval.
	c.maybeTimedOutgoingCommit(config.DeliveryRunner{OutgoingCommitInterval: time.Nanosecond})
	if got := center.commitCount(); got != 0 {
		t.Fatalf("expected no commit without pending acks, got %d", got)
	}

	// Pending ack + elapsed interval -> exactly one commit.
	c.recordOutgoingTerminalAcks(1, config.DeliveryRunner{OutgoingCommitMaxAcks: 0})
	c.maybeTimedOutgoingCommit(config.DeliveryRunner{OutgoingCommitInterval: time.Nanosecond})
	waitForCommits(t, center, 1)
	if got := center.commitCount(); got != 1 {
		t.Fatalf("expected exactly 1 timed commit, got %d", got)
	}
}

func TestMaybeCommitOutgoingProgressSkipsAfterLifecycleCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	center := &countingSessionCenter{fakeSessionCenter: &fakeSessionCenter{}}
	c := NewClient(&bufferConn{}, WithSessionCenter(center), WithLifecycleContext(ctx))
	c.ID = "client-commit-canceled"
	c.outgoingAcksSinceCommit.Store(1)

	c.maybeCommitOutgoingProgress()
	time.Sleep(20 * time.Millisecond)

	if got := center.commitCount(); got != 0 {
		t.Fatalf("expected no commit after lifecycle cancel, got %d", got)
	}
	if c.outgoingCommitInFlight.Load() {
		t.Fatal("commit in-flight flag must not remain set after skipped commit")
	}
}

func TestMaybeCommitOutgoingProgressUsesBackgroundWaitGroup(t *testing.T) {
	center := &blockingCommitSessionCenter{
		fakeSessionCenter: &fakeSessionCenter{},
		started:           make(chan struct{}),
		release:           make(chan struct{}),
	}
	var wg sync.WaitGroup
	c := NewClient(&bufferConn{}, WithSessionCenter(center), WithBackgroundTaskWaitGroup(&wg))
	c.ID = "client-commit-wg"
	c.outgoingAcksSinceCommit.Store(1)

	c.maybeCommitOutgoingProgress()
	select {
	case <-center.started:
	case <-time.After(time.Second):
		t.Fatal("commit did not start")
	}

	waitDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
		t.Fatal("background wait group finished while commit was still blocked")
	case <-time.After(20 * time.Millisecond):
	}

	close(center.release)
	select {
	case <-waitDone:
	case <-time.After(time.Second):
		t.Fatal("background wait group did not finish after commit release")
	}
}

func TestCloseFlushesPendingOutgoingProgress(t *testing.T) {
	center := &countingSessionCenter{fakeSessionCenter: &fakeSessionCenter{}}
	c := NewClient(&bufferConn{}, WithSessionCenter(center))
	c.ID = "client-close-flush"
	c.ctx, c.cancel = context.WithCancelCause(context.Background())
	c.outgoingAcksSinceCommit.Store(1)

	if err := c.close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if got := center.commitCount(); got != 1 {
		t.Fatalf("expected close to flush one outgoing progress commit, got %d", got)
	}
}

type blockingCommitSessionCenter struct {
	*fakeSessionCenter
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (c *blockingCommitSessionCenter) CommitOutgoingProgress(ctx context.Context, request *proto_session.CommitOutgoingProgressRequest) error {
	c.once.Do(func() { close(c.started) })
	select {
	case <-c.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
