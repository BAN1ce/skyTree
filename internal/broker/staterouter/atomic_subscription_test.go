package staterouter

import (
	"context"
	"testing"

	subraft "github.com/BAN1ce/skyTree/internal/broker/subcenter/raft"
	sm "github.com/BAN1ce/skyTree/internal/broker/subcenter/statemachine"
	subwal "github.com/BAN1ce/skyTree/internal/broker/subcenter/wal"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/subscription"
	"github.com/BAN1ce/skyTree/pkg/cluster"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	ps "github.com/BAN1ce/skyTree/proto/proto_session"
	pb "github.com/BAN1ce/skyTree/proto/proto_topic"
	dbsm "github.com/lni/dragonboat/v3/statemachine"
	"github.com/stretchr/testify/require"
)

// 只替换网络传输，保留真实 Raft 代理、命令编解码和状态机。
type subApplyLoop struct {
	cluster.Client
	machine *sm.StateMachine
	writes  int
}

func (l *subApplyLoop) Write(_ context.Context, data []byte) (dbsm.Result, error) {
	l.writes++
	return l.machine.Update(data)
}

func TestAtomicSubscribeRoundTrip(t *testing.T) {
	req := SubscribeRequest{ClientID: "id", OwnerToken: "first", BrokerNodeID: 1, StateEpoch: 7, MaxQoS: 1, Subscribe: &packets.Subscribe{Subscriptions: []packets.SubOptions{
		{Topic: "a", QoS: 0}, {Topic: "a", QoS: 2, RetainHandling: 1}, {Topic: "a/+", QoS: 1, RetainHandling: 1}, {Topic: "bad#x"},
	}}}
	for _, mode := range []string{"raft-codec", "wal"} {
		t.Run(mode, func(t *testing.T) {
			var center subscription.Center
			loop := &subApplyLoop{machine: sm.NewStateMachine()}
			dir := t.TempDir()
			open := func() *subwal.LocalWALCenter {
				w, err := subwal.NewLocalWALCenter(dir, 0, 0)
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, w.Close()) })
				return w
			}
			if mode == "wal" {
				center = open()
			} else {
				center = subraft.NewCluster(loop)
			}
			_, err := center.ApplyClientStateTransition(t.Context(), &pb.ApplyClientStateTransitionRequest{Transition: &ps.ClientStateTransition{ClientID: "id", OwnerToken: "first", TransitionID: "activate", Kind: ps.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, ToEpoch: 7, CreatedAtUnixNano: 1}})
			require.NoError(t, err)
			submit := func(want []bool) {
				r := &InProcessClient{subscriptionCenter: center}
				got, err := r.Subscribe(t.Context(), req)
				require.NoError(t, err)
				require.Equal(t, []int32{0, 1, 1, -1}, got.GrantedQoS)
				require.Equal(t, want, got.Created)
			}
			submit([]bool{true, false, true, false})
			if mode == "wal" {
				require.NoError(t, center.(*subwal.LocalWALCenter).Close())
				center = open()
			} else {
				require.Equal(t, 2, loop.writes)
			}
			submit([]bool{false, false, false, false})
		})
	}
	legacy := &fakeSubscriptionCenter{createResp: &pb.SubResponse{Topics: map[string]int32{"a": 1}}}
	r := &InProcessClient{subscriptionCenter: legacy}
	got, err := r.Subscribe(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, []bool{false, false, false, false}, got.Created)
	require.Len(t, legacy.createReqs, 1)
}
