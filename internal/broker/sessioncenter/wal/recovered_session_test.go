package wal

import (
	"context"
	"fmt"
	"sync"
	"testing"

	pb "github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/stretchr/testify/require"
)

func connectRequest(id, owner string, expiry uint32, now int64) *pb.AcquireSessionStateForConnectRequest {
	return &pb.AcquireSessionStateForConnectRequest{ClientID: id, NowUnixNano: now, SessionExpiryInterval: expiry,
		Owner: &pb.SessionOwner{ClientID: id, NodeID: 1, Online: true, OwnerToken: owner}}
}

func TestLocalWALRecoveredTemporarySession(t *testing.T) {
	for _, threshold := range []uint64{0, 1} {
		t.Run(fmt.Sprint(threshold), func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			open := func() *LocalWALCenter {
				c, err := NewLocalWALCenter(dir, 0, threshold)
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, c.Close()) })
				return c
			}
			c := open()
			connect := func(id, owner string, expiry uint32, now int64) *pb.AcquireSessionStateForConnectResponse {
				req := connectRequest(id, owner, expiry, now)
				got, err := c.AcquireSessionStateForConnect(ctx, req)
				require.NoError(t, err)
				require.False(t, req.CleanStart)
				return got
			}
			first := connect("temporary", "a", 0, 1)
			live := connect("temporary", "b", 0, 2)
			require.True(t, live.OldSessionExists)
			require.Equal(t, first.Session.StateEpoch, live.Session.StateEpoch)
			durable := connect("persistent", "p1", 60, 3)
			// 模拟进程未执行 SaveOfflineState，直接从已落盘数据重新启动。
			require.NoError(t, c.Close())
			c = open()
			// 重启没有临时 owner，首次同名 CONNECT 必须是新的逻辑会话。
			next := connect("temporary", "c", 60, 4)
			require.False(t, next.OldSessionExists, "CONNACK must not advertise a session whose subscriptions vanished")
			require.Nil(t, next.OldSession)
			require.Greater(t, next.Session.StateEpoch, live.Session.StateEpoch)
			require.Equal(t, pb.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, next.Transition.Kind)
			require.Zero(t, next.Transition.FromEpoch)
			persisted := connect("persistent", "p2", 60, 5)
			require.True(t, persisted.OldSessionExists)
			require.Equal(t, durable.Session.StateEpoch, persisted.Session.StateEpoch)
			require.NoError(t, c.Close())
			c = open()
			again := connect("temporary", "d", 60, 6)
			require.True(t, again.OldSessionExists)
			require.Equal(t, next.Session.StateEpoch, again.Session.StateEpoch)
		})
	}
}

func TestLocalWALRecoveredTemporaryConcurrentOwners(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	c, err := NewLocalWALCenter(dir, 0, 0)
	require.NoError(t, err)
	old, err := c.AcquireSessionStateForConnect(ctx, connectRequest("device", "old", 0, 1))
	require.NoError(t, err)
	require.NoError(t, c.Close())
	c, err = NewLocalWALCenter(dir, 0, 0)
	require.NoError(t, err)
	defer c.Close()
	const n = 12
	results := make([]*pb.AcquireSessionStateForConnectResponse, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := c.AcquireSessionStateForConnect(ctx, connectRequest("device", fmt.Sprint(i), 0, int64(i+2)))
			if err != nil {
				t.Error(err)
				return
			}
			results[i] = got
		}()
	}
	wg.Wait()
	fresh := 0
	for _, got := range results {
		require.Greater(t, got.GetSession().GetStateEpoch(), old.Session.StateEpoch)
		require.Equal(t, results[0].GetSession().GetStateEpoch(), got.GetSession().GetStateEpoch())
		if !got.OldSessionExists {
			fresh++
		}
	}
	require.Equal(t, 1, fresh)
}
