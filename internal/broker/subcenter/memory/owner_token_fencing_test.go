package memory

import (
	"context"
	"io"
	"testing"

	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	proto "github.com/BAN1ce/skyTree/proto/proto_topic"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

func TestMemorySubCenter_OwnerTokenFencing_SubAndDelete(t *testing.T) {
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	center := NewMemorySubCenter()
	ctx := context.TODO()

	// Establish ownership.
	setResp, err := center.ApplyClientStateTransition(ctx, &proto.ApplyClientStateTransitionRequest{
		Transition: transition("activate-1", "c1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 0, 1, "t1"),
	})
	require.NoError(t, err)
	require.Equal(t, proto.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED, setResp.GetStatus())

	// Subscribe with correct token.
	_, err = center.CreateSub(ctx, &proto.SubRequest{
		ClientID:   "c1",
		OwnerToken: "t1", StateEpoch: 1,
		Topics: []*proto.SubOption{
			{Topic: "a/b", QoS: 1},
		},
	})
	require.NoError(t, err)

	// Mismatched token must be rejected.
	rsp, err := center.CreateSub(ctx, &proto.SubRequest{
		ClientID:   "c1",
		OwnerToken: "t2", StateEpoch: 1,
		Topics: []*proto.SubOption{
			{Topic: "a/c", QoS: 1},
		},
	})
	require.NoError(t, err)
	require.False(t, rsp.GetSuccess())
	require.Equal(t, int32(-1), rsp.GetTopics()["a/c"])

	// Delete with mismatched token should be ignored (Success=false).
	delResp, err := center.DeleteClient(ctx, &proto.DeleteClientRequest{
		ClientID:   "c1",
		OwnerToken: "t2", StateEpoch: 1,
	})
	require.NoError(t, err)
	require.False(t, delResp.GetSuccess())

	// Delete with correct token should remove subscriptions.
	delResp, err = center.DeleteClient(ctx, &proto.DeleteClientRequest{
		ClientID:   "c1",
		OwnerToken: "t1", StateEpoch: 1,
	})
	require.NoError(t, err)
	require.True(t, delResp.GetSuccess())

	match, err := center.GetAllMatchClient(ctx, &proto.GetAllSubTopicClientRequest{Topic: "a/b"})
	require.NoError(t, err)
	require.Empty(t, match.GetClient())
}

func TestMemorySubCenter_DeleteClientRejectsEmptyOwnerToken(t *testing.T) {
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	center := NewMemorySubCenter()
	ctx := context.TODO()

	_, err := center.ApplyClientStateTransition(ctx, &proto.ApplyClientStateTransitionRequest{
		Transition: transition("activate-1", "c1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 0, 1, "t1"),
	})
	require.NoError(t, err)
	_, err = center.CreateSub(ctx, &proto.SubRequest{
		ClientID: "c1", OwnerToken: "t1", StateEpoch: 1,
		Topics: []*proto.SubOption{{Topic: "a/b", QoS: 1}},
	})
	require.NoError(t, err)

	delResp, err := center.DeleteClient(ctx, &proto.DeleteClientRequest{ClientID: "c1"})
	require.Error(t, err)
	require.False(t, delResp.GetSuccess())

	match, err := center.GetAllMatchClient(ctx, &proto.GetAllSubTopicClientRequest{Topic: "a/b"})
	require.NoError(t, err)
	require.NotEmpty(t, match.GetClient())
}

func TestMemorySubCenter_RetireClearsSubscriptionsAndFencesOldSession(t *testing.T) {
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	center := NewMemorySubCenter()
	ctx := context.TODO()

	_, err := center.ApplyClientStateTransition(ctx, &proto.ApplyClientStateTransitionRequest{
		Transition: transition("activate-1", "c1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 0, 1, "t1"),
	})
	require.NoError(t, err)
	_, err = center.CreateSub(ctx, &proto.SubRequest{
		ClientID: "c1", OwnerToken: "t1", StateEpoch: 1,
		Topics: []*proto.SubOption{{Topic: "a/b", QoS: 1}},
	})
	require.NoError(t, err)

	_, err = center.ApplyClientStateTransition(ctx, &proto.ApplyClientStateTransitionRequest{
		Transition: transition("retire-1", "c1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE, 1, 0, "t1"),
	})
	require.NoError(t, err)

	match, err := center.GetAllMatchClient(ctx, &proto.GetAllSubTopicClientRequest{Topic: "a/b"})
	require.NoError(t, err)
	require.Empty(t, match.GetClient())

	rsp, err := center.CreateSub(ctx, &proto.SubRequest{
		ClientID: "c1", OwnerToken: "t2", StateEpoch: 1,
		Topics: []*proto.SubOption{{Topic: "a/c", QoS: 1}},
	})
	require.NoError(t, err)
	require.Equal(t, int32(-1), rsp.GetTopics()["a/c"])
}
