package staterouter

import (
	"context"

	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/BAN1ce/skyTree/proto/proto_topic"
)

// Client 是 broker 面向会话、订阅和发布路由的统一状态边界。
//
// 所有会修改状态的请求都显式携带 broker 身份和 owner token，以便底层中心执行 fencing。
type Client interface {
	// AcquireSession 打开或恢复客户端会话，并让当前 broker 获取该会话的 owner 权限。
	// 这里的 Acquire 表示取得会话所有权，可能包含 clean start 状态重置、旧 owner 接管，
	// 以及给订阅中心更新 epoch/token fence 的 best-effort 派生状态通知。
	AcquireSession(ctx context.Context, req AcquireSessionRequest) (*AcquireSessionResponse, error)
	// SaveOfflineState 保存客户端断开连接时的离线状态，例如未完成消息、重放游标和遗嘱清理状态。
	SaveOfflineState(ctx context.Context, req SaveOfflineStateRequest) error
	// Subscribe 为当前 owner 持有的客户端保存订阅关系，并返回最终授予的 QoS。
	Subscribe(ctx context.Context, req SubscribeRequest) (*SubscribeResponse, error)
	// DeleteClientSubscriptions 删除当前 owner 持有客户端的全部订阅关系。
	DeleteClientSubscriptions(ctx context.Context, req DeleteClientSubscriptionsRequest) error
	// ListClientSubscriptions 查询客户端当前保存的订阅关系。
	ListClientSubscriptions(ctx context.Context, req ListClientSubscriptionsRequest) (*ListClientSubscriptionsResponse, error)
	// RoutePublish 根据订阅关系路由客户端发布的消息。
	RoutePublish(ctx context.Context, req RoutePublishRequest) error
	// HasMatchingSubscribers 判断指定主题是否存在可匹配的订阅者。
	HasMatchingSubscribers(ctx context.Context, req HasMatchingSubscribersRequest) (bool, error)
	// ClosePreviousOwner 通知并关闭被当前 broker 接管的旧 owner 连接。
	ClosePreviousOwner(ctx context.Context, req ClosePreviousOwnerRequest) error
}

// AcquireSessionRequest 描述 CONNECT 阶段获取 session owner 所需的全部上下文。
//
// OwnerToken 是本次连接的 fencing token，后续订阅写入、离线状态保存和发布路由都要携带它。
type AcquireSessionRequest struct {
	BrokerNodeID          uint64
	BrokerInstanceID      string
	ClientID              string
	OwnerToken            string
	WillMessage           *proto_session.WillMessage
	SessionExpiryInterval uint32
	CleanStart            bool
	NowUnixNano           int64
}

// AcquireSessionResponse 返回打开的 session 以及被接管的旧 owner 信息。
type AcquireSessionResponse struct {
	OpenSession   *proto_session.OpenSessionForConnectResponse
	Takeover      *proto_session.TakeOverSessionOwnerResponse
	StateEpoch    uint64
	Transition    *proto_session.ClientStateTransition
	OwnerAcquired bool
}

// 只有会话中心明确返回首次激活且没有旧 owner 才能跳过二次清理。
// Clean Start 本身不能证明没有历史会话。
func (r *AcquireSessionResponse) FreshTemporaryActivation() bool {
	open, takeover, tr := r.OpenSession, r.Takeover, r.Transition
	session := open.GetSession()
	return r.OwnerAcquired && session != nil && session.GetSessionExpiryInterval() == 0 &&
		!open.GetOldSessionExists() && open.GetOldSession() == nil &&
		takeover.GetOwner() != nil && !takeover.GetPreviousOwnerExists() && takeover.GetPreviousOwner() == nil &&
		tr != nil && tr.GetKind() == proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE &&
		tr.GetFromEpoch() == 0 && tr.GetToEpoch() != 0 && tr.GetToEpoch() == session.GetStateEpoch() &&
		tr.GetClientID() == session.GetClientID() && tr.GetOwnerToken() == takeover.GetOwner().GetOwnerToken()
}

// SaveOfflineStateRequest 描述连接关闭时需要保存的离线状态。
//
// 底层会用 OwnerToken 拒绝旧连接在被接管后写入陈旧进度。
type SaveOfflineStateRequest struct {
	BrokerNodeID          uint64
	BrokerInstanceID      string
	ClientID              string
	OwnerToken            string
	UnfinishedMessages    []*proto_session.UnfinishedMessage
	OutgoingReplayCursor  *proto_session.OutgoingReplayCursor
	ClearWill             bool
	SessionExpiryInterval uint32
	NowUnixNano           int64
}

// SubscribeRequest 描述当前 owner 发起的订阅写入。
type SubscribeRequest struct {
	BrokerNodeID     uint64
	BrokerInstanceID string
	ClientID         string
	OwnerToken       string
	// StateEpoch 标识本次写入所属的逻辑 MQTT session，而不是网络连接。
	StateEpoch uint64
	Subscribe  *packets.Subscribe
	MaxQoS     int
}

// SubscribeResponse 返回服务端最终授予的 QoS 列表。
type SubscribeResponse struct {
	GrantedQoS []int32
	Created    []bool // 逐项标记首次创建。旧响应未提供时不能视为新订阅。
}

// DeleteClientSubscriptionsRequest 描述删除当前 owner 全部订阅的请求。
type DeleteClientSubscriptionsRequest struct {
	BrokerNodeID     uint64
	BrokerInstanceID string
	ClientID         string
	OwnerToken       string
	// StateEpoch 标识要删除订阅所属的逻辑 MQTT session。
	StateEpoch uint64
}

// ListClientSubscriptionsRequest 描述读取某个 client 当前订阅的请求。
type ListClientSubscriptionsRequest struct {
	BrokerNodeID     uint64
	BrokerInstanceID string
	ClientID         string
	// StateEpoch 限定只读取当前连接所绑定逻辑 session 的订阅。
	StateEpoch uint64
}

// ListClientSubscriptionsResponse 返回 client 当前保存的订阅选项。
type ListClientSubscriptionsResponse struct {
	Topics map[string]*proto_topic.SubOption
}

// RoutePublishRequest 描述当前 owner 发起的发布路由请求。
//
// OwnerToken 用于在订阅中心侧阻止旧连接继续按过期订阅状态发布。
type RoutePublishRequest struct {
	BrokerNodeID     uint64
	BrokerInstanceID string
	ClientID         string
	OwnerToken       string
	Message          *brokerpublish.Message
}

// HasMatchingSubscribersRequest 用于在发送 PUBACK reason code 前快速判断主题是否有匹配订阅者。
type HasMatchingSubscribersRequest struct {
	BrokerNodeID     uint64
	BrokerInstanceID string
	ClientID         string
	Topic            string
}

// ClosePreviousOwnerRequest 描述跨节点关闭旧 session owner 的请求。
type ClosePreviousOwnerRequest struct {
	BrokerNodeID     uint64
	BrokerInstanceID string
	ClientID         string
	PreviousOwner    *proto_session.SessionOwner
}
