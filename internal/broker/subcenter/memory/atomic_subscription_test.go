package memory

import (
	"github.com/BAN1ce/skyTree/proto/proto_session"
	pb "github.com/BAN1ce/skyTree/proto/proto_topic"
	"github.com/stretchr/testify/require"
	"sync"
	"testing"
)

func TestSubscribeAtomicResults(t *testing.T) {
	c := NewMemorySubCenter()
	activate := func(owner string) {
		tr := transition(owner, "id", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 0, 1, owner)
		if owner == "second" {
			tr.FromEpoch = 1
			tr.CreatedAtUnixNano += 10
		}
		r, e := c.ApplyClientStateTransition(t.Context(), &pb.ApplyClientStateTransitionRequest{Transition: tr})
		require.NoError(t, e)
		require.Equal(t, pb.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED, r.Status)
	}
	activate("first")
	req := subRequest("id", "first", 1, "a")
	req.Topics = []*pb.SubOption{{Topic: "a", QoS: 1}, {Topic: "invalid#x"}, {Topic: "a", QoS: 2}, {Topic: "a/+", QoS: 1}}
	got, e := c.CreateSub(t.Context(), req)
	require.NoError(t, e)
	require.Len(t, got.Results, 4)
	for j, want := range []int32{1, -1, 2, 1} {
		require.Equal(t, want, got.Results[j].GrantedQoS)
		require.Equal(t, j == 0 || j == 3, got.Results[j].Created)
	}
	activate("second")
	rejected, e := c.CreateSub(t.Context(), req)
	require.NoError(t, e)
	require.Len(t, rejected.Results, 4)
	for _, x := range rejected.Results {
		require.EqualValues(t, -1, x.GrantedQoS)
		require.False(t, x.Created)
	}
	var wg sync.WaitGroup
	out := make(chan *pb.SubResponse, 32)
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, _ := c.CreateSub(t.Context(), subRequest("id", "second", 1, "fresh"))
			out <- r
		}()
	}
	wg.Wait()
	close(out)
	created := 0
	for r := range out {
		require.Len(t, r.Results, 1)
		require.GreaterOrEqual(t, r.Results[0].GrantedQoS, int32(0))
		if r.Results[0].Created {
			created++
		}
	}
	require.Equal(t, 1, created)
}
