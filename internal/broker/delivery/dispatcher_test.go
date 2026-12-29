package delivery

import (
	"context"
	"errors"
	"testing"
	"time"

	deliveryevent "github.com/BAN1ce/skyTree/internal/broker/delivery/event"
	delivery_notify "github.com/BAN1ce/skyTree/internal/broker/delivery/notify"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/google/uuid"
)

func TestDispatcherWakeClientsGroupsByOwnerNodeAndRetries(t *testing.T) {
	resolver := &dispatcherTestOwnerResolver{owners: map[string]uint64{
		"c1": 7,
		"c2": 8,
	}}
	eventErr := errors.New("temporary notify failure")
	event := &dispatcherTestEvent{errSeqByNode: map[uint64][]error{8: {eventErr, nil}}}
	dispatcher := NewDispatcher(DispatcherConfig{
		LocalNodeID:      7,
		WakeMaxAttempts:  2,
		WakeRetryBackoff: time.Nanosecond,
	}, resolver, event)

	err := dispatcher.WakeClients(context.Background(), "topic/a", []ClientPlan{
		{ClientID: "c1"},
		{ClientID: "c2"},
		{ClientID: "c1"},
	})
	if err != nil {
		t.Fatalf("WakeClients error: %v", err)
	}
	if len(event.calls) != 3 {
		t.Fatalf("expected local once and remote retry, got %d calls", len(event.calls))
	}
	if event.calls[0].kind != deliveryevent.KindWake {
		t.Fatalf("expected wake kind, got %v", event.calls[0].kind)
	}
}

func TestDispatcherNotifyQoS0DirectCarriesClientOptions(t *testing.T) {
	resolver := &dispatcherTestOwnerResolver{owners: map[string]uint64{
		"c1": 7,
		"c2": 8,
	}}
	event := &dispatcherTestEvent{}
	dispatcher := NewDispatcher(DispatcherConfig{LocalNodeID: 7}, resolver, event)

	err := dispatcher.NotifyQoS0Direct(context.Background(), &brokerpublish.Message{
		SendClientID: "pub",
		Publish:      &packets.Publish{Topic: "topic/a", QoS: 0, Payload: []byte("payload")},
	}, &RouteResult{Plans: []ClientPlan{
		{ClientID: "c1", WinnerNoLocal: true, WinnerRAP: false, SubscriptionIDsJSON: "[1]"},
		{ClientID: "c2", WinnerRAP: true, SubscriptionIDsJSON: "[2]"},
	}})
	if err != nil {
		t.Fatalf("NotifyQoS0Direct error: %v", err)
	}
	if len(event.calls) != 2 {
		t.Fatalf("expected two node notifications, got %d", len(event.calls))
	}
	for _, call := range event.calls {
		if call.kind != deliveryevent.KindQoS0Direct {
			t.Fatalf("expected direct kind, got %v", call.kind)
		}
		if len(call.payload) == 0 {
			t.Fatal("expected encoded direct payload")
		}
		for _, clientID := range call.clientIDs {
			opts := call.clientOptions[clientID]
			if clientID == "c1" && (!opts.NoLocal || opts.RAP || opts.SubscriptionIDsJSON != "[1]") {
				t.Fatalf("unexpected c1 options %+v", opts)
			}
			if clientID == "c2" && (opts.NoLocal || !opts.RAP || opts.SubscriptionIDsJSON != "[2]") {
				t.Fatalf("unexpected c2 options %+v", opts)
			}
		}
	}
}

func TestDispatcherWakeSharedTaskDelegatesToEvent(t *testing.T) {
	event := &dispatcherTestEvent{}
	dispatcher := NewDispatcher(DispatcherConfig{}, nil, event)
	taskID := uuid.New()

	err := dispatcher.WakeSharedTask(context.Background(), &sharedsubscription.ShareGroupTask{
		ShareGroup:  "$share/group/topic/a",
		TopicFilter: "topic/a",
		TaskID:      taskID,
	})
	if err != nil {
		t.Fatalf("WakeSharedTask error: %v", err)
	}
	if len(event.sharedWakeCalls) != 1 {
		t.Fatalf("expected one shared wake, got %d", len(event.sharedWakeCalls))
	}
	if event.sharedWakeCalls[0].TaskID != taskID.String() {
		t.Fatalf("shared wake task ID = %q, want %s", event.sharedWakeCalls[0].TaskID, taskID)
	}
}

type dispatcherTestOwnerResolver struct {
	owners map[string]uint64
}

func (r *dispatcherTestOwnerResolver) ResolveOnlineOwnerNodes(_ context.Context, clientIDs []string, _ *OwnerLookupCache) map[string]uint64 {
	out := make(map[string]uint64, len(clientIDs))
	for _, clientID := range clientIDs {
		if nodeID, ok := r.owners[clientID]; ok {
			out[clientID] = nodeID
		}
	}
	return out
}

type dispatcherNotifyCall struct {
	nodeID        uint64
	topic         string
	clientIDs     []string
	kind          deliveryevent.Kind
	payload       []byte
	clientOptions map[string]delivery_notify.ClientDeliveryOptions
}

type dispatcherTestEvent struct {
	calls           []dispatcherNotifyCall
	sharedWakeCalls []delivery_notify.SharedWakePayload
	errSeqByNode    map[uint64][]error
}

func (e *dispatcherTestEvent) AddListener(context.Context, string, delivery_notify.NotifyHandler) (string, string, error) {
	return "", "", nil
}

func (e *dispatcherTestEvent) DeleteListener(context.Context, string, string) error {
	return nil
}

func (e *dispatcherTestEvent) NotifyToNode(_ context.Context, nodeID uint64, topic string, clientIDs []string, kind deliveryevent.Kind, payload []byte, clientOptions map[string]delivery_notify.ClientDeliveryOptions) error {
	e.calls = append(e.calls, dispatcherNotifyCall{
		nodeID:        nodeID,
		topic:         topic,
		clientIDs:     append([]string(nil), clientIDs...),
		kind:          kind,
		payload:       append([]byte(nil), payload...),
		clientOptions: cloneClientDeliveryOptions(clientOptions),
	})
	if e.errSeqByNode != nil && len(e.errSeqByNode[nodeID]) > 0 {
		err := e.errSeqByNode[nodeID][0]
		e.errSeqByNode[nodeID] = e.errSeqByNode[nodeID][1:]
		return err
	}
	return nil
}

func (e *dispatcherTestEvent) NotifySharedWake(_ context.Context, payload delivery_notify.SharedWakePayload) error {
	e.sharedWakeCalls = append(e.sharedWakeCalls, payload)
	return nil
}

func cloneClientDeliveryOptions(in map[string]delivery_notify.ClientDeliveryOptions) map[string]delivery_notify.ClientDeliveryOptions {
	out := make(map[string]delivery_notify.ClientDeliveryOptions, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

var _ OwnerResolver = (*dispatcherTestOwnerResolver)(nil)
var _ delivery_notify.ClientDeliveryEvent = (*dispatcherTestEvent)(nil)
