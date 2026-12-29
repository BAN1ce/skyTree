package delivery

import (
	"context"
	"time"

	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/google/uuid"
)

// ClientPlan 描述一条发布消息应如何投递给单个客户端。
//
// 普通订阅路径由 router 直接生成该计划；共享订阅路径在任务被分配给具体成员后也复用该结构。
// 单目标小消息可随计划持久化，其他消息由 MessageID 引用。
type ClientPlan struct {
	InlinePayload []byte `json:",omitempty"`
	ClientID      string
	// StateEpoch 标识路由计划生成时目标 client 的逻辑 MQTT session。
	StateEpoch          uint64
	DeliveryQoS         int
	SubscriptionIDsJSON string
	// WinnerNoLocal/WinnerRAP are derived from the "winner" subscription among all matches for this client.
	WinnerNoLocal bool
	WinnerRAP     bool

	// Shared subscription metadata is set only for tasks assigned from a share group.
	ShareGroup   string
	SharedTaskID uuid.UUID
}

// RouteResult 是一次 PUBLISH 路由后的完整结果。
//
// Plans 面向普通客户端投递，ShareGroupTasks 面向共享订阅队列，core 会分别写入不同存储路径。
type RouteResult struct {
	Plans           []ClientPlan
	ShareGroupTasks []ShareGroupTask
}

// ShareGroupTask 描述一个尚未分配给具体客户端的共享订阅投递任务。
//
// 它以 share group 和 topic filter 为粒度进入共享订阅队列，后续由 consumer 选择在线成员。
type ShareGroupTask struct {
	ShareGroup      string
	TopicFilter     string
	DeliveryQoS     int
	PublishQoS      int
	PublisherClient string
	SubscriptionIDs string // JSON array string
	WinnerNoLocal   bool
	WinnerRAP       bool
}

// Router 将 PUBLISH 与订阅中心匹配结果转换为投递计划。
//
// Router 不落库、不唤醒客户端，只回答“哪些客户端或共享组应该收到这条消息”。
type Router interface {
	Route(ctx context.Context, publish *packets.Publish, publisherClientID string) (*RouteResult, error)
}

// TaskStore 保存发布消息体和面向客户端的投递任务。
//
// 该接口位于发布编排路径上，必须保证同一 messageID 可被多个 client task 引用。
type TaskStore interface {
	// SavePublishMessage 持久保存一份可由多个 client task 引用的发布消息体。
	SavePublishMessage(
		ctx context.Context,
		ts time.Time,
		publisherClientID string,
		publish *packets.Publish,
		messageID uuid.UUID,
	) (uuid.UUID, error)
	// AppendClientTask 按计划中的 StateEpoch 原子入队并返回明确状态。
	AppendClientTask(
		ctx context.Context,
		ts time.Time,
		clientID string,
		messageID uuid.UUID,
		plan ClientPlan,
	) (taskID uuid.UUID, status store.DeliveryAppendStatus, err error)
}

// CursorStore 管理客户端投递游标和消息体读取。
//
// delivery runner 通过该接口按 cursor 顺序读取任务，并在 QoS 语义允许时推进持久游标。
type CursorStore interface {
	// ReadCursor 读取 expectedStateEpoch 对应的 cursor，stale 时返回 persistence.ErrDeliveryStateStale。
	ReadCursor(ctx context.Context, request store.DeliveryCursorReadRequest) (*store.DeliveryCursor, error)
	// AdvanceCursor 仅使用 cursor.StateEpoch 作为唯一 fence，stale 时返回 persistence.ErrDeliveryStateStale。
	AdvanceCursor(ctx context.Context, cursor store.DeliveryCursor) error
	// ReadTasks 读取 expectedStateEpoch 中 cursor 之后的 task，stale 时返回 persistence.ErrDeliveryStateStale。
	ReadTasks(
		ctx context.Context,
		request store.DeliveryReadRequest,
	) ([]*store.DeliveryTask, error)
	// LoadMessagePayload 按 MessageID 读取 task 共享引用的序列化消息体。
	LoadMessagePayload(ctx context.Context, messageID uuid.UUID) ([]byte, error)
}

// ClientStateDeleter 删除某个客户端关联的投递状态。
//
// 通常在 session 过期或 clean start 清理时由上层编排调用。
type ClientStateDeleter interface {
	DeleteClientState(ctx context.Context, clientID string) error
}

// SharedClientTaskDeleter 删除某个客户端从指定共享组分配来的投递任务。
//
// 共享订阅回滚后需要清理这些陈旧任务，避免 client runner 继续投递已经回到 pending 的共享任务。
type SharedClientTaskDeleter interface {
	DeleteClientSharedTasks(ctx context.Context, clientID string, shareGroup string) error
}

// SchemaEnsurer is an optional interface for stores that can ensure required schema/tables.
// App can call this once at startup for fail-fast behavior.
type SchemaEnsurer interface {
	EnsureSchema(ctx context.Context) error
}
