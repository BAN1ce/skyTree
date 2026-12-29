package memory

import (
	"bytes"
	"context"
	"math"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestAcquireSessionStateForConnectUsesSessionCenterAsConnectAuthority(t *testing.T) {
	core := NewCore()
	ctx := context.Background()
	now := time.Unix(100, 0).UnixNano()

	first, err := core.AcquireSessionStateForConnect(ctx, acquireRequest("client-a", "owner-1", false, now))
	require.NoError(t, err)
	require.Equal(t, uint64(1), first.GetSession().GetStateEpoch())
	require.Equal(t, proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, first.GetTransition().GetKind())
	require.Equal(t, uint64(0), first.GetTransition().GetFromEpoch())
	require.Equal(t, uint64(1), first.GetTransition().GetToEpoch())

	reconnect, err := core.AcquireSessionStateForConnect(ctx, acquireRequest("client-a", "owner-2", false, now+1))
	require.NoError(t, err)
	require.Equal(t, uint64(1), reconnect.GetSession().GetStateEpoch())
	require.Equal(t, "owner-1", reconnect.GetPreviousOwner().GetOwnerToken())
	require.Equal(t, "owner-2", reconnect.GetOwner().GetOwnerToken())
	require.NotEqual(t, first.GetTransition().GetTransitionID(), reconnect.GetTransition().GetTransitionID())
	retry, err := core.AcquireSessionStateForConnect(ctx, acquireRequest("client-a", "owner-2", false, now+1))
	require.NoError(t, err)
	require.Equal(t, reconnect.GetTransition().GetTransitionID(), retry.GetTransition().GetTransitionID())
	require.Equal(t, uint64(1), reconnect.GetTransition().GetFromEpoch())
	require.Equal(t, uint64(1), reconnect.GetTransition().GetToEpoch())

	replace, err := core.AcquireSessionStateForConnect(ctx, acquireRequest("client-a", "owner-3", true, now+2))
	require.NoError(t, err)
	require.Equal(t, uint64(2), replace.GetSession().GetStateEpoch())
	require.Equal(t, proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE, replace.GetTransition().GetKind())
	require.Equal(t, uint64(1), replace.GetTransition().GetFromEpoch())
	require.Equal(t, uint64(2), replace.GetTransition().GetToEpoch())
}

func TestAcquireSessionStateForConnectSameOwnerTokenIsIdempotentIncludingCleanStart(t *testing.T) {
	core := NewCore()
	ctx := context.Background()
	now := time.Unix(100, 0).UnixNano()

	first, err := core.AcquireSessionStateForConnect(ctx, acquireRequest("client-a", "owner-1", true, now))
	require.NoError(t, err)
	require.Equal(t, uint64(1), first.GetSession().GetStateEpoch())
	require.Equal(t, proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, first.GetTransition().GetKind())
	require.Equal(t, uint64(0), first.GetTransition().GetFromEpoch())
	require.Equal(t, uint64(1), first.GetTransition().GetToEpoch())
	firstTransitionID := first.GetTransition().GetTransitionID()
	require.NotEmpty(t, firstTransitionID)

	// Simulate a Dragonboat NoOP-session timeout retry: identical command bytes,
	// including CleanStart=true and the same OwnerToken, are applied again.
	retry, err := core.AcquireSessionStateForConnect(ctx, acquireRequest("client-a", "owner-1", true, now))
	require.NoError(t, err)
	require.Equal(t, uint64(1), retry.GetSession().GetStateEpoch())
	require.Equal(t, "owner-1", retry.GetOwner().GetOwnerToken())
	require.Equal(t, firstTransitionID, retry.GetTransition().GetTransitionID())
	require.Equal(t, first.GetTransition().GetFromEpoch(), retry.GetTransition().GetFromEpoch())
	require.Equal(t, first.GetTransition().GetToEpoch(), retry.GetTransition().GetToEpoch())
	require.Equal(t, first.GetTransition().GetKind(), retry.GetTransition().GetKind())

	// A new OwnerToken is a real MQTT takeover / Clean Start, not a retried propose.
	takeover, err := core.AcquireSessionStateForConnect(ctx, acquireRequest("client-a", "owner-2", true, now+1))
	require.NoError(t, err)
	require.Equal(t, uint64(2), takeover.GetSession().GetStateEpoch())
	require.Equal(t, proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE, takeover.GetTransition().GetKind())
	require.Equal(t, uint64(1), takeover.GetTransition().GetFromEpoch())
	require.Equal(t, uint64(2), takeover.GetTransition().GetToEpoch())
	require.NotEqual(t, firstTransitionID, takeover.GetTransition().GetTransitionID())
}

func TestAcquireSessionStateForConnectRetrySurvivesSnapshotRestore(t *testing.T) {
	core := NewCore()
	ctx := context.Background()
	now := time.Unix(100, 0).UnixNano()

	first, err := core.AcquireSessionStateForConnect(ctx, acquireRequest("client-a", "owner-1", true, now))
	require.NoError(t, err)

	var buf bytes.Buffer
	require.NoError(t, core.WriteSnapshot(&buf))
	restored := NewCore()
	require.NoError(t, restored.RecoverSnapshot(&buf))

	retry, err := restored.AcquireSessionStateForConnect(ctx, acquireRequest("client-a", "owner-1", true, now))
	require.NoError(t, err)
	require.Equal(t, first.GetSession().GetStateEpoch(), retry.GetSession().GetStateEpoch())
	require.Equal(t, first.GetTransition().GetTransitionID(), retry.GetTransition().GetTransitionID())
	require.Equal(t, first.GetTransition().GetFromEpoch(), retry.GetTransition().GetFromEpoch())
}

func TestAcquireSessionStateForConnectRetryRequiresStoredTransition(t *testing.T) {
	core := NewCore()
	ctx := context.Background()
	now := time.Unix(100, 0).UnixNano()

	first, err := core.AcquireSessionStateForConnect(ctx, acquireRequest("client-a", "owner-1", true, now))
	require.NoError(t, err)
	require.NotNil(t, first.GetSession().GetLastConnectTransition())

	core.sessions.Sessions["client-a"].LastConnectTransition = nil

	_, err = core.AcquireSessionStateForConnect(ctx, acquireRequest("client-a", "owner-1", true, now))
	require.ErrorIs(t, err, ErrLastConnectTransitionMissing)

	// A new OwnerToken is a real takeover, not a retried propose, so the
	// missing stored transition must not block allocating a new StateEpoch.
	takeover, err := core.AcquireSessionStateForConnect(ctx, acquireRequest("client-a", "owner-2", true, now+1))
	require.NoError(t, err)
	require.Equal(t, uint64(2), takeover.GetSession().GetStateEpoch())
	require.NotNil(t, takeover.GetSession().GetLastConnectTransition())
}

func TestAcquireSessionStateForConnectRejectsZeroLogTime(t *testing.T) {
	core := NewCore()
	_, err := core.AcquireSessionStateForConnect(
		context.Background(),
		acquireRequest("client-a", "owner-1", false, 0),
	)
	require.ErrorContains(t, err, "now unix nano")
}

func TestAcquireSessionStateForConnectReplacesCorruptedOrExpiredSessionWithoutBlocking(t *testing.T) {
	tests := []struct {
		name       string
		oldSession *proto_session.Session
		now        int64
	}{
		{
			name:       "corrupted zero epoch",
			oldSession: &proto_session.Session{ClientID: "client-a", StateEpoch: 0},
			now:        100,
		},
		{
			name:       "expired offline session",
			oldSession: &proto_session.Session{ClientID: "client-a", StateEpoch: 4, ExpireAtUnixNano: 100},
			now:        101,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			core := NewCore()
			core.sessions.StateSequence = tt.oldSession.GetStateEpoch()
			core.sessions.Sessions["client-a"] = tt.oldSession
			core.sessions.Owners["client-a"] = &proto_session.SessionOwner{
				ClientID: "client-a", OwnerToken: "owner-old", NodeID: 1, Online: true,
			}

			response, err := core.AcquireSessionStateForConnect(
				context.Background(),
				acquireRequest("client-a", "owner-new", false, tt.now),
			)
			require.NoError(t, err)
			require.NotNil(t, response.GetSession())
			require.Greater(t, response.GetSession().GetStateEpoch(), tt.oldSession.GetStateEpoch())
			require.Equal(t, "owner-new", response.GetOwner().GetOwnerToken())
		})
	}
}

