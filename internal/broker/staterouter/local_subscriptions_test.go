package staterouter

import (
	"context"
	"fmt"
	"testing"

	sessionmemory "github.com/BAN1ce/skyTree/internal/broker/sessioncenter/memory"
	subwal "github.com/BAN1ce/skyTree/internal/broker/subcenter/wal"
	"github.com/BAN1ce/skyTree/internal/broker/subcenter/wrapper"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	pb "github.com/BAN1ce/skyTree/proto/proto_topic"
	"github.com/stretchr/testify/require"
)

type localSubs struct {
	t        *testing.T
	dir      string
	count    uint64
	router   *InProcessClient
	center   *subwal.LocalWALCenter
	sessions *sessionmemory.Core
	now      int64
}

func newLocalSubs(t *testing.T, threshold uint64) *localSubs {
	s := &localSubs{t: t, dir: t.TempDir(), count: threshold, sessions: sessionmemory.NewCore()}
	s.open()
	t.Cleanup(func() { require.NoError(t, s.center.Close()) })
	return s
}

func (s *localSubs) open() {
	if s.center != nil {
		require.NoError(s.t, s.center.Close())
	}
	c, err := subwal.NewLocalWALCenter(s.dir, 0, s.count)
	require.NoError(s.t, err)
	s.center = c
	s.router, err = NewInProcessClient(InProcessDependencies{SessionCenter: s.sessions, SubscriptionCenter: wrapper.NewSubCenterWrapper(c), PublishRoute: noopPublishRoute})
	require.NoError(s.t, err)
}

func (s *localSubs) connect(id, owner string, clean bool, expiry uint32) uint64 {
	s.now++
	resp, err := s.router.AcquireSession(context.Background(), AcquireSessionRequest{BrokerNodeID: 1, ClientID: id, OwnerToken: owner, CleanStart: clean, SessionExpiryInterval: expiry, NowUnixNano: s.now})
	require.NoError(s.t, err)
	return resp.StateEpoch
}

func (s *localSubs) sub(id, owner string, epoch uint64, topic string) int32 {
	ack, err := s.router.Subscribe(context.Background(), SubscribeRequest{BrokerNodeID: 1, ClientID: id, OwnerToken: owner, StateEpoch: epoch, MaxQoS: 1, Subscribe: &packets.Subscribe{Subscriptions: []packets.SubOptions{{Topic: topic, QoS: 1}}}})
	require.NoError(s.t, err)
	return ack.GrantedQoS[0]
}

func (s *localSubs) match(topic string, clients ...string) {
	s.t.Helper()
	r, err := s.center.GetAllMatchClientV2(context.Background(), &pb.GetAllMatchClientV2Request{Topic: topic})
	require.NoError(s.t, err)
	var ids []string
	for _, m := range r.Matches {
		ids = append(ids, m.ClientID)
	}
	require.ElementsMatch(s.t, clients, ids, topic)
}

func TestLocalTemporarySubscriptionRecovery(t *testing.T) {
	for _, threshold := range []uint64{0, 1} {
		t.Run(fmt.Sprint(threshold), func(t *testing.T) {
			s := newLocalSubs(t, threshold)
			a := s.connect("tenantA.device", "a", false, 0)
			require.EqualValues(t, 1, s.sub("tenantA.device", "a", a, "telemetry/tenantA/+"))
			s.match("telemetry/tenantA/1", "tenantA.device")
			b := s.connect("tenantB.device", "b", true, 60)
			require.EqualValues(t, 1, s.sub("tenantB.device", "b", b, "telemetry/tenantB/+"))
			s.match("telemetry/tenantB/1", "tenantB.device")
			s.open()
			s.match("telemetry/tenantB/1", "tenantB.device")
			s.match("telemetry/tenantA/1")
			assertNoRecoveryData(t, s.dir, []string{"tenantA.device", "telemetry/tenantA"})
		})
	}
}

