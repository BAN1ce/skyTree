package staterouter

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/delivery"
	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/session"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/subscription"
	"github.com/BAN1ce/skyTree/pkg/cluster"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/BAN1ce/skyTree/proto/proto_topic"
)

// PublishRouteHandler routes a client-published message to its subscribers.
// It is injected so the state router does not depend on the delivery layer directly.
type PublishRouteHandler func(context.Context, RoutePublishRequest) error

// ClientStateTransitionApplier 把 Session Center 已提交的 durable transition 应用到一个
// 派生 client-state projection。Session Center 是权威日志；subscription projection 是
// CONNECT 的强依赖，delivery projection 只能作为 best-effort cleanup/fence 更新。
type ClientStateTransitionApplier interface {
	ApplyClientStateTransition(ctx context.Context, acquired *AcquireSessionResponse) error
}

// InProcessDependencies bundles the collaborators required to build an
// InProcessClient. SessionCenter, SubscriptionCenter and PublishRoute are
// mandatory; DeliveryTransitions and NodeController are optional. Delivery
// transition failures must not block CONNECT because Raft session center is the
// lifecycle source of truth.
type InProcessDependencies struct {
	SessionCenter       session.Center
	SubscriptionCenter  subscription.Center
	DeliveryTransitions persistence.ClientStateTransitionStore
	NodeController      cluster.NodeController
	PublishRoute        PublishRouteHandler
}

// InProcessClient 是 Client 边界的进程内实现。
// 它不保存单连接状态；broker、ClientID 和 OwnerToken 均由请求携带，CONNECT 则必须通过
// StateTransitionCenter 的单条日志命令取得逻辑 session 状态。
type InProcessClient struct {
	sessionCenter      session.Center
	transitionCenter   session.StateTransitionCenter
	subscriptionCenter subscription.Center
	transitionAppliers []ClientStateTransitionApplier
	nodeController     cluster.NodeController
	publishRoute       PublishRouteHandler
}

// NewInProcessClient 校验依赖并构造进程内状态路由。
// SessionCenter 必须同时实现 StateTransitionCenter，防止接入路径退回分步 session/owner 更新。
func NewInProcessClient(deps InProcessDependencies) (*InProcessClient, error) {
	if deps.SessionCenter == nil {
		return nil, errors.New("session center is nil")
	}
	transitionCenter, ok := deps.SessionCenter.(session.StateTransitionCenter)
	if !ok {
		return nil, fmt.Errorf("session center %T does not support state transitions", deps.SessionCenter)
	}
	if deps.SubscriptionCenter == nil {
		return nil, errors.New("subscription center is nil")
	}
	if deps.PublishRoute == nil {
		return nil, errors.New("publish route handler is nil")
	}
	transitionAppliers := []ClientStateTransitionApplier{
		subscriptionTransitionApplier{center: deps.SubscriptionCenter},
	}
	if q, ok := deps.DeliveryTransitions.(persistence.DeferredDeliveryQueue); ok {
		q.SetDeliverySessionReader(deps.SessionCenter)
	}
	if deps.DeliveryTransitions != nil {
		transitionAppliers = append(transitionAppliers, deliveryTransitionApplier{store: deps.DeliveryTransitions})
	}
	return &InProcessClient{
		sessionCenter:      deps.SessionCenter,
		transitionCenter:   transitionCenter,
		subscriptionCenter: deps.SubscriptionCenter,
		transitionAppliers: transitionAppliers,
		nodeController:     deps.NodeController,
		publishRoute:       deps.PublishRoute,
	}, nil
}

