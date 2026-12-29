package memory

import (
	"bytes"
	"context"
	"strconv"
	"testing"

	pb "github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestEpochHighWaterAfterRecoveryAndRemoval(t *testing.T) {
	ctx := context.Background()
	data, err := proto.Marshal(&pb.ClusterSessions{StateSequence: 2, Sessions: map[string]*pb.Session{"old": {ClientID: "old", StateEpoch: 99, ExpireAtUnixNano: 10}}})
	require.NoError(t, err)
	c := NewCore()
	require.NoError(t, c.RecoverSnapshot(bytes.NewReader(data)))
	deleted, err := c.DeleteExpiredSessions(ctx, 11)
	require.NoError(t, err)
	require.Equal(t, []string{"old"}, deleted)
	req := acquireRequest("new", "token", true, 100)
	for range 2 {
		result, err := c.AcquireSessionStateForConnect(ctx, req)
		require.NoError(t, err)
		require.Equal(t, uint64(100), result.Session.StateEpoch)
	}
	result, err := c.AcquireSessionStateForConnect(ctx, acquireRequest("other", "next", true, 101))
	require.NoError(t, err)
	require.Equal(t, uint64(101), result.Session.StateEpoch)
}

// Hold the resident population fixed so the cost of one new epoch is comparable.
func BenchmarkAcquireEpoch(b *testing.B) {
	for _, n := range []int{100, 10000} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			c := NewCore()
			for j := 1; j <= n; j++ {
				id := strconv.Itoa(j)
				c.sessions.Sessions[id] = &pb.Session{ClientID: id, StateEpoch: uint64(j)}
			}
			c.sessions.StateSequence = uint64(n)
			req := acquireRequest("replace", "a", true, 100)
			b.ResetTimer()
			for j := 0; j < b.N; j++ {
				req.Owner.OwnerToken = []string{"a", "b"}[j%2]
				if _, err := c.AcquireSessionStateForConnect(context.Background(), req); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
