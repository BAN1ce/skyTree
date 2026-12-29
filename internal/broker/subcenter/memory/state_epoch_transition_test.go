package memory

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/BAN1ce/skyTree/proto/proto_topic"
	"github.com/stretchr/testify/require"
)

func TestMemorySubCenterClientStateTransitionAndDoubleFence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	center := NewMemorySubCenter()

	activate := transition("activate-1", "client-1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 0, 1, "owner-1")
	resp, err := center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: activate})
	require.NoError(t, err)
	require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED, resp.GetStatus())

	resp, err = center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: activate})
	require.NoError(t, err)
	require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_ALREADY_APPLIED, resp.GetStatus())

	created, err := center.CreateSub(ctx, subRequest("client-1", "owner-1", 1, "devices/+/status"))
	require.NoError(t, err)
	require.True(t, created.GetSuccess())

	staleOwner, err := center.CreateSub(ctx, subRequest("client-1", "owner-old", 1, "stale/owner"))
	require.NoError(t, err)
	require.False(t, staleOwner.GetSuccess())
	staleEpoch, err := center.CreateSub(ctx, subRequest("client-1", "owner-1", 2, "stale/epoch"))
	require.NoError(t, err)
	require.False(t, staleEpoch.GetSuccess())

	reconnect := transition("reconnect-1", "client-1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 1, 1, "owner-1b")
	resp, err = center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: reconnect})
	require.NoError(t, err)
	require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED, resp.GetStatus())
	oldOwner, err := center.CreateSub(ctx, subRequest("client-1", "owner-1", 1, "stale/reconnect"))
	require.NoError(t, err)
	require.False(t, oldOwner.GetSuccess())
	newOwner, err := center.CreateSub(ctx, subRequest("client-1", "owner-1b", 1, "devices/online"))
	require.NoError(t, err)
	require.True(t, newOwner.GetSuccess())
	oldReplay, err := center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: activate})
	require.NoError(t, err)
	require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE, oldReplay.GetStatus())
	stillNewOwner, err := center.CreateSub(ctx, subRequest("client-1", "owner-1b", 1, "devices/replay-safe"))
	require.NoError(t, err)
	require.True(t, stillNewOwner.GetSuccess(), "旧 ACTIVATE 重放不能回滚当前 OwnerToken")

	matchesAfterReconnect, err := center.GetAllMatchClientV2(ctx, &proto_topic.GetAllMatchClientV2Request{Topic: "devices/a/status"})
	require.NoError(t, err)
	require.Len(t, matchesAfterReconnect.GetMatches(), 1, "同 epoch ACTIVATE 只能轮换 owner，不能删除订阅")

	replace := transition("replace-2", "client-1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE, 1, 2, "owner-2")
	resp, err = center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: replace})
	require.NoError(t, err)
	require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED, resp.GetStatus())

	matches, err := center.GetAllMatchClientV2(ctx, &proto_topic.GetAllMatchClientV2Request{Topic: "devices/a/status"})
	require.NoError(t, err)
	require.Empty(t, matches.GetMatches(), "replace 必须在切换 epoch 的同一原子边界删除旧订阅")

	created, err = center.CreateSub(ctx, subRequest("client-1", "owner-2", 2, "devices/#"))
	require.NoError(t, err)
	require.True(t, created.GetSuccess())
	matches, err = center.GetAllMatchClientV2(ctx, &proto_topic.GetAllMatchClientV2Request{Topic: "devices/a/status"})
	require.NoError(t, err)
	require.Len(t, matches.GetMatches(), 1)
	require.Equal(t, uint64(2), matches.GetMatches()[0].GetStateEpoch())

	staleRetire := transition("retire-old", "client-1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE, 1, 1, "owner-1")
	resp, err = center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: staleRetire})
	require.NoError(t, err)
	require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE, resp.GetStatus())
	matches, err = center.GetAllMatchClientV2(ctx, &proto_topic.GetAllMatchClientV2Request{Topic: "devices/a/status"})
	require.NoError(t, err)
	require.Len(t, matches.GetMatches(), 1, "stale retire 绝不能删除新 session 的订阅")

	newOwnerRetire := transition("retire-new", "client-1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE, 2, 0, "owner-2")
	resp, err = center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: newOwnerRetire})
	require.NoError(t, err)
	require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED, resp.GetStatus())
}