// AcquireSession 原子打开或替换逻辑 session，并让当前 broker 接管 owner。
//
// session payload、StateEpoch、OwnerToken 和 pending TransitionID 通过 Session Center 的同一条
// Raft/WAL 命令提交。StateEpoch 表示逻辑 MQTT session，而不是网络连接；普通重连只更新 owner。
// CONNECT 必须等待 subscription projection 成功应用同一份 transition，确保订阅
// StateEpoch fence 指向当前逻辑 session。普通 client delivery queue 在 Scylla cluster
// 模式下只作为弱一致 backlog；cleanup/fence 更新是 best-effort，不阻塞 CONNECT。
func (c *InProcessClient) AcquireSession(
	ctx context.Context,
	req AcquireSessionRequest,
) (*AcquireSessionResponse, error) {
	if err := validateAcquireSessionRequest(req); err != nil {
		return nil, err
	}
	if req.NowUnixNano <= 0 {
		req.NowUnixNano = time.Now().UnixNano()
	}
	atomicResponse, err := c.transitionCenter.AcquireSessionStateForConnect(
		ctx,
		&proto_session.AcquireSessionStateForConnectRequest{
			ClientID:              req.ClientID,
			WillMessage:           req.WillMessage,
			SessionExpiryInterval: req.SessionExpiryInterval,
			NowUnixNano:           req.NowUnixNano,
			CleanStart:            req.CleanStart,
			Owner: &proto_session.SessionOwner{
				ClientID:   req.ClientID,
				NodeID:     req.BrokerNodeID,
				OwnerToken: req.OwnerToken,
				Online:     true,
			},
		},
	)
	if err != nil {
		return nil, err
	}
	openResponse := &proto_session.OpenSessionForConnectResponse{
		OldSession:       atomicResponse.GetOldSession(),
		OldSessionExists: atomicResponse.GetOldSessionExists(),
		Session:          atomicResponse.GetSession(),
	}
	takeoverResponse := &proto_session.TakeOverSessionOwnerResponse{
		PreviousOwner:       atomicResponse.GetPreviousOwner(),
		PreviousOwnerExists: atomicResponse.GetPreviousOwnerExists(),
		Owner:               atomicResponse.GetOwner(),
	}
	acquired := &AcquireSessionResponse{
		OpenSession:   openResponse,
		Takeover:      takeoverResponse,
		StateEpoch:    atomicResponse.GetSession().GetStateEpoch(),
		Transition:    atomicResponse.GetTransition(),
		OwnerAcquired: true,
	}
	if acquired.Transition != nil {
		if err := c.applyClientStateTransition(ctx, acquired); err != nil {
			return nil, err
		}
	}
	return acquired, nil
}

func (c *InProcessClient) applyClientStateTransition(ctx context.Context, acquired *AcquireSessionResponse) error {
	transition := acquired.Transition
	if len(c.transitionAppliers) == 0 {
		return errors.New("client state transition appliers are not configured")
	}
	for _, applier := range c.transitionAppliers {
		if applier == nil {
			return errors.New("client state transition applier is nil")
		}
		if err := applier.ApplyClientStateTransition(ctx, acquired); err != nil {
			logger.Logger.Error().
				Err(err).
				Str("client", transition.GetClientID()).
				Uint64("state_epoch", transition.GetToEpoch()).
				Msg("client state transition propagation failed")
			return err
		}
	}
	return nil
}

type subscriptionTransitionApplier struct {
	center subscription.Center
}

func (a subscriptionTransitionApplier) ApplyClientStateTransition(
	ctx context.Context,
	acquired *AcquireSessionResponse,
) error {
	if a.center == nil {
		return errors.New("subscription center is nil")
	}
	resp, err := a.center.ApplyClientStateTransition(
		ctx,
		&proto_topic.ApplyClientStateTransitionRequest{
			Transition:         acquired.Transition,
			ExpireOnDisconnect: acquired.OpenSession.GetSession().GetSessionExpiryInterval() == 0,
		},
	)
	if err != nil {
		return fmt.Errorf("apply client state transition to subscription: %w", err)
	}
	if resp == nil {
		return errors.New("apply client state transition to subscription: nil response")
	}
	switch resp.GetStatus() {
	case proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED,
		proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_ALREADY_APPLIED:
		return nil
	default:
		return fmt.Errorf("apply client state transition to subscription: status %s", resp.GetStatus())
	}
}

type deliveryTransitionApplier struct {
	store persistence.ClientStateTransitionStore
}

func (a deliveryTransitionApplier) ApplyClientStateTransition(
	ctx context.Context,
	acquired *AcquireSessionResponse,
) error {
	if a.store == nil {
		return errors.New("delivery transition store is nil")
	}
	if q, ok := a.store.(persistence.DeferredDeliveryQueue); ok && acquired.FreshTemporaryActivation() {
		empty, err := q.CanDeferQueue(ctx, acquired.Transition.GetClientID())
		if err != nil {
			return fmt.Errorf("check delivery queue: %w", err)
		}
		if empty {
			return nil
		}
	}
	status, err := a.store.ApplyClientStateTransition(ctx, acquired.Transition)
	if err != nil {
		return fmt.Errorf("apply delivery transition: %w", err)
	}
	if status != persistence.ClientStateTransitionApplied && status != persistence.ClientStateTransitionAlreadyApplied {
		return fmt.Errorf("delivery transition not applied: %v", status)
	}
	return nil
}

