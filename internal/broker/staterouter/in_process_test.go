package staterouter

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sessionmemory "github.com/BAN1ce/skyTree/internal/broker/sessioncenter/memory"
	sessionwal "github.com/BAN1ce/skyTree/internal/broker/sessioncenter/wal"
	submemory "github.com/BAN1ce/skyTree/internal/broker/subcenter/memory"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/session"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/subscription"
	"github.com/BAN1ce/skyTree/pkg/cluster"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	metadata_badgerstore "github.com/BAN1ce/skyTree/pkg/storage/delivery/metadata/badgerstore"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/BAN1ce/skyTree/proto/proto_topic"
	"github.com/google/uuid"
)

// ---------------------------------------------------------------------------
// Test fakes. Each embeds the real interface so only the methods exercised by
// a test need to be implemented; any unexpected call hits the nil embedded
// value and panics, which surfaces the mistake.
// ---------------------------------------------------------------------------

type fakeSessionCenter struct {
	session.Center

	calls       *[]string
	acquireResp *proto_session.AcquireSessionStateForConnectResponse

	openResp *proto_session.OpenSessionForConnectResponse
	openErr  error

	cleanStartErr error

	takeoverReq  *proto_session.TakeOverSessionOwnerRequest
	takeoverResp *proto_session.TakeOverSessionOwnerResponse
	takeoverErr  error

	saveReq *proto_session.SaveOfflineStateRequest
	saveErr error
}

func (f *fakeSessionCenter) AcquireSessionStateForConnect(
	_ context.Context,
	req *proto_session.AcquireSessionStateForConnectRequest,
) (*proto_session.AcquireSessionStateForConnectResponse, error) {
	if f.calls != nil {
		*f.calls = append(*f.calls, "acquire")
	}
	if f.acquireResp != nil {
		return f.acquireResp, f.openErr
	}
	if f.openErr != nil {
		return nil, f.openErr
	}
	if req.GetCleanStart() && f.cleanStartErr != nil {
		return nil, f.cleanStartErr
	}
	if f.takeoverErr != nil {
		return nil, f.takeoverErr
	}
	f.takeoverReq = &proto_session.TakeOverSessionOwnerRequest{Owner: req.GetOwner()}
	response := &proto_session.AcquireSessionStateForConnectResponse{Owner: req.GetOwner()}
	if f.openResp != nil {
		response.OldSession = f.openResp.GetOldSession()
		response.OldSessionExists = f.openResp.GetOldSessionExists()
		response.Session = f.openResp.GetSession()
	}
	if f.takeoverResp != nil {
		response.PreviousOwner = f.takeoverResp.GetPreviousOwner()
		response.PreviousOwnerExists = f.takeoverResp.GetPreviousOwnerExists()
		response.Owner = f.takeoverResp.GetOwner()
	}
	return response, nil
}

func (f *fakeSessionCenter) OpenSessionForConnect(
	_ context.Context,
	_ *proto_session.OpenSessionForConnectRequest,
) (*proto_session.OpenSessionForConnectResponse, error) {
	if f.calls != nil {
		*f.calls = append(*f.calls, "open")
	}
	return f.openResp, f.openErr
}

func (f *fakeSessionCenter) ReplaceSessionStateOnCleanStart(
	_ context.Context,
	_ *proto_session.ReplaceSessionStateOnCleanStartRequest,
) error {
	if f.calls != nil {
		*f.calls = append(*f.calls, "cleanStart")
	}
	return f.cleanStartErr
}

func (f *fakeSessionCenter) TakeOverSessionOwner(
	_ context.Context,
	req *proto_session.TakeOverSessionOwnerRequest,
) (*proto_session.TakeOverSessionOwnerResponse, error) {
	if f.calls != nil {
		*f.calls = append(*f.calls, "takeover")
	}
	f.takeoverReq = req
	return f.takeoverResp, f.takeoverErr
}

func (f *fakeSessionCenter) SaveOfflineState(
	_ context.Context,
	req *proto_session.SaveOfflineStateRequest,
) error {
	f.saveReq = req
	return f.saveErr
}

type fakeSubscriptionCenter struct {
	subscription.Center

	calls *[]string

	setTokenErr error

	createReqs []*proto_topic.SubRequest
	createResp *proto_topic.SubResponse
	createErr  error

	deleteReq *proto_topic.DeleteClientRequest
	deleteErr error

	listResp *proto_topic.GetClientSubscriptionsResponse
	listErr  error

	applyStatus    proto_topic.ClientStateTransitionApplyStatus
	applyStatusSet bool
	applyErr       error
	transition     *proto_session.ClientStateTransition
}

func (f *fakeSubscriptionCenter) ApplyClientStateTransition(
	_ context.Context,
	req *proto_topic.ApplyClientStateTransitionRequest,
) (*proto_topic.ApplyClientStateTransitionResponse, error) {
	if f.calls != nil {
		*f.calls = append(*f.calls, "applySubscriptionTransition")
	}
	f.transition = req.GetTransition()
	if f.applyErr != nil {
		return nil, f.applyErr
	}
	status := f.applyStatus
	if !f.applyStatusSet {
		status = proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED
	}
	return &proto_topic.ApplyClientStateTransitionResponse{
		Status: status,
	}, nil
}

