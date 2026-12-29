package persistence

import (
	"context"
	"errors"
	"time"

	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/google/uuid"
)

var ErrMessagePayloadNotFound = errors.Join(ErrNotFound, errors.New("message payload not found"))

// ErrDeliveryStateStale 表示 delivery 操作携带的 StateEpoch 已不再对应当前逻辑 MQTT session。
var ErrDeliveryStateStale = errors.New("delivery state epoch is stale")

// MessagePayloadRecord is the serialized MQTT message stored once per publish.
type MessagePayloadRecord struct {
	CreatedAt         time.Time
	MessageID         uuid.UUID
	PublishTopic      string
	PublisherClientID string
	Payload           []byte
}

// MessagePayloadStore stores and loads serialized message payload bytes by messageID.
type MessagePayloadStore interface {
	SaveMessagePayload(ctx context.Context, record MessagePayloadRecord) error
	LoadMessagePayload(ctx context.Context, messageID uuid.UUID) ([]byte, error)
}

// DeliveryAppendStatus 表示 client delivery task 入队的明确结果。
//
// 两种后端均按会话版本校验，以稳定的 TaskID 识别重试。
type DeliveryAppendStatus uint8

const (
	// DeliveryAppendUnknown 表示尚未获得可执行业务决策的入队结果，零值不得视为成功。
	DeliveryAppendUnknown DeliveryAppendStatus = iota
	// DeliveryAppendInserted 表示 task row 已写入。
	DeliveryAppendInserted
	// DeliveryAppendDuplicate 表示后端确认当前会话已存在相同 TaskID。
	DeliveryAppendDuplicate
	// DeliveryAppendStale 表示后端确认目标逻辑 session 已退休或被替换。
	DeliveryAppendStale
)

// ClientStateTransitionApplyStatus 表示派生存储应用 durable transition 的明确结果。
type ClientStateTransitionApplyStatus uint8

const (
	// ClientStateTransitionUnknown 表示尚未获得可执行的 transition apply 结果，零值不得视为成功。
	ClientStateTransitionUnknown ClientStateTransitionApplyStatus = iota
	// ClientStateTransitionApplied 表示本次调用首次应用了 transition。
	ClientStateTransitionApplied
	// ClientStateTransitionAlreadyApplied 表示相同 TransitionID 之前已经成功应用。
	ClientStateTransitionAlreadyApplied
	// ClientStateTransitionStale 表示 transition 已被更新的逻辑 session 状态覆盖。
	ClientStateTransitionStale
)

// DeliveryReadRequest 描述在一个 StateEpoch fence 内分页读取 delivery task 的参数。
type DeliveryReadRequest struct {
	AfterSeq int64 // 只读取该会话中更大的入队序号
	// ClientID 标识目标 client queue 分区。
	ClientID string
	// ExpectedStateEpoch 标识调用方绑定的逻辑 MQTT session，失效时返回 ErrDeliveryStateStale。
	ExpectedStateEpoch uint64
	// 时间和任务标识仅用于诊断。
	AfterTS time.Time
	// AfterTaskID 在时间戳相同时提供稳定排序位置。
	AfterTaskID uuid.UUID
	// Limit 限制本次返回的 task 数量。
	Limit int
}

// DeliveryCursorReadRequest 描述读取逻辑 session cursor 所需的 client fence。
type DeliveryCursorReadRequest struct {
	// ClientID 标识目标 client queue 分区。
	ClientID string
	// ExpectedStateEpoch 标识调用方绑定的逻辑 MQTT session，失效时返回 ErrDeliveryStateStale。
	ExpectedStateEpoch uint64
}

// ClientStateTransitionStore 定义派生存储应用 session transition 的统一幂等契约。
//
// TransitionID 是跨存储故障恢复的幂等键；强一致实现必须保证 stale transition 不会
// 清理新 session 数据。弱一致实现可以把 transition 作为 best-effort cleanup。
type ClientStateTransitionStore interface {
	// ApplyClientStateTransition 幂等应用 session center 产生的 durable transition。
	ApplyClientStateTransition(
		ctx context.Context,
		transition *proto_session.ClientStateTransition,
	) (ClientStateTransitionApplyStatus, error)
}

// DeliverySessionReader 用于跨节点首写时核对当前有效会话。
type DeliverySessionReader interface {
	GetSession(context.Context, *proto_session.ReadSessionRequest) (*proto_session.ReadSessionResponse, error)
}

// DeferredDeliveryQueue 仅在装配时绑定会话中心。已有队列仍要同步执行版本切换。
type DeferredDeliveryQueue interface {
	SetDeliverySessionReader(DeliverySessionReader)
	CanDeferQueue(context.Context, string) (bool, error)
}

