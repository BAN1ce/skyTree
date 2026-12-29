package delivery

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/grpc/nodepb"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type appendFailure struct{ code codes.Code }

func (f appendFailure) AppendQueue(context.Context, uint64, *nodepb.AppendQueueRequest) (*nodepb.AppendQueueResponse, error) {
	return nil, status.Error(f.code, "injected")
}

func TestRemoteAppendClassification(t *testing.T) {
	for _, tc := range []struct {
		code  codes.Code
		retry bool
	}{
		{codes.Unavailable, true}, {codes.DeadlineExceeded, true}, {codes.InvalidArgument, false}, {codes.PermissionDenied, false},
	} {
		w := QueueWriter{nodes: []uint64{2}, local: 1, remote: appendFailure{tc.code}}
		_, _, err := w.AppendClientTask(t.Context(), time.Now(), "a", uuid.New(), ClientPlan{StateEpoch: 4})
		require.Equal(t, tc.retry, persistence.IsRetryable(err), tc.code.String())
		require.Equal(t, tc.code, status.Code(err))
	}
}

// Only a successful durable append, including an idempotent replay, may
// release the plan. Lose the first reply before or after committing.
type uncertainQueue struct {
	persistence.ClientDeliveryStore
	before   bool
	attempts []persistence.DeliveryTask
	stored   map[uuid.UUID]bool
}

func (q *uncertainQueue) AppendDeliveryTask(_ context.Context, t persistence.DeliveryTask) (persistence.DeliveryAppendStatus, error) {
	q.attempts = append(q.attempts, t)
	if len(q.attempts) == 1 {
		if !q.before {
			q.stored[t.TaskID] = true
		}
		return 0, persistence.ErrRetryable
	}
	if q.stored[t.TaskID] {
		return persistence.DeliveryAppendDuplicate, nil
	}
	q.stored[t.TaskID] = true
	return persistence.DeliveryAppendInserted, nil
}

func TestRemotePlanResolvesUnknownAppend(t *testing.T) {
	for _, before := range []bool{true, false} {
		q := &uncertainQueue{before: before, stored: map[uuid.UUID]bool{}}
		tasks, err := NewClientDeliveryTaskStore(q)
		require.NoError(t, err)
		receiver := &QueueWriter{nodes: []uint64{2}, local: 2, TaskStore: tasks}
		writer := &QueueWriter{nodes: receiver.nodes, local: 1, remote: inlinePeer{receiver}, TaskStore: tasks}
		j := &recoveryJournal{testJournal: testJournal{done: make(chan struct{})}, checkpoint: make(chan []byte, 2)}
		d := &publisherTestDispatcher{}
		route := &RouteResult{Plans: []ClientPlan{{ClientID: "tenant/dev", StateEpoch: 4, DeliveryQoS: 1}}}
		p, err := NewPublisher(PublisherConfig{InlineQoS1: true}, PublisherDeps{Router: &publisherTestRouter{result: route}, Journal: j, TaskStore: writer, Dispatcher: d})
		require.NoError(t, err)
		require.NoError(t, p.Start(t.Context()))
		defer p.Stop()
		mid := uuid.New()
		require.NoError(t, p.Publish(t.Context(), &brokerpublish.Message{MessageID: mid, FreshQoS1ID: true, SendClientID: "src", Publish: &packets.Publish{Topic: "t", QoS: 1, Payload: []byte("original")}}))
		var pending publishPlan
		select {
		case raw := <-j.checkpoint:
			require.NoError(t, json.Unmarshal(raw, &pending))
		case <-time.After(time.Second):
			t.Fatal("missing retry checkpoint")
		}
		require.Positive(t, pending.RetryAt)
		require.Equal(t, mid, pending.ID)
		require.NotEmpty(t, pending.Route.Plans[0].InlinePayload)
		j.wait(t)
		require.Len(t, q.attempts, 2)
		require.Equal(t, q.attempts[0], q.attempts[1])
		require.True(t, q.stored[deterministicDeliveryTaskID("tenant/dev", 4, mid)])
		require.Len(t, q.stored, 1)
		require.Len(t, d.wakes, 1)
	}
}

type uncertainReply struct{ reply *nodepb.AppendQueueResponse }

func (r uncertainReply) AppendQueue(context.Context, uint64, *nodepb.AppendQueueRequest) (*nodepb.AppendQueueResponse, error) {
	return r.reply, nil
}

func TestRemoteAppendRequiresMatchingReceipt(t *testing.T) {
	mid := uuid.New()
	plan := ClientPlan{StateEpoch: 7}
	for _, reply := range []*nodepb.AppendQueueResponse{
		nil,
		{Status: 256 + uint32(persistence.DeliveryAppendStale)},
		{Status: uint32(persistence.DeliveryAppendDuplicate), TaskID: deterministicDeliveryTaskID("a", 6, mid).String()},
		{Status: uint32(persistence.DeliveryAppendInserted), TaskID: uuid.Nil.String()},
	} {
		w := QueueWriter{nodes: []uint64{2}, local: 1, remote: uncertainReply{reply}}
		_, s, err := w.AppendClientTask(t.Context(), time.Now(), "a", mid, plan)
		require.True(t, persistence.IsRetryable(err))
		require.Equal(t, persistence.DeliveryAppendUnknown, s)
	}
}