func TestMemorySubCenterSameTimestampDifferentTransitionAlwaysStale(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, reconnectID := range []string{"000-before", "zzz-after"} {
		center := NewMemorySubCenter()
		activate := transition("middle", "client-1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 0, 1, "owner-1")
		activate.CreatedAtUnixNano = 10
		_, err := center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: activate})
		require.NoError(t, err)
		_, err = center.CreateSub(ctx, subRequest("client-1", "owner-1", 1, "kept/#"))
		require.NoError(t, err)

		sameTime := transition(reconnectID, "client-1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 1, 1, "owner-2")
		sameTime.CreatedAtUnixNano = 10
		resp, err := center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: sameTime})
		require.NoError(t, err)
		require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE, resp.GetStatus())

		staleReplace := transition(reconnectID+"-replace", "client-1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE, 1, 2, "owner-2")
		staleReplace.CreatedAtUnixNano = 10
		resp, err = center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: staleReplace})
		require.NoError(t, err)
		require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE, resp.GetStatus())
		match, err := center.GetAllMatchClientV2(ctx, &proto_topic.GetAllMatchClientV2Request{Topic: "kept/value"})
		require.NoError(t, err)
		require.Len(t, match.GetMatches(), 1)
	}
}

func TestMemorySubCenterProjectionRepairReplaceRebuildsMissingOrLaggingFence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tests := []struct {
		name  string
		setup func(*MemorySubCenter)
	}{
		{
			name: "missing current projection",
		},
		{
			name: "inactive lagging projection",
			setup: func(center *MemorySubCenter) {
				activate := transition("activate-lagging", "client-repair", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 0, 4, "owner-old")
				activate.CreatedAtUnixNano = 10
				resp, err := center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: activate})
				require.NoError(t, err)
				require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED, resp.GetStatus())

				retire := transition("retire-lagging", "client-repair", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE, 4, 0, "owner-old")
				retire.CreatedAtUnixNano = 11
				resp, err = center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: retire})
				require.NoError(t, err)
				require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED, resp.GetStatus())
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			center := NewMemorySubCenter()
			if tt.setup != nil {
				tt.setup(center)
			}

			replace := transition("replace-repair-"+tt.name, "client-repair", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE, 10, 11, "owner-new")
			replace.CreatedAtUnixNano = 20
			resp, err := center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: replace})
			require.NoError(t, err)
			require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED, resp.GetStatus())

			created, err := center.CreateSub(ctx, subRequest("client-repair", "owner-new", 11, "projection/repaired"))
			require.NoError(t, err)
			require.True(t, created.GetSuccess(), "REPLACE 应能在 projection 缺失或落后时重建当前 epoch fence")
		})
	}
}

func TestMemorySubCenterProjectionRejectsReplaceBehindCurrentEpoch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	center := NewMemorySubCenter()

	activate := transition("activate-current", "client-current", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 0, 12, "owner-current")
	activate.CreatedAtUnixNano = 10
	resp, err := center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: activate})
	require.NoError(t, err)
	require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED, resp.GetStatus())
	created, err := center.CreateSub(ctx, subRequest("client-current", "owner-current", 12, "kept/#"))
	require.NoError(t, err)
	require.True(t, created.GetSuccess())

	staleReplace := transition("replace-behind-current", "client-current", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE, 10, 11, "owner-old")
	staleReplace.CreatedAtUnixNano = 20
	resp, err = center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: staleReplace})
	require.NoError(t, err)
	require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE, resp.GetStatus())

	matches, err := center.GetAllMatchClientV2(ctx, &proto_topic.GetAllMatchClientV2Request{Topic: "kept/value"})
	require.NoError(t, err)
	require.Len(t, matches.GetMatches(), 1, "旧 REPLACE 不能回滚或清理更新的 session")
	require.Equal(t, uint64(12), matches.GetMatches()[0].GetStateEpoch())
}

