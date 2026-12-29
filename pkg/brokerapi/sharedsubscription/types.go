package sharedsubscription

import (
	"time"

	"github.com/google/uuid"
)

// TaskStatus 表示共享任务状态机中的持久化状态。
type TaskStatus string

const (
	// TaskStatusPending 表示任务尚未绑定目标成员。
	TaskStatusPending TaskStatus = "pending"
	// TaskStatusAssigned 表示任务已永久绑定目标成员和逻辑 session。
	TaskStatusAssigned TaskStatus = "assigned"
	// TaskStatusProcessing 表示旧共享投递流程正在处理任务。
	TaskStatusProcessing TaskStatus = "processing"
	// TaskStatusCompleted 表示任务已成功完成。
	TaskStatusCompleted TaskStatus = "completed"
	// TaskStatusRolledBack 表示旧共享投递流程已回滚任务。
	TaskStatusRolledBack TaskStatus = "rolled_back"
	// TaskStatusTargetSessionStale 表示 assignee 的目标逻辑 session 已失效，任务必须原子终结且不得改派。
	TaskStatusTargetSessionStale TaskStatus = "target_session_stale"
)

// TaskAssignment 描述 claim 时需要一次性持久化的最终投递方案。
// 这些字段在 assigned 后不可变，恢复入队时不得重新执行 selector 或重新计算订阅选项。
type TaskAssignment struct {
	ClientID    string
	OwnerNodeID uint64
	// StateEpoch 将 assignment 永久绑定到 selector 选中的逻辑 MQTT session。
	StateEpoch      uint64
	DeliveryQoS     int
	SubscriptionIDs string
	NoLocal         bool
	RAP             bool
}

// ApplyAssignment 将 claim 确定的不可变投递方案写入持久共享任务模型。
func (t *ShareGroupTask) ApplyAssignment(assignment TaskAssignment) {
	t.AssignedClientID = assignment.ClientID
	t.AssignedOwnerNodeID = assignment.OwnerNodeID
	t.AssignedStateEpoch = assignment.StateEpoch
	t.DeliveryQoS = assignment.DeliveryQoS
	t.SubscriptionIDs = assignment.SubscriptionIDs
	t.WinnerNoLocal = assignment.NoLocal
	t.WinnerRAP = assignment.RAP
	t.Status = TaskStatusAssigned
}

// Assignment 从 assigned 持久任务恢复原始 assignee、StateEpoch 和最终投递参数。
func (t ShareGroupTask) Assignment() (TaskAssignment, bool) {
	if t.Status != TaskStatusAssigned || t.AssignedClientID == "" {
		return TaskAssignment{}, false
	}
	return TaskAssignment{
		ClientID:        t.AssignedClientID,
		OwnerNodeID:     t.AssignedOwnerNodeID,
		StateEpoch:      t.AssignedStateEpoch,
		DeliveryQoS:     t.DeliveryQoS,
		SubscriptionIDs: t.SubscriptionIDs,
		NoLocal:         t.WinnerNoLocal,
		RAP:             t.WinnerRAP,
	}, true
}

// ShareGroupTask 表示一个共享订阅组内的持久投递任务。
// AssignedClientID 非空时，任务已经永久绑定到该成员；即使成员断线或 consumer 重启，
// 后续重试也必须继续使用同一个成员和同一组最终投递参数。
type ShareGroupTask struct {
	TaskID              uuid.UUID
	ShareGroup          string
	TopicFilter         string
	MessageID           uuid.UUID
	DeliveryQoS         int
	PublishQoS          int
	PublisherClient     string
	SubscriptionIDs     string // JSON array string
	WinnerNoLocal       bool
	WinnerRAP           bool
	Status              TaskStatus
	ProcessedByNode     uint64
	ProcessedAt         time.Time
	RollbackReason      string
	Timestamp           time.Time
	AssignedClientID    string
	AssignedOwnerNodeID uint64
	// AssignedStateEpoch 持久保存 claim 时选中的逻辑 MQTT session，恢复入队时必须原样复用。
	AssignedStateEpoch uint64
}

// ShareGroupMember represents a member in a shared subscription group
type ShareGroupMember struct {
	ShareGroup  string
	ClientID    string
	TopicFilter string
}

// ShareGroupCursor represents the consumption cursor for a shared subscription group
type ShareGroupCursor struct {
	ShareGroup          string
	LastProcessedTS     time.Time
	LastProcessedTaskID uuid.UUID
	LeaderNodeID        uint64
	LastRenewal         time.Time
}