func TestDeleteExpiredSessionsDeletesAuthorityStateWithoutCleanupJob(t *testing.T) {
	core := NewCore()
	now := time.Unix(100, 0).UnixNano()
	core.sessions.Sessions["client-b"] = &proto_session.Session{ClientID: "client-b", StateEpoch: 2, ExpireAtUnixNano: now}
	core.sessions.Owners["client-b"] = &proto_session.SessionOwner{ClientID: "client-b", OwnerToken: "owner-b"}
	core.sessions.Sessions["client-a"] = &proto_session.Session{ClientID: "client-a", StateEpoch: 1, ExpireAtUnixNano: now}
	core.sessions.Owners["client-a"] = &proto_session.SessionOwner{ClientID: "client-a", OwnerToken: "owner-a"}

	deleted, err := core.DeleteExpiredSessions(context.Background(), now+1)
	require.NoError(t, err)
	require.Equal(t, []string{"client-a", "client-b"}, deleted)
	require.Nil(t, core.sessions.GetSessions()["client-a"])
	require.Nil(t, core.sessions.GetOwners()["client-a"])
}

func TestRecoverSnapshotDropsOldLifecycleGates(t *testing.T) {
	oldState := &proto_session.ClusterSessions{
		StateSequence: 7,
	}
	data, err := proto.Marshal(oldState)
	require.NoError(t, err)

	core := NewCore()
	require.NoError(t, core.RecoverSnapshot(bytes.NewReader(data)))
	require.Equal(t, uint64(7), core.sessions.GetStateSequence())

	acquired, err := core.AcquireSessionStateForConnect(
		context.Background(),
		acquireRequest("client-new", "owner-new", false, 100),
	)
	require.NoError(t, err)
	require.Equal(t, uint64(8), acquired.GetSession().GetStateEpoch())
}

func TestAcquireSessionStateForConnectAllocationOverflowIsAtomic(t *testing.T) {
	overflow := NewCore()
	overflow.sessions.StateSequence = math.MaxUint64
	before := proto.Clone(overflow.sessions).(*proto_session.ClusterSessions)
	_, err := overflow.AcquireSessionStateForConnect(
		context.Background(),
		acquireRequest("client-a", "owner-a", false, 100),
	)
	require.ErrorContains(t, err, "exhausted")
	require.True(t, proto.Equal(before, overflow.sessions), "溢出必须保持整个原子状态不变")
}

func acquireRequest(clientID, ownerToken string, cleanStart bool, now int64) *proto_session.AcquireSessionStateForConnectRequest {
	return &proto_session.AcquireSessionStateForConnectRequest{
		ClientID: clientID,
		Owner: &proto_session.SessionOwner{
			ClientID: clientID, NodeID: 1, OwnerToken: ownerToken, Online: true,
		},
		CleanStart:  cleanStart,
		NowUnixNano: now,
	}
}
