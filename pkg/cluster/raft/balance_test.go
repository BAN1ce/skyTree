package raft

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/lni/dragonboat/v3"
	"github.com/lni/dragonboat/v3/config"
	sm "github.com/lni/dragonboat/v3/statemachine"
	"github.com/stretchr/testify/require"
)

type testLeaderHost struct {
	leaders        map[uint64]uint64
	voters         map[uint64]string
	requests       int
	notReady       int
	reject, ignore bool
}

func (h *testLeaderHost) GetLeaderID(group uint64) (uint64, bool, error) {
	id, ok := h.leaders[group]
	return id, ok, nil
}

func (h *testLeaderHost) SyncGetClusterMembership(context.Context, uint64) (*dragonboat.Membership, error) {
	if h.notReady > 0 {
		h.notReady--
		return nil, dragonboat.ErrClusterNotReady
	}
	return &dragonboat.Membership{Nodes: h.voters}, nil
}

func (h *testLeaderHost) RequestLeaderTransfer(group, to uint64) error {
	h.requests++
	if h.reject {
		return errors.New("rejected")
	}
	if !h.ignore {
		h.leaders[group] = to
	}
	return nil
}

func TestLeaderReadiness(t *testing.T) {
	h := &testLeaderHost{leaders: map[uint64]uint64{0: 1}, notReady: 2}
	require.True(t, waitForLeader(t.Context(), h, 0, 1, 10*time.Millisecond))
	require.Zero(t, h.notReady)
	require.Zero(t, h.requests)
}

func TestStartupBalance(t *testing.T) {
	ensureTestLogger(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	addr := l.Addr().String()
	members := map[uint64]string{9: addr, 3: addr, 14: addr}
	for _, name := range []string{"spread", "balanced", "single", "unavailable", "nonmember", "reject", "unconfirmed", "canceled", "follower"} {
		t.Run(name, func(t *testing.T) {
			h := &testLeaderHost{leaders: map[uint64]uint64{0: 3, 2: 3, 3: 3, 4: 3}, voters: members}
			local := uint64(3)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			want := 0
			switch name {
			case "spread":
				want = 3
			case "balanced":
				h.leaders = map[uint64]uint64{0: 9, 3: 3, 4: 14, 2: 14}
			case "single":
				h.voters = map[uint64]string{3: addr}
			case "unavailable":
				h.voters = map[uint64]string{3: addr, 9: testTCPAddress(t), 14: testTCPAddress(t)}
			case "nonmember":
				h.voters = map[uint64]string{3: addr, 11: addr, 14: addr}
			case "reject":
				h.reject = true
				want = 6
			case "unconfirmed":
				h.ignore = true
				want = 3
			case "canceled":
				cancel()
			case "follower":
				local = 9
			}
			balanceLeaders(ctx, h, local, members, time.Millisecond)
			require.Equal(t, want, h.requests)
			if name == "spread" {
				require.Equal(t, map[uint64]uint64{0: 3, 3: 9, 4: 14, 2: 14}, h.leaders)
			}
		})
	}
}

type balanceMachine struct {
	sm.IStateMachine
	value string
}

func (m *balanceMachine) Update(data []byte) (sm.Result, error) {
	m.value = string(data)
	return sm.Result{Value: 1}, nil
}

func (m *balanceMachine) Lookup(any) (any, error) { return m.value, nil }

func (m *balanceMachine) Close() error { return nil }

func TestBalanceRealRaft(t *testing.T) {
	ensureTestLogger(t)
	members := map[uint64]string{}
	hosts := map[uint64]*dragonboat.NodeHost{}
	for id := uint64(1); id <= 3; id++ {
		h := newTestNodeHost(t)
		t.Cleanup(h.Stop)
		hosts[id] = h
		members[id] = h.RaftAddress()
	}
	groups := append(SystemClusterDescriptors(), DeliveryDescriptors()...)
	for id, h := range hosts {
		for _, d := range groups {
			err := h.StartCluster(members, false, func(uint64, uint64) sm.IStateMachine { return &balanceMachine{} }, config.Config{NodeID: id, ClusterID: d.ClusterID, ElectionRTT: 20, HeartbeatRTT: 2, CheckQuorum: true})
			require.NoError(t, err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	check := func(group, id uint64) bool {
		for _, h := range hosts {
			leader, ok, e := h.GetLeaderID(group)
			if e != nil || !ok || leader != id {
				return false
			}
		}
		return true
	}
	for _, d := range groups {
		group := d.ClusterID
		require.Eventually(t, func() bool {
			id, ok, _ := hosts[1].GetLeaderID(group)
			if ok && id != 1 {
				_ = hosts[id].RequestLeaderTransfer(group, 1)
			}
			return check(group, 1)
		}, 3*time.Second, 50*time.Millisecond)
		_, err := hosts[1].SyncPropose(ctx, hosts[1].GetNoOPSession(group), []byte("before"))
		require.NoError(t, err)
	}
	var wg sync.WaitGroup
	for id, h := range hosts {
		wg.Add(1)
		c := &Cluster{node: h, initialMembers: members}
		for _, d := range groups {
			c.state.Store(config.Config{ClusterID: d.ClusterID}, &balanceMachine{})
		}
		go func() { defer wg.Done(); c.BalanceStartupLeaders(ctx, id) }()
	}
	wg.Wait()
	for group, target := range map[uint64]uint64{0: 1, 3: 2, 4: 3, 2: 3, 10: 1, 11: 2, 12: 3} {
		require.Eventually(t, func() bool { return check(group, target) }, time.Second, 20*time.Millisecond)
		v, e := hosts[3].SyncRead(ctx, group, nil)
		require.NoError(t, e)
		require.Equal(t, "before", v)
		_, e = hosts[1].SyncPropose(ctx, hosts[1].GetNoOPSession(group), []byte("after"))
		require.NoError(t, e)
		v, e = hosts[2].SyncRead(ctx, group, nil)
		require.NoError(t, e)
		require.Equal(t, "after", v)
	}
}

func TestDeliveryBalancePreservesSpread(t *testing.T) {
	members := map[uint64]string{3: "a", 9: "b", 14: "c"}
	leaders := map[uint64]uint64{10: 14, 11: 3, 12: 9}
	require.True(t, deliverySpread(leaders, 3))
	h := &testLeaderHost{leaders: leaders, voters: members}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	balanceGroupSet(ctx, h, 14, members, time.Millisecond, []uint64{10, 11, 12}, deliverySpread)
	require.Zero(t, h.requests)
	require.NoError(t, ctx.Err())
	leaders[11] = 14
	require.False(t, deliverySpread(leaders, 3))
}
