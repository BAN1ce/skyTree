package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/grpc/nodepb"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/message/serializer"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestSingleTargetBodySurvivesPlan(t *testing.T) {
	j := &testJournal{done: make(chan struct{})}
	s := &publisherTestTaskStore{}
	d := &publisherTestDispatcher{}
	route := &RouteResult{Plans: []ClientPlan{{ClientID: "target", StateEpoch: 4, DeliveryQoS: 1}}}
	cfg := PublisherConfig{InlineQoS1: true}
	p, err := NewPublisher(cfg, PublisherDeps{Router: &publisherTestRouter{result: route}, Journal: j, TaskStore: s, Dispatcher: d})
	require.NoError(t, err)
	require.NoError(t, p.Start(t.Context()))
	defer p.Stop()
	m := &brokerpublish.Message{MessageID: uuid.New(), FreshQoS1ID: true, SendClientID: "sender", Publish: &packets.Publish{Topic: "a", QoS: 1, PacketID: 10, Payload: []byte("original")}}
	require.NoError(t, p.Publish(t.Context(), m))
	j.wait(t)
	require.Empty(t, s.saved, "unexpected separate payload write")
	require.Len(t, s.appended, 1)
	m.Publish.Payload[0] = 'x'
	require.Empty(t, route.Plans[0].InlinePayload)
	require.Empty(t, d.wakes[0].plans[0].InlinePayload)
	var saved publishPlan
	require.NoError(t, json.Unmarshal(j.body, &saved))
	raw := saved.Route.Plans[0].InlinePayload
	require.Equal(t, raw, s.appended[0].plan.InlinePayload)
	body, err := serializer.Serializer.Decode(raw)
	require.NoError(t, err)
	require.Equal(t, m.MessageID, body.MessageID)
	require.Equal(t, "sender", body.SendClientID)
	require.Equal(t, "original", string(body.GetPublish().Payload))
	require.Zero(t, body.GetPublish().PacketID)

	// Restart loses in-memory state, including the live MQTT packet.
	resumed := &publisherTestTaskStore{}
	replay := &recoveryJournal{testJournal: testJournal{done: make(chan struct{})}, pending: j.body}
	p2, err := NewPublisher(PublisherConfig{}, PublisherDeps{Router: &publisherTestRouter{err: errors.New("must not rematch")}, Journal: replay, TaskStore: resumed, Dispatcher: &publisherTestDispatcher{}})
	require.NoError(t, err)
	require.NoError(t, p2.Start(t.Context()))
	defer p2.Stop()
	replay.wait(t)
	require.Len(t, resumed.appended, 1)
	require.Equal(t, raw, resumed.appended[0].plan.InlinePayload)
	require.Equal(t, m.MessageID, resumed.appended[0].messageID)
}

func TestInlineEligibilityAndExpiry(t *testing.T) {
	for _, scenario := range []string{"ordinary", "disabled", "large", "fanout", "shared", "mixed", "qos2", "reused", "no-id", "large-topic"} {
		t.Run(scenario, func(t *testing.T) {
			tasks := &publisherTestTaskStore{}
			p := Publisher{cfg: PublisherConfig{InlineQoS1: true}, taskStore: tasks}
			expiry := uint32(13)
			m := &brokerpublish.Message{MessageID: uuid.New(), FreshQoS1ID: true, Publish: &packets.Publish{Topic: "t", QoS: 1, Properties: &packets.PublishProperties{MessageExpiry: &expiry}}}
			r := RouteResult{Plans: []ClientPlan{{ClientID: "a", StateEpoch: 1, DeliveryQoS: 1}}}
			switch scenario {
			case "disabled":
				p.cfg.InlineQoS1 = false
			case "large":
				m.Publish.Payload = make([]byte, maxInlineBytes+1)
			case "fanout":
				r.Plans = append(r.Plans, ClientPlan{ClientID: "b"})
			case "shared":
				r.Plans[0].ShareGroup = "group"
			case "mixed":
				r.ShareGroupTasks = []ShareGroupTask{{ShareGroup: "group"}}
			case "qos2":
				m.Publish.QoS = 2
			case "reused":
				m.FreshQoS1ID = false
			case "no-id":
				m.MessageID = uuid.Nil
			case "large-topic":
				m.Publish.Topic = strings.Repeat("t", maxInlineBytes)
			}
			now := time.Now()
			_, snapshot, err := p.preparePayload(t.Context(), now, m, r)
			require.NoError(t, err)
			if scenario != "ordinary" {
				require.Len(t, tasks.saved, 1)
				require.Empty(t, snapshot.Plans[0].InlinePayload)
				return
			}
			body, err := serializer.Serializer.Decode(snapshot.Plans[0].InlinePayload)
			require.NoError(t, err)
			require.Equal(t, now.Add(13*time.Second).UnixNano(), body.ExpiredTime)
		})
	}
}

type inlinePeer struct{ receiver *QueueWriter }

func (p inlinePeer) AppendQueue(ctx context.Context, node uint64, r *nodepb.AppendQueueRequest) (*nodepb.AppendQueueResponse, error) {
	raw, err := proto.Marshal(r)
	if err != nil {
		return nil, err
	}
	var req nodepb.AppendQueueRequest
	if err = proto.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if node != p.receiver.local || req.MessageID != "" {
		return nil, errors.New("legacy writer could accept incomplete request")
	}
	return p.receiver.AppendLocal(ctx, &req)
}

func TestInlineRemoteWriter(t *testing.T) {
	tasks := &publisherTestTaskStore{}
	w := &QueueWriter{nodes: []uint64{2}, local: 2, TaskStore: tasks}
	src := &QueueWriter{nodes: w.nodes, local: 1, remote: inlinePeer{w}}
	mid := uuid.New()
	target := ClientPlan{ClientID: "one", DeliveryQoS: 1, StateEpoch: 1, InlinePayload: []byte("bytes")}
	_, status, err := src.AppendClientTask(t.Context(), time.Now(), "one", mid, target)
	require.NoError(t, err)
	require.Equal(t, persistence.DeliveryAppendInserted, status)
	require.Equal(t, target, tasks.appended[0].plan)
	require.Equal(t, mid, tasks.appended[0].messageID)
	_, err = w.AppendLocal(t.Context(), &nodepb.AppendQueueRequest{ClientID: "one", StateEpoch: 1, CreatedNano: 1, MessageID: mid.String(), Inline: &nodepb.InlineQueueMessage{MessageID: mid.String(), Payload: target.InlinePayload}, QoS: 1, SharedTaskID: uuid.Nil.String()})
	require.Error(t, err)
	require.Len(t, tasks.appended, 1)
}

func TestInlineCommitFailureCannotAcknowledge(t *testing.T) {
	tasks := &publisherTestTaskStore{}
	j := &testJournal{err: context.DeadlineExceeded}
	p, err := NewPublisher(PublisherConfig{InlineQoS1: true}, PublisherDeps{Router: &publisherTestRouter{result: &RouteResult{Plans: []ClientPlan{{ClientID: "A", StateEpoch: 1, DeliveryQoS: 1}}}}, Journal: j, TaskStore: tasks, Dispatcher: &publisherTestDispatcher{}})
	require.NoError(t, err)
	require.NoError(t, p.Start(t.Context()))
	defer p.Stop()
	err = p.Publish(t.Context(), &brokerpublish.Message{MessageID: uuid.New(), FreshQoS1ID: true, Publish: &packets.Publish{Topic: "t", QoS: 1}})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Empty(t, tasks.appended)
	require.Empty(t, p.executor.capacity)
}