// SaveOfflineState persists the client's state when it disconnects: unfinished
// messages, the outgoing replay cursor, will cleanup and the session expiry.
// The owner token is validated first so a stale owner cannot overwrite the
// state of a session that has already been taken over elsewhere.
func (c *InProcessClient) SaveOfflineState(ctx context.Context, req SaveOfflineStateRequest) error {
	if err := validateClientOwnerRequest(req.ClientID, req.OwnerToken, req.BrokerNodeID); err != nil {
		return err
	}
	return c.sessionCenter.SaveOfflineState(ctx, &proto_session.SaveOfflineStateRequest{
		ClientID:              req.ClientID,
		UnfinishedMessages:    req.UnfinishedMessages,
		OutgoingReplayCursor:  req.OutgoingReplayCursor,
		ClearWill:             req.ClearWill,
		SessionExpiryInterval: req.SessionExpiryInterval,
		NowUnixNano:           req.NowUnixNano,
		OwnerToken:            req.OwnerToken,
	})
}

// Subscribe 在同一条状态机命令中按包内顺序提交，并保留重复过滤器各自的结果。
func (c *InProcessClient) Subscribe(ctx context.Context, req SubscribeRequest) (*SubscribeResponse, error) {
	if err := validateClientOwnerRequest(req.ClientID, req.OwnerToken, req.BrokerNodeID); err != nil {
		return nil, err
	}
	if req.Subscribe == nil {
		return nil, errors.New("subscribe packet is nil")
	}
	if req.StateEpoch == 0 {
		return nil, errors.New("state epoch is required")
	}
	subscribePacket := subscribeWithQoSCap(req.Subscribe, req.MaxQoS)
	resp, err := c.subscriptionCenter.CreateSub(ctx, subscription.NewProtoSubRequest(subscribePacket, req.ClientID, req.OwnerToken, req.StateEpoch))
	if err != nil {
		return nil, err
	}
	n := len(subscribePacket.Subscriptions)
	out := &SubscribeResponse{GrantedQoS: make([]int32, n), Created: make([]bool, n)}
	results := resp.GetResults()
	for j, sub := range subscribePacket.Subscriptions {
		out.GrantedQoS[j] = -1
		if len(results) == n && results[j] != nil {
			out.GrantedQoS[j] = results[j].GrantedQoS
			out.Created[j] = results[j].Created
		} else if len(results) == 0 {
			// 旧节点只返回主题映射，无法证明首次创建。保留授权结果，禁止猜测 RH=1。
			if qos, ok := resp.GetTopics()[sub.Topic]; ok {
				out.GrantedQoS[j] = qos
			}
		}
	}
	return out, nil
}

// DeleteClientSubscriptions removes all subscriptions for the owner-held
// client. The owner token guards against a delayed request from an old owner
// deleting the new owner's subscriptions.
func (c *InProcessClient) DeleteClientSubscriptions(
	ctx context.Context,
	req DeleteClientSubscriptionsRequest,
) error {
	if err := validateClientOwnerRequest(req.ClientID, req.OwnerToken, req.BrokerNodeID); err != nil {
		return err
	}
	if req.StateEpoch == 0 {
		return errors.New("state epoch is required")
	}
	_, err := c.subscriptionCenter.DeleteClient(ctx, &proto_topic.DeleteClientRequest{
		ClientID:   req.ClientID,
		OwnerToken: req.OwnerToken,
		StateEpoch: req.StateEpoch,
	})
	return err
}

// ListClientSubscriptions returns the subscriptions currently stored for the
// client. It is a read-only query, so it requires only the client id and the
// broker node id and does not check the owner token. A missing result is
// normalized to an empty map rather than nil.
func (c *InProcessClient) ListClientSubscriptions(
	ctx context.Context,
	req ListClientSubscriptionsRequest,
) (*ListClientSubscriptionsResponse, error) {
	if req.ClientID == "" {
		return nil, errors.New("client id is required")
	}
	if req.BrokerNodeID == 0 {
		return nil, errors.New("broker node id is required")
	}
	if req.StateEpoch == 0 {
		return nil, errors.New("state epoch is required")
	}
	resp, err := c.subscriptionCenter.GetClientSubscriptions(
		ctx,
		&proto_topic.GetClientSubscriptionsRequest{
			ClientID:   req.ClientID,
			StateEpoch: req.StateEpoch,
		},
	)
	if err != nil {
		return nil, err
	}
	if resp == nil || resp.GetTopics() == nil {
		return &ListClientSubscriptionsResponse{Topics: map[string]*proto_topic.SubOption{}}, nil
	}
	return &ListClientSubscriptionsResponse{Topics: resp.GetTopics()}, nil
}

// RoutePublish forwards a message published by the owner-held client to the
// injected PublishRouteHandler after validating owner identity and payload.
func (c *InProcessClient) RoutePublish(ctx context.Context, req RoutePublishRequest) error {
	if err := validateRoutePublishRequest(req); err != nil {
		return err
	}
	return c.publishRoute(ctx, req)
}

