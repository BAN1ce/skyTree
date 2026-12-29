package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	deliveryevent "github.com/BAN1ce/skyTree/internal/broker/delivery/event"
	delivery_notify "github.com/BAN1ce/skyTree/internal/broker/delivery/notify"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	pb "github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type wakeReader struct {
	mu     sync.Mutex
	center ownerResolverTestSessionCenter
	fail   bool
}

func (r *wakeReader) GetSessionOwners(ctx context.Context, req *pb.ReadSessionOwnersRequest) (*pb.ReadSessionOwnersResponse, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail {
		return nil, errors.New("read unavailable")
	}
	return r.center.GetSessionOwners(ctx, req)
}

type wakeEvents struct {
	sync.Mutex
	dispatcherTestEvent
}

func newWakeDispatcher(r SessionOwnerReader, events *dispatcherTestEvent) Dispatcher {
	return NewDispatcher(DispatcherConfig{}, NewOwnerResolver(r, nil, 0), events, WithBatchedWakeOwners(r))
}

func TestWakeBatchConcurrent(t *testing.T) {
	r := &wakeReader{center: ownerResolverTestSessionCenter{owners: map[string]*pb.SessionOwner{
		"A/device": {NodeID: 1, Online: true},
		"B/device": {NodeID: 2, Online: true},
	}}}
	events := &wakeEvents{}
	d := NewDispatcher(DispatcherConfig{}, NewOwnerResolver(r, nil, 0), events, WithBatchedWakeOwners(r))
	start := make(chan struct{})
	done := make(chan error, 64)
	for i := 0; i < 64; i++ {
		id := []string{"A/device", "B/device"}[i%2]
		go func() { <-start; done <- d.WakeClients(t.Context(), id, []ClientPlan{{ClientID: id}}) }()
	}
	close(start)
	for range 64 {
		require.NoError(t, <-done)
	}
	require.Less(t, r.center.batchCalls, 64)
	for _, q := range r.center.queries {
		require.Equal(t, CollectUniqueClientIDs(q), q)
	}
	require.Len(t, events.calls, 64)
	for _, c := range events.calls {
		require.Equal(t, []string{c.topic}, c.clientIDs)
		require.Equal(t, r.center.owners[c.topic].NodeID, c.nodeID)
	}
}

func TestWakeBatchFailureAndTakeover(t *testing.T) {
	r := &wakeReader{fail: true}
	events := &dispatcherTestEvent{}
	d := newWakeDispatcher(r, events)
	wake := func() error { return d.WakeClients(t.Context(), "topic", []ClientPlan{{ClientID: "x"}}) }
	require.ErrorIs(t, wake(), persistence.ErrRetryable)
	require.Empty(t, events.calls)
	r.fail = false
	require.NoError(t, wake())
	require.Empty(t, events.calls)
	r.center.owners = map[string]*pb.SessionOwner{"x": {NodeID: 2, Online: true}}
	require.NoError(t, wake())
	r.center.owners["x"] = &pb.SessionOwner{NodeID: 3, Online: true}
	require.NoError(t, wake())
	require.Len(t, events.calls, 2)
	require.EqualValues(t, 2, events.calls[0].nodeID)
	require.EqualValues(t, 3, events.calls[1].nodeID)
}

func (e *wakeEvents) NotifyToNode(ctx context.Context, node uint64, topic string, ids []string, k deliveryevent.Kind, p []byte, o map[string]delivery_notify.ClientDeliveryOptions) error {
	e.Lock()
	defer e.Unlock()
	return e.dispatcherTestEvent.NotifyToNode(ctx, node, topic, ids, k, p, o)
}

type wakeReaderFunc func(context.Context, *pb.ReadSessionOwnersRequest) (*pb.ReadSessionOwnersResponse, error)

func (f wakeReaderFunc) GetSessionOwners(ctx context.Context, q *pb.ReadSessionOwnersRequest) (*pb.ReadSessionOwnersResponse, error) {
	return f(ctx, q)
}

