package memory

import (
	"context"
	"testing"

	"github.com/BAN1ce/skyTree/logger"
	pb "github.com/BAN1ce/skyTree/proto/proto_session"
	topic "github.com/BAN1ce/skyTree/proto/proto_topic"
	"github.com/stretchr/testify/require"
)

func TestFreshActivationClearsOrphanSubscriptions(t *testing.T) {
	logger.LoadForTest()
	center := NewMemorySubCenter()
	ctx := context.Background()
	activate := func(id, token string, epoch uint64) {
		_, err := center.ApplyClientStateTransition(ctx, &topic.ApplyClientStateTransitionRequest{ExpireOnDisconnect: true, Transition: transition(id, "client", pb.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 0, epoch, token)})
		require.NoError(t, err)
	}
	activate("old", "old", 1)
	add := func(token string, epoch uint64) {
		r, e := center.CreateSub(ctx, &topic.SubRequest{ClientID: "client", OwnerToken: token, StateEpoch: epoch, Topics: []*topic.SubOption{{Topic: "a/b", QoS: 1}}})
		require.NoError(t, e)
		require.True(t, r.GetSuccess())
	}
	add("old", 1)
	// 模拟旧快照中仍有订阅索引，但已缺少会话投影。
	delete(center.clientStates, "client")
	activate("new", "new", 2)
	match, e := center.GetAllMatchClient(ctx, &topic.GetAllSubTopicClientRequest{Topic: "a/b"})
	require.NoError(t, e)
	require.Empty(t, match.GetClient())
	add("new", 2)
	activate("new", "new", 2)
	match, e = center.GetAllMatchClient(ctx, &topic.GetAllSubTopicClientRequest{Topic: "a/b"})
	require.NoError(t, e)
	require.Len(t, match.GetClient(), 1)
}