// HasMatchingSubscribers reports whether the given topic has any matching
// subscriber (direct plans or shared-group tasks). It is used to decide
// retained-message and will-message delivery without owner-token checks since
// it only reads routing state.
func (c *InProcessClient) HasMatchingSubscribers(
	ctx context.Context,
	req HasMatchingSubscribersRequest,
) (bool, error) {
	if req.ClientID == "" {
		return false, errors.New("client id is required")
	}
	if req.BrokerNodeID == 0 {
		return false, errors.New("broker node id is required")
	}
	if req.Topic == "" {
		return false, errors.New("topic is required")
	}
	router := delivery.NewSubCenterRouter(c.subscriptionCenter)
	resp, err := router.Route(ctx, &packets.Publish{Topic: req.Topic}, req.ClientID)
	if err != nil {
		return false, err
	}
	return resp != nil && (len(resp.Plans) > 0 || len(resp.ShareGroupTasks) > 0), nil
}

// ClosePreviousOwner asks the node that previously owned the session to close
// its stale connection, completing the takeover started by AcquireSession.
// It delegates to the cluster NodeController, addressing the previous owner by
// its node id, client id and owner token, and requires the controller to be
// configured (it is not on single-node deployments).
func (c *InProcessClient) ClosePreviousOwner(ctx context.Context, req ClosePreviousOwnerRequest) error {
	if req.ClientID == "" {
		return errors.New("client id is required")
	}
	if req.BrokerNodeID == 0 {
		return errors.New("broker node id is required")
	}
	if req.PreviousOwner == nil {
		return errors.New("previous owner is required")
	}
	if req.PreviousOwner.GetClientID() == "" {
		return errors.New("previous owner client id is required")
	}
	if req.PreviousOwner.GetOwnerToken() == "" {
		return errors.New("previous owner token is required")
	}
	if c.nodeController == nil {
		return errors.New("node controller is nil")
	}
	return c.nodeController.RequestCloseClient(
		ctx,
		req.PreviousOwner.GetNodeID(),
		req.PreviousOwner.GetClientID(),
		req.PreviousOwner.GetOwnerToken(),
	)
}

// validateAcquireSessionRequest checks owner identity plus the timestamp that
// session state stamping relies on.
func validateAcquireSessionRequest(req AcquireSessionRequest) error {
	if err := validateClientOwnerRequest(req.ClientID, req.OwnerToken, req.BrokerNodeID); err != nil {
		return err
	}
	if req.NowUnixNano <= 0 {
		return errors.New("now unix nano is required")
	}
	return nil
}

// validateRoutePublishRequest checks owner identity and that a publish packet
// is actually present.
func validateRoutePublishRequest(req RoutePublishRequest) error {
	if err := validateClientOwnerRequest(req.ClientID, req.OwnerToken, req.BrokerNodeID); err != nil {
		return err
	}
	if req.Message == nil {
		return errors.New("publish message is nil")
	}
	if req.Message.Publish == nil {
		return errors.New("publish packet is nil")
	}
	return nil
}

// validateClientOwnerRequest enforces the common ownership preconditions for
// write operations: a client id, a fencing owner token, and the calling broker
// node id must all be present.
func validateClientOwnerRequest(clientID string, ownerToken string, brokerNodeID uint64) error {
	if clientID == "" {
		return errors.New("client id is required")
	}
	if ownerToken == "" {
		return errors.New("owner token is required")
	}
	if brokerNodeID == 0 {
		return errors.New("broker node id is required")
	}
	return nil
}

// subscribeWithQoSCap returns a copy of the SUBSCRIBE packet with each
// requested QoS clamped to maxQoS. The original packet is left untouched; when
// maxQoS is out of the valid 0..2 range the packet is returned as-is.
func subscribeWithQoSCap(subscribe *packets.Subscribe, maxQoS int) *packets.Subscribe {
	if subscribe == nil {
		return nil
	}
	if maxQoS < 0 || maxQoS > 2 {
		return subscribe
	}
	cloned := *subscribe
	cloned.Subscriptions = make([]packets.SubOptions, len(subscribe.Subscriptions))
	copy(cloned.Subscriptions, subscribe.Subscriptions)
	for idx := range cloned.Subscriptions {
		if int(cloned.Subscriptions[idx].QoS) > maxQoS {
			cloned.Subscriptions[idx].QoS = byte(maxQoS)
		}
	}
	return &cloned
}

// NewRoutePublishHandler adapts a plain function into a PublishRouteHandler,
// rejecting a nil function so the dependency is validated at wiring time.
func NewRoutePublishHandler(handler func(context.Context, RoutePublishRequest) error) (PublishRouteHandler, error) {
	if handler == nil {
		return nil, fmt.Errorf("publish route handler is nil")
	}
	return PublishRouteHandler(handler), nil
}

// Compile-time assertion that *InProcessClient satisfies the Client interface.
var _ Client = (*InProcessClient)(nil)