func TestWakeBatchCancelAndInFlightTakeover(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	reader := wakeReaderFunc(func(ctx context.Context, q *pb.ReadSessionOwnersRequest) (*pb.ReadSessionOwnersResponse, error) {
		node := uint64(calls.Add(1))
		if node == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return (&ownerResolverTestSessionCenter{owners: map[string]*pb.SessionOwner{"x": {Online: true, NodeID: node}}}).GetSessionOwners(ctx, q)
	})
	events := &wakeEvents{}
	d := NewDispatcher(DispatcherConfig{}, NewOwnerResolver(reader, nil, 0), events, WithBatchedWakeOwners(reader))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := make(chan error, 1)
	go func() { first <- d.WakeClients(ctx, "old", []ClientPlan{{ClientID: "x"}}) }()
	<-started
	cancel()
	require.ErrorIs(t, <-first, context.Canceled)
	require.NoError(t, d.WakeClients(t.Context(), "new", []ClientPlan{{ClientID: "x"}}))
	close(release)
	require.Len(t, events.calls, 1)
	require.EqualValues(t, 2, events.calls[0].nodeID)
}

func TestWakeBatchIncompleteReadKeepsPlan(t *testing.T) {
	reader := wakeReaderFunc(func(context.Context, *pb.ReadSessionOwnersRequest) (*pb.ReadSessionOwnersResponse, error) {
		return &pb.ReadSessionOwnersResponse{}, nil
	})
	events := &dispatcherTestEvent{}
	tasks := &publisherTestTaskStore{}
	p := Publisher{taskStore: tasks, dispatcher: newWakeDispatcher(reader, events)}
	plan := publishPlan{ID: uuid.New(), Created: time.Now(), Route: RouteResult{Plans: []ClientPlan{{ClientID: "A", StateEpoch: 2, DeliveryQoS: 1}}}}
	require.ErrorIs(t, p.deliverRemaining(t.Context(), &plan), persistence.ErrRetryable)
	require.Empty(t, plan.Route.Plans)
	require.Len(t, plan.Wake, 1)
	require.Empty(t, events.calls)
	// Reload the wake-only checkpoint through the real publisher start path.
	raw, err := json.Marshal(plan)
	require.NoError(t, err)
	j := &recoveryJournal{testJournal: testJournal{done: make(chan struct{})}, pending: raw}
	owner := &ownerResolverTestSessionCenter{owners: map[string]*pb.SessionOwner{"A": {NodeID: 3, Online: true}}}
	resumed, err := NewPublisher(PublisherConfig{}, PublisherDeps{
		Router:  &publisherTestRouter{err: errors.New("must not rematch")},
		Journal: j, TaskStore: tasks, Dispatcher: newWakeDispatcher(owner, events),
	})
	require.NoError(t, err)
	require.NoError(t, resumed.Start(t.Context()))
	defer resumed.Stop()
	j.wait(t)
	require.Len(t, tasks.appended, 1)
	require.Len(t, events.calls, 1)
}

func TestWakeBatchFanoutDoesNotNotifyOfflineOrStaleLocal(t *testing.T) {
	r := &ownerResolverTestSessionCenter{owners: map[string]*pb.SessionOwner{
		"online":  {NodeID: 3, Online: true},
		"offline": {NodeID: 1, Online: false},
	}}
	e := &dispatcherTestEvent{}
	d := NewDispatcher(DispatcherConfig{LocalNodeID: 1}, NewOwnerResolver(r, staleWakeClients{}, 1), e, WithBatchedWakeOwners(r))
	require.NoError(t, d.WakeClients(t.Context(), "multi", []ClientPlan{
		{ClientID: "online"}, {ClientID: "online"}, {ClientID: "offline"}, {ClientID: "missing"},
	}))
	require.Equal(t, [][]string{{"online", "offline", "missing"}}, r.queries)
	require.Len(t, e.calls, 1)
	require.EqualValues(t, 3, e.calls[0].nodeID)
	require.Equal(t, []string{"online"}, e.calls[0].clientIDs)
}

type staleWakeClients struct{}

func (staleWakeClients) ReadClient(string) (any, bool) { return struct{}{}, true }