// DeliveryQueueStore 保存并读取 client delivery task 和 cursor。
//
// StateEpoch 表示逻辑 MQTT session 而非网络连接。read/advance 的 expectedStateEpoch
// fence 保证 runner 只读取或推进自己绑定 epoch 的 cursor；active session 生命周期由
// session center 判定。
type DeliveryQueueStore interface {
	// EnsureDeliverySchema creates required tables/structures if missing.
	EnsureDeliverySchema(ctx context.Context) error

	// AppendDeliveryTask 为单个 client 追加 delivery task，并分类返回插入、重复或 stale。
	AppendDeliveryTask(ctx context.Context, task DeliveryTask) (DeliveryAppendStatus, error)

	// ReadDeliveryTasks 按会话内递增的 Seq 读取，旧版本返回 ErrDeliveryStateStale。
	ReadDeliveryTasks(
		ctx context.Context,
		request DeliveryReadRequest,
	) ([]*DeliveryTask, error)

	// AdvanceDeliveryCursor 仅推进 cursor.StateEpoch 对应的 cursor。
	AdvanceDeliveryCursor(
		ctx context.Context,
		cursor DeliveryCursor,
	) (advanced bool, err error)
	// ReadDeliveryCursor 仅返回 expectedStateEpoch 对应的 cursor；其它 epoch 的 cursor 对
	// 调用方不可见。
	ReadDeliveryCursor(ctx context.Context, request DeliveryCursorReadRequest) (*DeliveryCursor, error)

	// ResetClientDeliveryState clears or logically resets delivery tasks and cursor state owned by a client.
	ResetClientDeliveryState(ctx context.Context, clientID string) error
}

// DeliveryBacklogSummary aggregates queue backlog size and active-client footprint.
type DeliveryBacklogSummary struct {
	PendingTasks  int64
	ActiveClients int64
}

// DeliveryBacklogSummaryStore is an optional capability for queue-level summary stats.
type DeliveryBacklogSummaryStore interface {
	DeliveryBacklogSummary(ctx context.Context) (DeliveryBacklogSummary, error)
}

// ClientDeliveryStore is the combined store interface for the client-centric delivery pipeline.
// It composes payload, queue metadata and optional transition cleanup capability. State router
// treats delivery transitions as best-effort; session center remains the lifecycle truth source.
type ClientDeliveryStore interface {
	MessagePayloadStore
	DeliveryQueueStore
	ClientStateTransitionStore
}

// DeliveryTask 表示 client delivery queue 中的通用 task 行。
type DeliveryTask struct {
	// InlinePayload holds the serialized message for a single destination. Older tasks use MessageID.
	InlinePayload []byte        `json:",omitempty"`
	Retention     time.Duration // 正文保留时长，0 表示不过期
	Seq           int64         // 存储在入队事务内分配，首条为 1
	// TS 仅用于统计和过期判断。
	TS time.Time
	// TaskID is the unique identity of this delivery-task row (task plane identity).
	// Multiple tasks can point to the same MessageID when one publish fans out to multiple clients.
	TaskID uuid.UUID
	// ClientID is the target receiver client of this task.
	ClientID string
	// MessageID is the logical identity of the publish payload (message plane identity).
	// It is used for payload lookup. Some backends may also use it for per-client dedupe.
	MessageID uuid.UUID
	// Generation is the client delivery-state generation used by cursor advance and state reset semantics.
	Generation int64
	// StateEpoch 标识 task 所属的逻辑 MQTT session；它不随普通网络重连变化。
	StateEpoch uint64
	// DeliveryQoS is the effective QoS selected for this client delivery.
	DeliveryQoS int
	// SubscriptionIDs are MQTT5 subscription identifiers matched for this client.
	SubscriptionIDs []int32
	// NoLocal/RetainAsPublished are derived from the winning subscription among all matches for this client.
	NoLocal           bool
	RetainAsPublished bool

	// Shared subscription metadata is present only when the task came from a shared group.
	ShareGroup   string
	SharedTaskID uuid.UUID
}

// DeliveryCursor 表示 client delivery runner 已持久确认的读取位置。
type DeliveryCursor struct {
	AckSeq     int64 // 连续完成的最大序号
	UpdatedTS  time.Time
	ClientID   string
	Generation int64
	// StateEpoch 将 cursor 绑定到逻辑 MQTT session，阻止旧 runner 推进新 session 状态。
	StateEpoch uint64
	LastTS     time.Time
	LastTaskID uuid.UUID
}

type Serializer interface {
	Encode(publish *brokerpublish.Message) (data []byte, err error)
	Decode(rawData []byte) (*brokerpublish.Message, error)
}
