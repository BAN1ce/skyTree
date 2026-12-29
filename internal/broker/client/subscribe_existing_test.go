package client

import (
	"context"
	"errors"
	"testing"

	"github.com/BAN1ce/skyTree/internal/broker/plugin"
	"github.com/BAN1ce/skyTree/internal/broker/retain"
	"github.com/BAN1ce/skyTree/internal/broker/sharedsubscription/manager"
	"github.com/BAN1ce/skyTree/internal/broker/staterouter"
	"github.com/BAN1ce/skyTree/logger"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/mqtt5/wire"
	pb "github.com/BAN1ce/skyTree/proto/proto_topic"
	"github.com/stretchr/testify/require"
)

type subscriptionReadCounter struct {
	testStateRouter
	calls string
}

func (r *subscriptionReadCounter) ListClientSubscriptions(context.Context, staterouter.ListClientSubscriptionsRequest) (*staterouter.ListClientSubscriptionsResponse, error) {
	r.calls += "R"
	return &staterouter.ListClientSubscriptionsResponse{Topics: map[string]*pb.SubOption{"old": {Topic: "old"}}}, nil
}
func TestSubscribeExistingReads(t *testing.T) {
	logger.LoadForTest()
	cfg := mustLoadConfigForTest(t).Broker
	cfg.ConnectAckProperty.SharedSubscriptionAvailable = true
	always := packets.SubOptions{Topic: "always"}
	old := packets.SubOptions{Topic: "old", RetainHandling: 1}
	fresh := packets.SubOptions{Topic: "new", RetainHandling: 1}
	never := packets.SubOptions{Topic: "never", RetainHandling: 2}
	shared := packets.SubOptions{Topic: "$share/g/topic", RetainHandling: 1}
	invalid := packets.SubOptions{Topic: "bad#filter", RetainHandling: 1}
	for _, tc := range []struct {
		name    string
		subs    []packets.SubOptions
		calls   string
		reasons []byte
	}{
		{"ordinary", []packets.SubOptions{always, never}, "W", []byte{0, 0}},
		{"shared", []packets.SubOptions{shared}, "W", []byte{128}},
		{"mixed", []packets.SubOptions{always, shared, old, fresh, fresh, never}, "W", []byte{0, 128, 0, 0, 0, 0}},
		{"invalid", []packets.SubOptions{invalid}, "", []byte{packets.SubackTopicFilterinvalid}},
		{"filtered", []packets.SubOptions{invalid, always}, "W", []byte{packets.SubackTopicFilterinvalid, 0}},
		{"disabled", []packets.SubOptions{old}, "W", []byte{0}},
		{"denied", []packets.SubOptions{old}, "", []byte{packets.SubackNotauthorized}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg.ConnectAckProperty.RetainAvailable = 1
			if tc.name == "disabled" {
				cfg.ConnectAckProperty.RetainAvailable = 0
			}
			r := &subscriptionReadCounter{}
			r.subscribe = func(_ context.Context, req staterouter.SubscribeRequest) (*staterouter.SubscribeResponse, error) {
				r.calls += "W"
				grants := make([]int32, len(req.Subscribe.Subscriptions))
				for j, opt := range req.Subscribe.Subscriptions {
					if opt.Topic == shared.Topic {
						grants[j] = -1
					}
				}
				return &staterouter.SubscribeResponse{GrantedQoS: grants}, nil
			}
			conn := &bufferConn{}
			cc := clientConfigForTest(cfg)
			cc.BrokerConfigResolved = true
			c := NewClient(conn, WithConfig(cc), WithStateRouter(r), WithRetain(retain.NewRetainStore(newClientRetainMemHashStore())), WithSharedSubscriptionManager(&manager.SharedSubscriptionManager{}))
			c.ID = "rh-check"
			c.ctx, c.cancel = context.WithCancelCause(t.Context())
			defer c.cancel(nil)
			if tc.name == "denied" {
				c.component.plugin = &plugin.Plugins{PacketPlugin: plugin.PacketPlugin{OnSubscribe: []plugin.OnSubscribe{func(context.Context, string, *packets.Subscribe) error { return errors.New("denied") }}}}
			}
			h := NewClientHandler(c)
			req := &packets.Subscribe{PacketID: 1, Subscriptions: tc.subs}
			require.NoError(t, h.handleSub(c.ctx, req))
			require.Equal(t, tc.calls, r.calls)
			packet, err := wire.Decode(conn, wire.DecodeOptions{})
			require.NoError(t, err)
			require.Equal(t, tc.reasons, packet.Content.(*packets.Suback).Reasons)
		})
	}
}

func TestRetainDecisionsUseSuccessfulOrderedItems(t *testing.T) {
	packet := &packets.Subscribe{Subscriptions: []packets.SubOptions{
		{Topic: "invalid#", RetainHandling: 1}, {Topic: "a", RetainHandling: 1}, {Topic: "a/+", RetainHandling: 1}, {Topic: "a", RetainHandling: 1}, {Topic: "$share/g/a", RetainHandling: 1}, {Topic: "b", RetainHandling: 2}, {Topic: "c"}, {Topic: "d", RetainHandling: 1},
	}}
	ack := &packets.Suback{}
	got := buildSubAckReasons(ack, packet, []byte{packets.SubackTopicFilterinvalid, 0, 0, 0, 0, 0, 0, 0}, &staterouter.SubscribeResponse{GrantedQoS: []int32{1, -1, 1, 1, 1, 1, 1}, Created: []bool{true, true, false, true, true, true}}, nil)
	require.Equal(t, []byte{packets.SubackTopicFilterinvalid, 1, 0x80, 1, 1, 1, 1, 1}, ack.Reasons)
	require.Equal(t, []packets.SubOptions{packet.Subscriptions[1], packet.Subscriptions[6]}, got.retained)
}