func (f *fakeSubscriptionCenter) SetClientOwnerToken(
	_ context.Context,
	_ *proto_topic.SetClientOwnerTokenRequest,
) (*proto_topic.SetClientOwnerTokenResponse, error) {
	if f.calls != nil {
		*f.calls = append(*f.calls, "setOwnerToken")
	}
	return &proto_topic.SetClientOwnerTokenResponse{}, f.setTokenErr
}

func (f *fakeSubscriptionCenter) CreateSub(
	_ context.Context,
	req *proto_topic.SubRequest,
) (*proto_topic.SubResponse, error) {
	f.createReqs = append(f.createReqs, req)
	return f.createResp, f.createErr
}

func (f *fakeSubscriptionCenter) DeleteClient(
	_ context.Context,
	req *proto_topic.DeleteClientRequest,
) (*proto_topic.DeleteClientResponse, error) {
	f.deleteReq = req
	return &proto_topic.DeleteClientResponse{}, f.deleteErr
}

func (f *fakeSubscriptionCenter) ForceDeleteClient(context.Context, string) error {
	return f.deleteErr
}

func (f *fakeSubscriptionCenter) GetClientSubscriptions(
	_ context.Context,
	_ *proto_topic.GetClientSubscriptionsRequest,
) (*proto_topic.GetClientSubscriptionsResponse, error) {
	return f.listResp, f.listErr
}

type fakeDeliveryTransitionStore struct {
	calls      *[]string
	transition *proto_session.ClientStateTransition
	status     persistence.ClientStateTransitionApplyStatus
	statusSet  bool
	err        error
}

func (f *fakeDeliveryTransitionStore) ApplyClientStateTransition(
	_ context.Context,
	transition *proto_session.ClientStateTransition,
) (persistence.ClientStateTransitionApplyStatus, error) {
	if f.calls != nil {
		*f.calls = append(*f.calls, "applyDeliveryTransition")
	}
	f.transition = transition
	if f.err != nil {
		return persistence.ClientStateTransitionUnknown, f.err
	}
	if f.statusSet {
		return f.status, nil
	}
	return persistence.ClientStateTransitionApplied, nil
}

type fakeNodeController struct {
	cluster.NodeController

	nodeID     uint64
	clientID   string
	ownerToken string
	called     bool
	err        error
}

func (f *fakeNodeController) RequestCloseClient(
	_ context.Context,
	nodeID uint64,
	clientID string,
	ownerToken string,
) error {
	f.called = true
	f.nodeID = nodeID
	f.clientID = clientID
	f.ownerToken = ownerToken
	return f.err
}

// noopPublishRoute is a PublishRoute handler that does nothing, for wiring
// clients in tests that don't exercise RoutePublish.
func noopPublishRoute(context.Context, RoutePublishRequest) error { return nil }

// newTestClient builds an InProcessClient directly from fakes, bypassing
// NewInProcessClient so individual collaborators can be nil when unused.
func newTestClient(
	sc session.Center,
	subc subscription.Center,
	deliveryTransitions persistence.ClientStateTransitionStore,
	nc cluster.NodeController,
	route PublishRouteHandler,
) *InProcessClient {
	transitionCenter, _ := sc.(session.StateTransitionCenter)
	return &InProcessClient{
		sessionCenter:      sc,
		transitionCenter:   transitionCenter,
		subscriptionCenter: subc,
		transitionAppliers: testTransitionAppliers(subc, deliveryTransitions),
		nodeController:     nc,
		publishRoute:       route,
	}
}

func testTransitionAppliers(
	subc subscription.Center,
	deliveryTransitions persistence.ClientStateTransitionStore,
) []ClientStateTransitionApplier {
	appliers := make([]ClientStateTransitionApplier, 0, 2)
	if subc != nil {
		appliers = append(appliers, subscriptionTransitionApplier{center: subc})
	}
	if deliveryTransitions != nil {
		appliers = append(appliers, deliveryTransitionApplier{store: deliveryTransitions})
	}
	return appliers
}

// ---------------------------------------------------------------------------
// NewInProcessClient
// ---------------------------------------------------------------------------