func TestLocalTemporaryTakeover(t *testing.T) {
	s := newLocalSubs(t, 0)
	a := s.connect("device", "old", true, 0)
	require.EqualValues(t, 1, s.sub("device", "old", a, "one"))
	require.Equal(t, a, s.connect("device", "new", false, 0))
	require.EqualValues(t, -1, s.sub("device", "old", a, "wrong"))
	retire := func(token string) pb.ClientStateTransitionApplyStatus {
		s.now++
		out, err := s.center.ApplyClientStateTransition(context.Background(), &pb.ApplyClientStateTransitionRequest{Transition: &proto_session.ClientStateTransition{Kind: proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE, ClientID: "device", OwnerToken: token, FromEpoch: a, TransitionID: "retire-" + token, CreatedAtUnixNano: s.now}})
		require.NoError(t, err)
		return out.Status
	}
	require.Equal(t, pb.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE, retire("old"))
	s.match("one", "device")
	s.match("wrong")
	require.Equal(t, pb.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED, retire("new"))
	s.match("one")
	require.EqualValues(t, -1, s.sub("device", "new", a, "after"))
}

func TestLocalSubscriptionExpiryChange(t *testing.T) {
	for _, threshold := range []uint64{0, 1} {
		t.Run(fmt.Sprint(threshold), func(t *testing.T) {
			s := newLocalSubs(t, threshold)
			epoch := s.connect("device", "first", true, 60)
			require.EqualValues(t, 1, s.sub("device", "first", epoch, "persistent"))
			require.Equal(t, epoch, s.connect("device", "second", false, 0))
			s.match("persistent", "device")
			require.EqualValues(t, 1, s.sub("device", "second", epoch, "temporary"))
			s.open()
			s.match("persistent")
			s.match("temporary")
			e := s.connect("device", "third", true, 0)
			require.EqualValues(t, 1, s.sub("device", "third", e, "promoted"))
			require.Equal(t, e, s.connect("device", "fourth", false, 60))
			s.open()
			s.match("promoted", "device")
			s.connect("device", "fifth", true, 0)
			s.match("promoted")
			s.open()
			s.match("promoted")
		})
	}
}

func TestLocalSubscriptionModeRoundTrip(t *testing.T) {
	for _, threshold := range []uint64{0, 1} {
		t.Run(fmt.Sprint(threshold), func(t *testing.T) {
			s := newLocalSubs(t, threshold)
			epoch := s.connect("same", "a", true, 90)
			require.EqualValues(t, 1, s.sub("same", "a", epoch, "before"))
			require.Equal(t, epoch, s.connect("same", "b", false, 0))
			resp, err := s.center.DeleteSub(context.Background(), &pb.UnSubRequest{ClientID: "same", OwnerToken: "b", StateEpoch: epoch, Topics: []string{"before"}})
			require.NoError(t, err)
			require.Equal(t, []int32{0}, resp.Topics)
			require.EqualValues(t, 1, s.sub("same", "b", epoch, "after"))
			require.Equal(t, epoch, s.connect("same", "c", false, 60))
			s.match("after", "same")
			s.open()
			s.match("before")
			s.match("after", "same")
			require.EqualValues(t, -1, s.sub("same", "b", epoch, "stale"))
		})
	}
}

func TestLocalLateSubscribeDoesNotReplay(t *testing.T) {
	s := newLocalSubs(t, 0)
	epoch := s.connect("same", "a", true, 90)
	require.EqualValues(t, 1, s.sub("same", "a", epoch, "before"))
	require.Equal(t, epoch, s.connect("same", "b", false, 0))
	_, err := s.center.ApplyClientStateTransition(context.Background(), &pb.ApplyClientStateTransitionRequest{Transition: &proto_session.ClientStateTransition{Kind: proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE, ClientID: "same", OwnerToken: "b", FromEpoch: epoch, TransitionID: "retire", CreatedAtUnixNano: 10}})
	require.NoError(t, err)
	require.EqualValues(t, -1, s.sub("same", "b", epoch, "stale"))
	s.open()
	s.match("stale")
	require.EqualValues(t, -1, s.sub("same", "b", epoch, "stale-again"))
}
