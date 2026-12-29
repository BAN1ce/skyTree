package delivery

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/google/uuid"
)

func TestPublisherPublishRoutesPersistedDelivery(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(100, 0)
	messageID := uuid.MustParse("00000000-0000-0000-0000-000000000101")
	sharedGroup := "$share/group/topic/a"
	router := &publisherTestRouter{result: &RouteResult{
		Plans: []ClientPlan{
			{ClientID: "c1", StateEpoch: 11, DeliveryQoS: 1},
			{ClientID: "c2", StateEpoch: 12, DeliveryQoS: 2},
		},
		ShareGroupTasks: []ShareGroupTask{{
			ShareGroup:      sharedGroup,
			TopicFilter:     "topic/a",
			DeliveryQoS:     1,
			PublishQoS:      1,
			PublisherClient: "pub",
		}},
	}}
	taskStore := &publisherTestTaskStore{messageID: messageID}
	sharedStore := &publisherTestSharedStore{}
	dispatcher := &publisherTestDispatcher{}
	journal := &testJournal{done: make(chan struct{})}
	publisher, err := NewPublisher(PublisherConfig{

		Now: func() time.Time { return now },
	}, PublisherDeps{Journal: journal,
		Router:     router,
		TaskStore:  taskStore,
		Shared:     sharedStore,
		Dispatcher: dispatcher,
	})
	if err != nil {
		t.Fatalf("NewPublisher error: %v", err)
	}

	if err = publisher.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer publisher.Stop()
	err = publisher.Publish(ctx, &brokerpublish.Message{
		MessageID:    messageID,
		SendClientID: "pub",
		Publish: &packets.Publish{
			Topic:   "topic/a",
			QoS:     1,
			Payload: []byte("payload"),
		},
	})
	if err != nil {
		t.Fatalf("Publish error: %v", err)
	}

	journal.wait(t)
	if len(taskStore.saved) != 1 {
		t.Fatalf("expected one saved payload, got %d", len(taskStore.saved))
	}
	if len(taskStore.appended) != 2 {
		t.Fatalf("expected two client tasks, got %d", len(taskStore.appended))
	}
	if len(sharedStore.appended) != 1 {
		t.Fatalf("expected one shared task, got %d", len(sharedStore.appended))
	}
	if sharedStore.appended[0].TaskID != messageID {
		t.Fatalf("shared task ID = %s, want message ID %s", sharedStore.appended[0].TaskID, messageID)
	}
	if len(dispatcher.wakes) != 1 {
		t.Fatalf("expected one wake dispatch, got %d", len(dispatcher.wakes))
	}
	if dispatcher.directCalls != 0 {
		t.Fatalf("expected no direct dispatch, got %d", dispatcher.directCalls)
	}
}

func TestPublisherPublishUsesQoS0Direct(t *testing.T) {
	ctx := context.Background()
	router := &publisherTestRouter{result: &RouteResult{
		Plans: []ClientPlan{{ClientID: "c1", DeliveryQoS: 0}},
		ShareGroupTasks: []ShareGroupTask{{
			ShareGroup:  "$share/group/topic/a",
			TopicFilter: "topic/a",
			PublishQoS:  0,
		}},
	}}
	taskStore := &publisherTestTaskStore{messageID: uuid.New()}
	sharedStore := &publisherTestSharedStore{}
	dispatcher := &publisherTestDispatcher{}
	journal := &testJournal{done: make(chan struct{})}
	publisher, err := NewPublisher(PublisherConfig{}, PublisherDeps{Journal: journal,
		Router:     router,
		TaskStore:  taskStore,
		Shared:     sharedStore,
		Dispatcher: dispatcher,
	})
	if err != nil {
		t.Fatalf("NewPublisher error: %v", err)
	}

	if err = publisher.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer publisher.Stop()
	err = publisher.Publish(ctx, &brokerpublish.Message{
		SendClientID: "pub",
		Publish:      &packets.Publish{Topic: "topic/a", QoS: 0, Payload: []byte("payload")},
	})
	if err != nil {
		t.Fatalf("Publish error: %v", err)
	}

	if len(taskStore.saved) != 0 || len(taskStore.appended) != 0 || len(sharedStore.appended) != 0 {
		t.Fatalf("qos0 direct should skip persistence, saved=%d clientTasks=%d sharedTasks=%d", len(taskStore.saved), len(taskStore.appended), len(sharedStore.appended))
	}
	if dispatcher.directCalls != 1 {
		t.Fatalf("expected one direct dispatch, got %d", dispatcher.directCalls)
	}
	if len(dispatcher.wakes) != 0 {
		t.Fatalf("expected no wake dispatch, got %d", len(dispatcher.wakes))
	}
}

