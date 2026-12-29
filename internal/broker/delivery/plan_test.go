package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type recoveryJournal struct {
	testJournal
	checkpoint chan []byte
	pending    []byte
	accepted   bool
}

func (j *recoveryJournal) PendingPlans(_ context.Context, _ uint64, visit func([]byte) error) error {
	if j.pending != nil {
		return visit(j.pending)
	}
	return nil
}
func (j *recoveryJournal) HasPlan(context.Context, uuid.UUID) (bool, error) { return j.accepted, nil }
func (j *recoveryJournal) CheckpointPlan(_ context.Context, _ uint64, _ uuid.UUID, b []byte) error {
	j.checkpoint <- b
	return nil
}

type interruptedStore struct {
	publisherTestTaskStore
	blocked chan struct{}
}

func (s *interruptedStore) AppendClientTask(ctx context.Context, ts time.Time, id string, mid uuid.UUID, plan ClientPlan) (uuid.UUID, persistence.DeliveryAppendStatus, error) {
	if id == "C" {
		select {
		case <-s.blocked:
		case <-ctx.Done():
			return uuid.Nil, 0, ctx.Err()
		}
		return uuid.Nil, 0, persistence.ErrRetryable
	}
	return s.publisherTestTaskStore.AppendClientTask(ctx, ts, id, mid, plan)
}
func TestAcceptedPlanRestartsOnlyUnfinishedTargets(t *testing.T) {
	ctx := t.Context()
	id := uuid.New()
	journal := &recoveryJournal{testJournal: testJournal{err: context.DeadlineExceeded, done: make(chan struct{})}, accepted: true, checkpoint: make(chan []byte, 1)}
	tasks := &interruptedStore{blocked: make(chan struct{})}
	route := &RouteResult{Plans: []ClientPlan{{ClientID: "A", StateEpoch: 1}, {ClientID: "B", StateEpoch: 2, DeliveryQoS: 1}, {ClientID: "C", StateEpoch: 3, DeliveryQoS: 1}}}
	d := &publisherTestDispatcher{}
	p, err := NewPublisher(PublisherConfig{}, PublisherDeps{Router: &publisherTestRouter{result: route}, Journal: journal, TaskStore: tasks, Dispatcher: d})
	require.NoError(t, err)
	require.NoError(t, p.Start(ctx))
	defer p.Stop()
	result := make(chan error, 1)
	go func() {
		result <- p.Publish(ctx, &brokerpublish.Message{MessageID: id, SendClientID: "src", Publish: &packets.Publish{Topic: "a", QoS: 1}})
	}()
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("publish waited for C")
	}
	var original publishPlan
	require.NoError(t, json.Unmarshal(journal.body, &original))
	require.Len(t, original.Route.Plans, 3)
	close(tasks.blocked)
	select {
	case journal.pending = <-journal.checkpoint:
	case <-time.After(3 * time.Second):
		t.Fatal("missing failure checkpoint")
	}
	p.Stop()
	require.Len(t, tasks.appended, 2)
	require.Len(t, d.wakes, 1)
	resumed := &publisherTestTaskStore{}
	p2, err := NewPublisher(PublisherConfig{}, PublisherDeps{Router: &publisherTestRouter{err: errors.New("must never rematch")}, Journal: journal, TaskStore: resumed, Dispatcher: &publisherTestDispatcher{}})
	require.NoError(t, err)
	require.NoError(t, p2.Start(ctx))
	defer p2.Stop()
	journal.wait(t)
	require.Len(t, resumed.appended, 1)
	require.Equal(t, id, resumed.appended[0].messageID)
	require.Equal(t, route.Plans[2], resumed.appended[0].plan)
}

type failedWake struct{ publisherTestDispatcher }

func (d *failedWake) WakeClients(context.Context, string, []ClientPlan) error {
	return context.DeadlineExceeded
}
func TestWakeFailureDoesNotReappend(t *testing.T) {
	tasks := &publisherTestTaskStore{}
	p := Publisher{taskStore: tasks, dispatcher: &failedWake{}}
	plan := publishPlan{ID: uuid.New(), Created: time.Now(), Route: RouteResult{Plans: []ClientPlan{{ClientID: "A", StateEpoch: 2, DeliveryQoS: 1}}}}
	require.ErrorIs(t, p.deliverRemaining(t.Context(), &plan), context.DeadlineExceeded)
	require.Empty(t, plan.Route.Plans)
	require.Len(t, plan.Wake, 1)
	p.dispatcher = &publisherTestDispatcher{}
	require.NoError(t, p.deliverRemaining(t.Context(), &plan))
	require.Empty(t, plan.Wake)
	require.Len(t, tasks.appended, 1)
}