func TestMemorySubCenterProjectionRejectsStaleRetireWithoutDeletingNewSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	center := NewMemorySubCenter()

	activate := transition("activate-new", "client-retire", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 0, 12, "owner-new")
	activate.CreatedAtUnixNano = 10
	resp, err := center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: activate})
	require.NoError(t, err)
	require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED, resp.GetStatus())
	created, err := center.CreateSub(ctx, subRequest("client-retire", "owner-new", 12, "retire-safe/#"))
	require.NoError(t, err)
	require.True(t, created.GetSuccess())

	staleRetire := transition("retire-old-newer-clock", "client-retire", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE, 10, 0, "owner-old")
	staleRetire.CreatedAtUnixNano = 20
	resp, err = center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: staleRetire})
	require.NoError(t, err)
	require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE, resp.GetStatus())

	matches, err := center.GetAllMatchClientV2(ctx, &proto_topic.GetAllMatchClientV2Request{Topic: "retire-safe/value"})
	require.NoError(t, err)
	require.Len(t, matches.GetMatches(), 1, "stale RETIRE 不能删除新 session 的订阅")
	require.Equal(t, uint64(12), matches.GetMatches()[0].GetStateEpoch())
}

func TestMemorySubCenterConcurrentReplaceNeverReturnsOldSubscriptionWithNewEpoch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	center := NewMemorySubCenter()
	_, err := center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{
		Transition: transition("activate", "client-1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 0, 1, "owner-1"),
	})
	require.NoError(t, err)
	_, err = center.CreateSub(ctx, subRequest("client-1", "owner-1", 1, "old/#"))
	require.NoError(t, err)

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for range 100 {
			response, matchErr := center.GetAllMatchClientV2(ctx, &proto_topic.GetAllMatchClientV2Request{Topic: "old/value"})
			require.NoError(t, matchErr)
			for _, match := range response.GetMatches() {
				require.Equal(t, uint64(1), match.GetStateEpoch(), "旧订阅绝不能与新 epoch 同时可见")
			}
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for range 100 {
			_, subErr := center.CreateSub(ctx, subRequest("client-1", "owner-1", 1, "old/racing"))
			require.NoError(t, subErr)
		}
	}()
	close(start)

	_, err = center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{
		Transition: transition("replace", "client-1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE, 1, 2, "owner-2"),
	})
	require.NoError(t, err)
	wg.Wait()

	response, err := center.GetAllMatchClientV2(ctx, &proto_topic.GetAllMatchClientV2Request{Topic: "old/value"})
	require.NoError(t, err)
	require.Empty(t, response.GetMatches())
}

func TestMemorySubCenterSnapshotKeepsClientTransitionFence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	center := NewMemorySubCenter()
	activate := transition("activate-1", "client-1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 0, 7, "owner-7")
	_, err := center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: activate})
	require.NoError(t, err)
	_, err = center.CreateSub(ctx, subRequest("client-1", "owner-7", 7, "sensors/#"))
	require.NoError(t, err)
	reconnect := transition("reconnect-7", "client-1", proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 7, 7, "owner-7b")
	_, err = center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: reconnect})
	require.NoError(t, err)

	var snapshot bytes.Buffer
	require.NoError(t, center.WriteSnapshot(&snapshot))
	recovered := NewMemorySubCenter()
	require.NoError(t, recovered.RecoverSnapshot(&snapshot))

	duplicate, err := recovered.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: reconnect})
	require.NoError(t, err)
	require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_ALREADY_APPLIED, duplicate.GetStatus())
	stale, err := recovered.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: activate})
	require.NoError(t, err)
	require.Equal(t, proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE, stale.GetStatus())
	matches, err := recovered.GetAllMatchClientV2(ctx, &proto_topic.GetAllMatchClientV2Request{Topic: "sensors/a"})
	require.NoError(t, err)
	require.Len(t, matches.GetMatches(), 1)
	require.Equal(t, uint64(7), matches.GetMatches()[0].GetStateEpoch())
}

func transition(id, clientID string, kind proto_session.ClientStateTransitionKind, from, to uint64, owner string) *proto_session.ClientStateTransition {
	createdAt := int64(1)
	switch {
	case strings.Contains(id, "reconnect"):
		createdAt = 2
	case strings.Contains(id, "replace"):
		createdAt = 3
	case strings.Contains(id, "retire"):
		createdAt = 4
	}
	return &proto_session.ClientStateTransition{
		TransitionID:      id,
		ClientID:          clientID,
		Kind:              kind,
		FromEpoch:         from,
		ToEpoch:           to,
		OwnerToken:        owner,
		CreatedAtUnixNano: createdAt,
	}
}

func subRequest(clientID, owner string, epoch uint64, topic string) *proto_topic.SubRequest {
	return &proto_topic.SubRequest{
		ClientID:   clientID,
		OwnerToken: owner,
		StateEpoch: epoch,
		Topics: []*proto_topic.SubOption{{
			Topic: topic,
			QoS:   1,
		}},
	}
}