func TestPublisherPublishRefusesUncommittedPlan(t *testing.T) {
	ctx := context.Background()
	appendErr := errors.New("append failed")
	router := &publisherTestRouter{result: &RouteResult{
		Plans: []ClientPlan{{ClientID: "c1", DeliveryQoS: 1}},
	}}
	taskStore := &publisherTestTaskStore{
		messageID: uuid.New(),
	}
	journal := &testJournal{done: make(chan struct{})}
	journal.err = appendErr
	publisher, err := NewPublisher(PublisherConfig{}, PublisherDeps{Journal: journal, Dispatcher: &publisherTestDispatcher{},
		Router:    router,
		TaskStore: taskStore,
	})
	if err != nil {
		t.Fatalf("NewPublisher error: %v", err)
	}

	if err = publisher.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer publisher.Stop()
	err = publisher.Publish(ctx, &brokerpublish.Message{
		Publish: &packets.Publish{Topic: "topic/a", QoS: 1, Payload: []byte("payload")},
	})
	if !errors.Is(err, appendErr) {
		t.Fatalf("Publish error = %v, want append error", err)
	}
}

type publisherTestRouter struct {
	result *RouteResult
	err    error
}

func (r *publisherTestRouter) Route(context.Context, *packets.Publish, string) (*RouteResult, error) {
	return r.result, r.err
}

type savedPublishCall struct {
	ts                time.Time
	publisherClientID string
	publish           *packets.Publish
	messageID         uuid.UUID
}

type appendedClientTask struct {
	ts        time.Time
	clientID  string
	messageID uuid.UUID
	plan      ClientPlan
}

type publisherTestTaskStore struct {
	messageID uuid.UUID
	saveErr   error
	appendErr error
	saved     []savedPublishCall
	appended  []appendedClientTask
}

func (s *publisherTestTaskStore) SavePublishMessage(ctx context.Context, ts time.Time, publisherClientID string, publish *packets.Publish, messageID uuid.UUID) (uuid.UUID, error) {
	_ = ctx
	s.saved = append(s.saved, savedPublishCall{ts: ts, publisherClientID: publisherClientID, publish: publish, messageID: messageID})
	if s.saveErr != nil {
		return uuid.Nil, s.saveErr
	}
	if s.messageID != uuid.Nil {
		return s.messageID, nil
	}
	return messageID, nil
}

func (s *publisherTestTaskStore) AppendClientTask(ctx context.Context, ts time.Time, clientID string, messageID uuid.UUID, plan ClientPlan) (uuid.UUID, persistence.DeliveryAppendStatus, error) {
	_ = ctx
	s.appended = append(s.appended, appendedClientTask{ts: ts, clientID: clientID, messageID: messageID, plan: plan})
	if s.appendErr != nil {
		return uuid.Nil, persistence.DeliveryAppendUnknown, s.appendErr
	}
	return deterministicDeliveryTaskID(clientID, plan.StateEpoch, messageID), persistence.DeliveryAppendInserted, nil
}