func TestNewInProcessClient(t *testing.T) {
	full := InProcessDependencies{
		SessionCenter:       &fakeSessionCenter{},
		SubscriptionCenter:  &fakeSubscriptionCenter{},
		DeliveryTransitions: &fakeDeliveryTransitionStore{},
		NodeController:      &fakeNodeController{},
		PublishRoute:        noopPublishRoute,
	}

	t.Run("valid", func(t *testing.T) {
		c, err := NewInProcessClient(full)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if c == nil {
			t.Fatal("expected non-nil client")
		}
	})

	t.Run("nil session center", func(t *testing.T) {
		deps := full
		deps.SessionCenter = nil
		if _, err := NewInProcessClient(deps); err == nil {
			t.Fatal("expected error for nil session center")
		}
	})

	t.Run("nil subscription center", func(t *testing.T) {
		deps := full
		deps.SubscriptionCenter = nil
		if _, err := NewInProcessClient(deps); err == nil {
			t.Fatal("expected error for nil subscription center")
		}
	})

	t.Run("nil delivery transitions", func(t *testing.T) {
		deps := full
		deps.DeliveryTransitions = nil
		if _, err := NewInProcessClient(deps); err != nil {
			t.Fatalf("delivery transitions should be optional, got %v", err)
		}
	})

	t.Run("nil publish route", func(t *testing.T) {
		deps := full
		deps.PublishRoute = nil
		if _, err := NewInProcessClient(deps); err == nil {
			t.Fatal("expected error for nil publish route")
		}
	})

	t.Run("nil node controller is allowed", func(t *testing.T) {
		deps := full
		deps.NodeController = nil
		if _, err := NewInProcessClient(deps); err != nil {
			t.Fatalf("node controller should be optional, got %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// NewRoutePublishHandler
// ---------------------------------------------------------------------------

func TestNewRoutePublishHandler(t *testing.T) {
	if _, err := NewRoutePublishHandler(nil); err == nil {
		t.Fatal("expected error for nil handler")
	}
	h, err := NewRoutePublishHandler(noopPublishRoute)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if h == nil {
		t.Fatal("expected non-nil handler")
	}
}

// ---------------------------------------------------------------------------
// subscribeWithQoSCap (pure)
// ---------------------------------------------------------------------------

func TestSubscribeWithQoSCap(t *testing.T) {
	t.Run("nil packet", func(t *testing.T) {
		if got := subscribeWithQoSCap(nil, 1); got != nil {
			t.Fatalf("expected nil, got %v", got)
		}
	})

	t.Run("caps qos and leaves original untouched", func(t *testing.T) {
		original := &packets.Subscribe{
			Subscriptions: []packets.SubOptions{
				{Topic: "a", QoS: 2},
				{Topic: "b", QoS: 0},
			},
		}
		capped := subscribeWithQoSCap(original, 1)
		if capped.Subscriptions[0].QoS != 1 {
			t.Fatalf("expected QoS capped to 1, got %d", capped.Subscriptions[0].QoS)
		}
		if capped.Subscriptions[1].QoS != 0 {
			t.Fatalf("expected QoS 0 preserved, got %d", capped.Subscriptions[1].QoS)
		}
		if original.Subscriptions[0].QoS != 2 {
			t.Fatalf("original packet must not be mutated, got %d", original.Subscriptions[0].QoS)
		}
	})

	t.Run("out-of-range max returns packet unchanged", func(t *testing.T) {
		original := &packets.Subscribe{
			Subscriptions: []packets.SubOptions{{Topic: "a", QoS: 2}},
		}
		if got := subscribeWithQoSCap(original, 5); got != original {
			t.Fatal("expected same packet for out-of-range maxQoS")
		}
		if got := subscribeWithQoSCap(original, -1); got != original {
			t.Fatal("expected same packet for negative maxQoS")
		}
	})
}

// ---------------------------------------------------------------------------
// validation helpers
// ---------------------------------------------------------------------------

func TestValidateClientOwnerRequest(t *testing.T) {
	cases := []struct {
		name       string
		clientID   string
		ownerToken string
		nodeID     uint64
		wantErr    bool
	}{
		{"ok", "c1", "tok", 1, false},
		{"empty client id", "", "tok", 1, true},
		{"empty owner token", "c1", "", 1, true},
		{"zero node id", "c1", "tok", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateClientOwnerRequest(tc.clientID, tc.ownerToken, tc.nodeID)
			if (err != nil) != tc.wantErr {
				t.Fatalf("wantErr=%v got %v", tc.wantErr, err)
			}
		})
	}
}

func TestValidateAcquireSessionRequest(t *testing.T) {
	base := AcquireSessionRequest{ClientID: "c1", OwnerToken: "tok", BrokerNodeID: 1, NowUnixNano: 1}
	if err := validateAcquireSessionRequest(base); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	bad := base
	bad.NowUnixNano = 0
	if err := validateAcquireSessionRequest(bad); err == nil {
		t.Fatal("expected error for zero NowUnixNano")
	}
}

// ---------------------------------------------------------------------------
// AcquireSession
// ---------------------------------------------------------------------------

func TestAcquireSession(t *testing.T) {
	baseReq := AcquireSessionRequest{
		BrokerNodeID:          7,
		ClientID:              "c1",
		OwnerToken:            "tok-1",
		SessionExpiryInterval: 60,
		NowUnixNano:           1234,
	}

	tests := []struct {
		name              string
		req               AcquireSessionRequest
		transition        *proto_session.ClientStateTransition
		applyStatus       proto_topic.ClientStateTransitionApplyStatus
		applyErr          error
		deliveryStatus    persistence.ClientStateTransitionApplyStatus
		deliveryStatusSet bool
		deliveryErr       error
		wantCalls         []string
		wantErr           bool
		wantErrText       string
	}{
		{
			name:      "without transition only acquires session owner",
			req:       baseReq,
			wantCalls: []string{"acquire"},
		},
		{
			name: "transition propagates to subscription and best-effort delivery stores",
			req:  baseReq,
			transition: &proto_session.ClientStateTransition{
				TransitionID:      "transition-current",
				ClientID:          "c1",
				Kind:              proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE,
				OwnerToken:        "tok-1",
				FromEpoch:         0,
				ToEpoch:           1,
				CreatedAtUnixNano: 1,
			},
			applyStatus: proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED,
			wantCalls:   []string{"acquire", "applySubscriptionTransition", "applyDeliveryTransition"},
		},
		{
			name: "stale transition notification blocks connect",
			req:  baseReq,
			transition: &proto_session.ClientStateTransition{
				TransitionID:      "transition-stale",
				ClientID:          "c1",
				Kind:              proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE,
				OwnerToken:        "tok-1",
				FromEpoch:         1,
				ToEpoch:           2,
				CreatedAtUnixNano: 1,
			},
			applyStatus: proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE,
			wantCalls:   []string{"acquire", "applySubscriptionTransition"},
			wantErr:     true,
		},
		{
			name: "subscription notification error blocks connect",
			req:  baseReq,
			transition: &proto_session.ClientStateTransition{
				TransitionID:      "transition-error",
				ClientID:          "c1",
				Kind:              proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE,
				OwnerToken:        "tok-1",
				FromEpoch:         0,
				ToEpoch:           1,
				CreatedAtUnixNano: 1,
			},
			applyErr:  errors.New("subcenter unavailable"),
			wantCalls: []string{"acquire", "applySubscriptionTransition"},
			wantErr:   true,
		},
		{
			name: "delivery notification error blocks connect", wantErr: true,
			req: baseReq,
			transition: &proto_session.ClientStateTransition{
				TransitionID:      "transition-delivery-error",
				ClientID:          "c1",
				Kind:              proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE,
				OwnerToken:        "tok-1",
				FromEpoch:         0,
				ToEpoch:           1,
				CreatedAtUnixNano: 1,
			},
			applyStatus: proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED,
			deliveryErr: errors.New("delivery unavailable"),
			wantCalls:   []string{"acquire", "applySubscriptionTransition", "applyDeliveryTransition"},
		},
		{
			name: "delivery stale transition blocks connect", wantErr: true,
			req: baseReq,
			transition: &proto_session.ClientStateTransition{
				TransitionID:      "transition-delivery-stale",
				ClientID:          "c1",
				Kind:              proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE,
				OwnerToken:        "tok-1",
				FromEpoch:         0,
				ToEpoch:           1,
				CreatedAtUnixNano: 1,
			},
			applyStatus:       proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED,
			deliveryStatus:    persistence.ClientStateTransitionStale,
			deliveryStatusSet: true,
			wantCalls:         []string{"acquire", "applySubscriptionTransition", "applyDeliveryTransition"},
		},
		{
			name: "validation failure short circuits",
			req: AcquireSessionRequest{
				BrokerNodeID: 7,
				ClientID:     "c1",
				NowUnixNano:  1234,
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			sc := &fakeSessionCenter{
				calls: &calls,
				acquireResp: &proto_session.AcquireSessionStateForConnectResponse{
					Session:    &proto_session.Session{ClientID: "c1", StateEpoch: 1},
					Owner:      &proto_session.SessionOwner{ClientID: "c1", OwnerToken: "tok-1", NodeID: 7, Online: true},
					Transition: tt.transition,
				},
			}
			subc := &fakeSubscriptionCenter{
				calls:          &calls,
				applyStatus:    tt.applyStatus,
				applyStatusSet: tt.applyStatus != proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLY_UNSPECIFIED,
				applyErr:       tt.applyErr,
			}
			deliveryTransitions := &fakeDeliveryTransitionStore{
				calls:     &calls,
				status:    tt.deliveryStatus,
				statusSet: tt.deliveryStatusSet,
				err:       tt.deliveryErr,
			}
			c := newTestClient(sc, subc, deliveryTransitions, nil, noopPublishRoute)

			resp, err := c.AcquireSession(context.Background(), tt.req)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				if tt.wantErrText != "" && !strings.Contains(err.Error(), tt.wantErrText) {
					t.Fatalf("expected error containing %q, got %v", tt.wantErrText, err)
				}
				assertCalls(t, calls, tt.wantCalls)
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if resp == nil || resp.OpenSession == nil || resp.Takeover == nil || !resp.OwnerAcquired {
				t.Fatalf("expected acquired non-pending response, got %+v", resp)
			}
			if tt.transition != nil && !tt.wantErr {
				if subc.transition != tt.transition {
					t.Fatalf("subscription transition pointer mismatch: got=%p want=%p", subc.transition, tt.transition)
				}
			}
			assertCalls(t, calls, tt.wantCalls)
		})
	}

}

func TestAcquireSessionErrors(t *testing.T) {
	baseReq := AcquireSessionRequest{
		BrokerNodeID:          7,
		ClientID:              "c1",
		OwnerToken:            "tok-1",
		SessionExpiryInterval: 60,
		NowUnixNano:           1234,
	}

	t.Run("propagates open error", func(t *testing.T) {
		sentinel := errors.New("open boom")
		sc := &fakeSessionCenter{openErr: sentinel}
		subc := &fakeSubscriptionCenter{}
		c := newTestClient(sc, subc, nil, nil, noopPublishRoute)
		if _, err := c.AcquireSession(context.Background(), baseReq); !errors.Is(err, sentinel) {
			t.Fatalf("expected open error, got %v", err)
		}
	})

	t.Run("propagates takeover error", func(t *testing.T) {
		sentinel := errors.New("takeover boom")
		sc := &fakeSessionCenter{
			openResp:    &proto_session.OpenSessionForConnectResponse{},
			takeoverErr: sentinel,
		}
		subc := &fakeSubscriptionCenter{}
		c := newTestClient(sc, subc, nil, nil, noopPublishRoute)
		if _, err := c.AcquireSession(context.Background(), baseReq); !errors.Is(err, sentinel) {
			t.Fatalf("expected takeover error, got %v", err)
		}
	})
}

func TestAcquireSessionAppliesDerivedStateWithRealCenters(t *testing.T) {
	ctx := context.Background()
	sessionCenter := sessionmemory.NewCore()
	subCenter := submemory.NewMemorySubCenter()
	router, err := NewInProcessClient(InProcessDependencies{
		SessionCenter:       sessionCenter,
		SubscriptionCenter:  subCenter,
		DeliveryTransitions: &fakeDeliveryTransitionStore{},
		PublishRoute:        noopPublishRoute,
	})
	if err != nil {
		t.Fatalf("NewInProcessClient: %v", err)
	}

	first, err := router.AcquireSession(ctx, AcquireSessionRequest{
		BrokerNodeID:          1,
		ClientID:              "client-real",
		OwnerToken:            "owner-1",
		CleanStart:            true,
		SessionExpiryInterval: 60,
		NowUnixNano:           100,
	})
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	if first == nil || !first.OwnerAcquired || first.StateEpoch == 0 {
		t.Fatalf("first acquire did not return acquired owner: %+v", first)
	}
	second, err := router.AcquireSession(ctx, AcquireSessionRequest{
		BrokerNodeID:          1,
		ClientID:              "client-real",
		OwnerToken:            "owner-2",
		CleanStart:            true,
		SessionExpiryInterval: 60,
		NowUnixNano:           200,
	})
	if err != nil {
		t.Fatalf("clean start acquire: %v", err)
	}
	if second == nil || !second.OwnerAcquired || second.StateEpoch <= first.StateEpoch {
		t.Fatalf("clean start did not replace logical session: first=%+v second=%+v", first, second)
	}
}

func TestAcquireSessionRepairsMissingSubscriptionProjectionOnCleanStartReplace(t *testing.T) {
	ctx := context.Background()
	sessionCenter := sessionmemory.NewCore()
	seed, err := sessionCenter.AcquireSessionStateForConnect(ctx, &proto_session.AcquireSessionStateForConnectRequest{
		ClientID:    "client-recovered",
		NowUnixNano: 100,
		Owner: &proto_session.SessionOwner{
			ClientID:   "client-recovered",
			NodeID:     1,
			OwnerToken: "owner-old",
			Online:     true,
		},
	})
	if err != nil {
		t.Fatalf("seed session state: %v", err)
	}
	if seed.GetSession().GetStateEpoch() == 0 {
		t.Fatalf("seed session has no epoch: %+v", seed)
	}

	subCenter := submemory.NewMemorySubCenter()
	deliveryStore, err := metadata_badgerstore.NewLocalDeliveryMetadataStore(t.TempDir(), 1)
	if err != nil {
		t.Fatalf("NewLocalDeliveryMetadataStore: %v", err)
	}
	if err := deliveryStore.EnsureDeliverySchema(ctx); err != nil {
		t.Fatalf("EnsureDeliverySchema: %v", err)
	}
	router, err := NewInProcessClient(InProcessDependencies{
		SessionCenter:       sessionCenter,
		SubscriptionCenter:  subCenter,
		DeliveryTransitions: deliveryStore,
		PublishRoute:        noopPublishRoute,
	})
	if err != nil {
		t.Fatalf("NewInProcessClient: %v", err)
	}

	resp, err := router.AcquireSession(ctx, AcquireSessionRequest{
		BrokerNodeID:          1,
		ClientID:              "client-recovered",
		OwnerToken:            "owner-new",
		CleanStart:            true,
		SessionExpiryInterval: 60,
		NowUnixNano:           200,
	})
	if err != nil {
		t.Fatalf("clean start acquire with missing projection: %v", err)
	}
	if resp == nil || resp.StateEpoch <= seed.GetSession().GetStateEpoch() {
		t.Fatalf("expected replacement epoch after clean start: seed=%+v resp=%+v", seed, resp)
	}

	created, err := subCenter.CreateSub(ctx, &proto_topic.SubRequest{
		ClientID:   "client-recovered",
		OwnerToken: "owner-new",
		StateEpoch: resp.StateEpoch,
		Topics: []*proto_topic.SubOption{{
			Topic: "projection/recovered",
			QoS:   1,
		}},
	})
	if err != nil {
		t.Fatalf("CreateSub after repaired projection: %v", err)
	}
	if !created.GetSuccess() {
		t.Fatalf("expected subscription fence to be repaired for epoch %d", resp.StateEpoch)
	}

	status, err := deliveryStore.AppendDeliveryTask(ctx, persistence.DeliveryTask{
		TS:          time.Unix(0, 300),
		TaskID:      uuid.New(),
		ClientID:    "client-recovered",
		MessageID:   uuid.New(),
		StateEpoch:  resp.StateEpoch,
		DeliveryQoS: 1,
	})
	if err != nil {
		t.Fatalf("AppendDeliveryTask after repaired projection: %v", err)
	}
	if status != persistence.DeliveryAppendInserted {
		t.Fatalf("AppendDeliveryTask status = %v, want inserted", status)
	}
}

func TestAcquireSessionAppliesTransitionToDeliveryQueue(t *testing.T) {
	ctx := context.Background()
	sessionCenter := sessionmemory.NewCore()
	subCenter := submemory.NewMemorySubCenter()
	deliveryStore, err := metadata_badgerstore.NewLocalDeliveryMetadataStore(t.TempDir(), 1)
	if err != nil {
		t.Fatalf("NewLocalDeliveryMetadataStore: %v", err)
	}
	if err := deliveryStore.EnsureDeliverySchema(ctx); err != nil {
		t.Fatalf("EnsureDeliverySchema: %v", err)
	}
	router, err := NewInProcessClient(InProcessDependencies{
		SessionCenter:       sessionCenter,
		SubscriptionCenter:  subCenter,
		DeliveryTransitions: deliveryStore,
		PublishRoute:        noopPublishRoute,
	})
	if err != nil {
		t.Fatalf("NewInProcessClient: %v", err)
	}

	resp, err := router.AcquireSession(ctx, AcquireSessionRequest{
		BrokerNodeID:          1,
		ClientID:              "presence-consumer",
		OwnerToken:            "owner-presence",
		CleanStart:            true,
		SessionExpiryInterval: 60,
		NowUnixNano:           100,
	})
	if err != nil {
		t.Fatalf("AcquireSession: %v", err)
	}
	if resp == nil || resp.StateEpoch == 0 {
		t.Fatalf("AcquireSession returned missing state epoch: %+v", resp)
	}

	status, err := deliveryStore.AppendDeliveryTask(ctx, persistence.DeliveryTask{
		TS:          time.Unix(0, 200),
		TaskID:      uuid.New(),
		ClientID:    "presence-consumer",
		MessageID:   uuid.New(),
		StateEpoch:  resp.StateEpoch,
		DeliveryQoS: 1,
	})
	if err != nil {
		t.Fatalf("AppendDeliveryTask returned error after AcquireSession: %v", err)
	}
	if status != persistence.DeliveryAppendInserted {
		t.Fatalf("AppendDeliveryTask status = %v, want inserted", status)
	}
}

func TestAcquireSessionWithRecoveredWALDoesNotBlockNewOwner(t *testing.T) {
	ctx := context.Background()
	baseDir := filepath.Join(t.TempDir(), "session_center")
	firstSessionCenter, err := sessionwal.NewLocalWALCenter(baseDir, 0, 10000)
	if err != nil {
		t.Fatalf("new wal center: %v", err)
	}
	_, err = firstSessionCenter.AcquireSessionStateForConnect(ctx, &proto_session.AcquireSessionStateForConnectRequest{
		ClientID:    "client-wal",
		NowUnixNano: 100,
		Owner: &proto_session.SessionOwner{
			ClientID:   "client-wal",
			NodeID:     1,
			OwnerToken: "owner-old",
			Online:     true,
		},
	})
	if err != nil {
		t.Fatalf("seed session state: %v", err)
	}
	if err := firstSessionCenter.Close(); err != nil {
		t.Fatalf("close first wal center: %v", err)
	}

	recoveredSessionCenter, err := sessionwal.NewLocalWALCenter(baseDir, 0, 10000)
	if err != nil {
		t.Fatalf("recover wal center: %v", err)
	}
	defer func() { _ = recoveredSessionCenter.Close() }()
	router, err := NewInProcessClient(InProcessDependencies{
		SessionCenter:       recoveredSessionCenter,
		SubscriptionCenter:  &fakeSubscriptionCenter{},
		DeliveryTransitions: &fakeDeliveryTransitionStore{},
		PublishRoute:        noopPublishRoute,
	})
	if err != nil {
		t.Fatalf("NewInProcessClient: %v", err)
	}

	resp, err := router.AcquireSession(ctx, AcquireSessionRequest{
		BrokerNodeID:          1,
		ClientID:              "client-wal",
		OwnerToken:            "owner-new",
		CleanStart:            true,
		SessionExpiryInterval: 60,
		NowUnixNano:           200,
	})
	if err != nil {
		t.Fatalf("recovered acquire: %v", err)
	}
	if resp == nil || !resp.OwnerAcquired || resp.Takeover == nil {
		t.Fatalf("recovered acquire did not acquire owner: %+v", resp)
	}
}

// ---------------------------------------------------------------------------
// SaveOfflineState
// ---------------------------------------------------------------------------

func TestSaveOfflineState(t *testing.T) {
	t.Run("validates owner", func(t *testing.T) {
		c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nil, noopPublishRoute)
		err := c.SaveOfflineState(context.Background(), SaveOfflineStateRequest{ClientID: "c1"})
		if err == nil {
			t.Fatal("expected validation error for missing owner token")
		}
	})

	t.Run("passes fields through", func(t *testing.T) {
		sc := &fakeSessionCenter{}
		c := newTestClient(sc, &fakeSubscriptionCenter{}, nil, nil, noopPublishRoute)
		req := SaveOfflineStateRequest{
			BrokerNodeID:          1,
			ClientID:              "c1",
			OwnerToken:            "tok",
			ClearWill:             true,
			SessionExpiryInterval: 120,
			NowUnixNano:           99,
		}
		if err := c.SaveOfflineState(context.Background(), req); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if sc.saveReq == nil {
			t.Fatal("expected SaveOfflineState to be called")
		}
		if sc.saveReq.ClientID != "c1" || sc.saveReq.OwnerToken != "tok" || !sc.saveReq.ClearWill {
			t.Fatalf("fields not propagated: %+v", sc.saveReq)
		}
	})
}

// ---------------------------------------------------------------------------
// Subscribe
// ---------------------------------------------------------------------------

func TestSubscribe(t *testing.T) {
	t.Run("validates owner", func(t *testing.T) {
		c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nil, noopPublishRoute)
		_, err := c.Subscribe(context.Background(), SubscribeRequest{ClientID: "c1", BrokerNodeID: 1})
		if err == nil {
			t.Fatal("expected validation error for missing owner token")
		}
	})

	t.Run("nil subscribe packet", func(t *testing.T) {
		c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nil, noopPublishRoute)
		_, err := c.Subscribe(context.Background(), SubscribeRequest{ClientID: "c1", OwnerToken: "t", BrokerNodeID: 1})
		if err == nil {
			t.Fatal("expected error for nil subscribe packet")
		}
	})

	t.Run("caps qos and maps granted result", func(t *testing.T) {
		subc := &fakeSubscriptionCenter{
			createResp: &proto_topic.SubResponse{Topics: map[string]int32{"a": 1}},
		}
		c := newTestClient(&fakeSessionCenter{}, subc, nil, nil, noopPublishRoute)
		resp, err := c.Subscribe(context.Background(), SubscribeRequest{
			ClientID:     "c1",
			OwnerToken:   "tok",
			BrokerNodeID: 1,
			StateEpoch:   7,
			MaxQoS:       1,
			Subscribe: &packets.Subscribe{
				Subscriptions: []packets.SubOptions{{Topic: "a", QoS: 2}},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(resp.GrantedQoS) != 1 || resp.GrantedQoS[0] != 1 {
			t.Fatalf("unexpected granted QoS: %v", resp.GrantedQoS)
		}
		// QoS was capped to MaxQoS before reaching CreateSub.
		if len(subc.createReqs) != 1 {
			t.Fatalf("expected 1 CreateSub call, got %d", len(subc.createReqs))
		}
		if got := subc.createReqs[0].Topics[0].QoS; got != 1 {
			t.Fatalf("expected capped QoS 1 sent to CreateSub, got %d", got)
		}
		if got := subc.createReqs[0].GetStateEpoch(); got != 7 {
			t.Fatalf("expected StateEpoch 7 sent to CreateSub, got %d", got)
		}
	})

	t.Run("missing topic in response yields -1", func(t *testing.T) {
		subc := &fakeSubscriptionCenter{
			createResp: &proto_topic.SubResponse{Topics: map[string]int32{}},
		}
		c := newTestClient(&fakeSessionCenter{}, subc, nil, nil, noopPublishRoute)
		resp, err := c.Subscribe(context.Background(), SubscribeRequest{
			ClientID:     "c1",
			OwnerToken:   "tok",
			BrokerNodeID: 1,
			StateEpoch:   8,
			Subscribe: &packets.Subscribe{
				Subscriptions: []packets.SubOptions{{Topic: "a", QoS: 1}},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.GrantedQoS[0] != -1 {
			t.Fatalf("expected -1 for unacked topic, got %d", resp.GrantedQoS[0])
		}
	})
}

// ---------------------------------------------------------------------------
// DeleteClientSubscriptions
// ---------------------------------------------------------------------------

func TestDeleteClientSubscriptions(t *testing.T) {
	t.Run("validates owner", func(t *testing.T) {
		c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nil, noopPublishRoute)
		err := c.DeleteClientSubscriptions(context.Background(), DeleteClientSubscriptionsRequest{ClientID: "c1", BrokerNodeID: 1})
		if err == nil {
			t.Fatal("expected validation error")
		}
	})

	t.Run("passes owner token through", func(t *testing.T) {
		subc := &fakeSubscriptionCenter{}
		c := newTestClient(&fakeSessionCenter{}, subc, nil, nil, noopPublishRoute)
		err := c.DeleteClientSubscriptions(context.Background(), DeleteClientSubscriptionsRequest{
			ClientID: "c1", OwnerToken: "tok", BrokerNodeID: 1, StateEpoch: 9,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if subc.deleteReq == nil || subc.deleteReq.OwnerToken != "tok" || subc.deleteReq.StateEpoch != 9 {
			t.Fatalf("owner token not propagated: %+v", subc.deleteReq)
		}
	})
}

// ---------------------------------------------------------------------------
// ListClientSubscriptions
// ---------------------------------------------------------------------------

func TestListClientSubscriptions(t *testing.T) {
	t.Run("requires client id", func(t *testing.T) {
		c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nil, noopPublishRoute)
		if _, err := c.ListClientSubscriptions(context.Background(), ListClientSubscriptionsRequest{BrokerNodeID: 1}); err == nil {
			t.Fatal("expected error for missing client id")
		}
	})

	t.Run("requires node id", func(t *testing.T) {
		c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nil, noopPublishRoute)
		if _, err := c.ListClientSubscriptions(context.Background(), ListClientSubscriptionsRequest{ClientID: "c1"}); err == nil {
			t.Fatal("expected error for missing node id")
		}
	})

	t.Run("nil topics normalized to empty map", func(t *testing.T) {
		subc := &fakeSubscriptionCenter{listResp: &proto_topic.GetClientSubscriptionsResponse{Topics: nil}}
		c := newTestClient(&fakeSessionCenter{}, subc, nil, nil, noopPublishRoute)
		resp, err := c.ListClientSubscriptions(context.Background(), ListClientSubscriptionsRequest{ClientID: "c1", BrokerNodeID: 1, StateEpoch: 1})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Topics == nil {
			t.Fatal("expected non-nil topics map")
		}
		if len(resp.Topics) != 0 {
			t.Fatalf("expected empty map, got %v", resp.Topics)
		}
	})

	t.Run("returns topics", func(t *testing.T) {
		subc := &fakeSubscriptionCenter{
			listResp: &proto_topic.GetClientSubscriptionsResponse{
				Topics: map[string]*proto_topic.SubOption{"a": {Topic: "a"}},
			},
		}
		c := newTestClient(&fakeSessionCenter{}, subc, nil, nil, noopPublishRoute)
		resp, err := c.ListClientSubscriptions(context.Background(), ListClientSubscriptionsRequest{ClientID: "c1", BrokerNodeID: 1, StateEpoch: 2})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := resp.Topics["a"]; !ok {
			t.Fatalf("expected topic 'a' in result, got %v", resp.Topics)
		}
	})
}

// ---------------------------------------------------------------------------
// RoutePublish
// ---------------------------------------------------------------------------

func TestRoutePublish(t *testing.T) {
	validReq := RoutePublishRequest{
		BrokerNodeID: 1,
		ClientID:     "c1",
		OwnerToken:   "tok",
		Message:      &brokerpublish.Message{Publish: &packets.Publish{Topic: "a"}},
	}

	t.Run("validates owner", func(t *testing.T) {
		c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nil, noopPublishRoute)
		err := c.RoutePublish(context.Background(), RoutePublishRequest{Message: validReq.Message})
		if err == nil {
			t.Fatal("expected validation error")
		}
	})

	t.Run("nil message", func(t *testing.T) {
		c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nil, noopPublishRoute)
		err := c.RoutePublish(context.Background(), RoutePublishRequest{BrokerNodeID: 1, ClientID: "c1", OwnerToken: "tok"})
		if err == nil {
			t.Fatal("expected error for nil message")
		}
	})

	t.Run("invokes handler", func(t *testing.T) {
		called := false
		var gotReq RoutePublishRequest
		route := func(_ context.Context, r RoutePublishRequest) error {
			called = true
			gotReq = r
			return nil
		}
		c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nil, route)
		if err := c.RoutePublish(context.Background(), validReq); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !called {
			t.Fatal("expected publish route handler to be invoked")
		}
		if gotReq.ClientID != "c1" {
			t.Fatalf("handler received wrong request: %+v", gotReq)
		}
	})

	t.Run("propagates handler error", func(t *testing.T) {
		sentinel := errors.New("route boom")
		route := func(context.Context, RoutePublishRequest) error { return sentinel }
		c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nil, route)
		if err := c.RoutePublish(context.Background(), validReq); !errors.Is(err, sentinel) {
			t.Fatalf("expected handler error, got %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// ClosePreviousOwner
// ---------------------------------------------------------------------------

func TestClosePreviousOwner(t *testing.T) {
	validPrev := &proto_session.SessionOwner{ClientID: "c1", NodeID: 9, OwnerToken: "old-tok"}

	t.Run("forwards to node controller", func(t *testing.T) {
		nc := &fakeNodeController{}
		c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nc, noopPublishRoute)
		err := c.ClosePreviousOwner(context.Background(), ClosePreviousOwnerRequest{
			BrokerNodeID:  1,
			ClientID:      "c1",
			PreviousOwner: validPrev,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !nc.called {
			t.Fatal("expected RequestCloseClient to be called")
		}
		if nc.nodeID != 9 || nc.clientID != "c1" || nc.ownerToken != "old-tok" {
			t.Fatalf("controller got wrong args: node=%d client=%s tok=%s", nc.nodeID, nc.clientID, nc.ownerToken)
		}
	})

	t.Run("nil node controller errors", func(t *testing.T) {
		c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nil, noopPublishRoute)
		err := c.ClosePreviousOwner(context.Background(), ClosePreviousOwnerRequest{
			BrokerNodeID:  1,
			ClientID:      "c1",
			PreviousOwner: validPrev,
		})
		if err == nil {
			t.Fatal("expected error when node controller is nil")
		}
	})

	t.Run("validation", func(t *testing.T) {
		nc := &fakeNodeController{}
		c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nc, noopPublishRoute)
		cases := []struct {
			name string
			req  ClosePreviousOwnerRequest
		}{
			{"missing client id", ClosePreviousOwnerRequest{BrokerNodeID: 1, PreviousOwner: validPrev}},
			{"missing node id", ClosePreviousOwnerRequest{ClientID: "c1", PreviousOwner: validPrev}},
			{"nil previous owner", ClosePreviousOwnerRequest{ClientID: "c1", BrokerNodeID: 1}},
			{"prev missing client id", ClosePreviousOwnerRequest{ClientID: "c1", BrokerNodeID: 1, PreviousOwner: &proto_session.SessionOwner{OwnerToken: "t"}}},
			{"prev missing token", ClosePreviousOwnerRequest{ClientID: "c1", BrokerNodeID: 1, PreviousOwner: &proto_session.SessionOwner{ClientID: "c1"}}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if err := c.ClosePreviousOwner(context.Background(), tc.req); err == nil {
					t.Fatal("expected validation error")
				}
			})
		}
	})
}

// ---------------------------------------------------------------------------
// HasMatchingSubscribers (validation only; routing exercised elsewhere)
// ---------------------------------------------------------------------------

func TestHasMatchingSubscribersValidation(t *testing.T) {
	c := newTestClient(&fakeSessionCenter{}, &fakeSubscriptionCenter{}, nil, nil, noopPublishRoute)
	cases := []struct {
		name string
		req  HasMatchingSubscribersRequest
	}{
		{"missing client id", HasMatchingSubscribersRequest{BrokerNodeID: 1, Topic: "a"}},
		{"missing node id", HasMatchingSubscribersRequest{ClientID: "c1", Topic: "a"}},
		{"missing topic", HasMatchingSubscribersRequest{ClientID: "c1", BrokerNodeID: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := c.HasMatchingSubscribers(context.Background(), tc.req); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func assertCalls(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("call sequence mismatch:\n got=%v\nwant=%v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("call sequence mismatch at %d:\n got=%v\nwant=%v", i, got, want)
		}
	}
}