type publisherTestSharedStore struct {
	existing *sharedsubscription.ShareGroupTask
	err      error
	appended []*sharedsubscription.ShareGroupTask
}

func (s *publisherTestSharedStore) AppendShareGroupTask(_ context.Context, _ time.Time, task *sharedsubscription.ShareGroupTask) error {
	s.appended = append(s.appended, task)
	return s.err
}

func (s *publisherTestSharedStore) QueryShareGroupTaskByMessageID(context.Context, string, uuid.UUID, []sharedsubscription.TaskStatus) (*sharedsubscription.ShareGroupTask, error) {
	return s.existing, s.err
}

type publisherWakeCall struct {
	topic string
	plans []ClientPlan
}

type publisherSharedWakeCall struct {
	ShareGroup  string
	TopicFilter string
	TaskID      uuid.UUID
}

type publisherTestDispatcher struct {
	wakes       []publisherWakeCall
	sharedWakes []publisherSharedWakeCall
	directCalls int
}

func (d *publisherTestDispatcher) WakeClients(_ context.Context, topic string, plans []ClientPlan) error {
	d.wakes = append(d.wakes, publisherWakeCall{topic: topic, plans: append([]ClientPlan(nil), plans...)})
	return nil
}

func (d *publisherTestDispatcher) WakeSharedTask(_ context.Context, task *sharedsubscription.ShareGroupTask) error {
	d.sharedWakes = append(d.sharedWakes, publisherSharedWakeCall{
		ShareGroup:  task.ShareGroup,
		TopicFilter: task.TopicFilter,
		TaskID:      task.TaskID,
	})
	return nil
}

func (d *publisherTestDispatcher) NotifyQoS0Direct(_ context.Context, msg *brokerpublish.Message, route *RouteResult) error {
	_ = msg
	_ = route
	d.directCalls++
	return nil
}

var _ Router = (*publisherTestRouter)(nil)
var _ PayloadTaskStore = (*publisherTestTaskStore)(nil)
var _ SharedTaskStore = (*publisherTestSharedStore)(nil)
var _ Dispatcher = (*publisherTestDispatcher)(nil)

func TestDeliveryPathFromPlanClassifiesSharedPlans(t *testing.T) {
	tests := []struct {
		name string
		plan ClientPlan
		want string
	}{
		{name: "normal", plan: ClientPlan{}, want: deliveryeventPathNormal},
		{name: "shared group", plan: ClientPlan{ShareGroup: "$share/g/t"}, want: deliveryeventPathShared},
		{name: "shared task id", plan: ClientPlan{SharedTaskID: uuid.New()}, want: deliveryeventPathShared},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DeliveryPathFromPlan(tt.plan); got != tt.want {
				t.Fatalf("DeliveryPathFromPlan() = %q, want %q", got, tt.want)
			}
		})
	}
}

type testJournal struct {
	done chan struct{}
	err  error
	body []byte
}

func (j *testJournal) CommitPlan(_ context.Context, _ uint64, _ uuid.UUID, b []byte, _ bool) (bool, error) {
	j.body = b
	return j.err == nil, j.err
}
func (j *testJournal) HasPlan(context.Context, uuid.UUID) (bool, error)               { return false, nil }
func (j *testJournal) PendingPlans(context.Context, uint64, func([]byte) error) error { return nil }
func (j *testJournal) FinishPlan(context.Context, uint64, uuid.UUID) error            { close(j.done); return nil }
func (j *testJournal) wait(t *testing.T) {
	t.Helper()
	select {
	case <-j.done:
	case <-time.After(3 * time.Second):
		t.Fatal("plan did not finish")
	}
}
func (j *testJournal) CheckpointPlan(_ context.Context, _ uint64, _ uuid.UUID, b []byte) error {
	j.body = b
	return nil
}
func (j *testJournal) PendingPlan(context.Context, uint64, uuid.UUID) ([]byte, error) {
	return j.body, nil
}
