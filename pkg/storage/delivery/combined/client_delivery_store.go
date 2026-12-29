package combined

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	broker_store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/google/uuid"
)

// ClientDeliveryStore composes a DeliveryQueueStore and a MessagePayloadStore into the unified interface.
type ClientDeliveryStore struct {
	retention time.Duration
	queue     broker_store.DeliveryQueueStore
	payload   broker_store.MessagePayloadStore
	shared    broker_store.SharedSubscriptionStore
}

var _ broker_store.ClientDeliveryStore = (*ClientDeliveryStore)(nil)
var _ broker_store.CombinedSubscriptionStore = (*ClientDeliveryStore)(nil)
var _ broker_store.DeliveryBacklogSummaryStore = (*ClientDeliveryStore)(nil)
var _ broker_store.ClientStateTransitionStore = (*ClientDeliveryStore)(nil)

func NewClientDeliveryStore(queue broker_store.DeliveryQueueStore, payload broker_store.MessagePayloadStore) (*ClientDeliveryStore, error) {
	return NewClientDeliveryStoreWithRetention(queue, payload, 0)
}
func NewClientDeliveryStoreWithRetention(queue broker_store.DeliveryQueueStore, payload broker_store.MessagePayloadStore, retention time.Duration) (*ClientDeliveryStore, error) {
	if queue == nil {
		return nil, fmt.Errorf("queue store is nil")
	}
	if payload == nil {
		return nil, fmt.Errorf("payload store is nil")
	}
	shared, _ := queue.(broker_store.SharedSubscriptionStore)
	return &ClientDeliveryStore{retention: retention,
		queue:   queue,
		payload: payload,
		shared:  shared,
	}, nil
}

func (s *ClientDeliveryStore) EnsureDeliverySchema(ctx context.Context) error {
	return s.queue.EnsureDeliverySchema(ctx)
}

func (s *ClientDeliveryStore) SaveMessagePayload(ctx context.Context, record broker_store.MessagePayloadRecord) error {
	return s.payload.SaveMessagePayload(ctx, record)
}

func (s *ClientDeliveryStore) LoadMessagePayload(ctx context.Context, messageID uuid.UUID) ([]byte, error) {
	return s.payload.LoadMessagePayload(ctx, messageID)
}

// AppendDeliveryTask 透传底层 queue 的明确原子入队结果。
func (s *ClientDeliveryStore) AppendDeliveryTask(
	ctx context.Context,
	task broker_store.DeliveryTask,
) (broker_store.DeliveryAppendStatus, error) {
	task.Retention = s.retention
	return s.queue.AppendDeliveryTask(ctx, task)
}

// ReadDeliveryTasks 透传 expectedStateEpoch fence 后读取 task。
func (s *ClientDeliveryStore) ReadDeliveryTasks(
	ctx context.Context,
	request broker_store.DeliveryReadRequest,
) ([]*broker_store.DeliveryTask, error) {
	return s.queue.ReadDeliveryTasks(ctx, request)
}

// AdvanceDeliveryCursor 仅透传 cursor.StateEpoch 这一份 fence 后推进 cursor。
func (s *ClientDeliveryStore) AdvanceDeliveryCursor(
	ctx context.Context,
	cursor broker_store.DeliveryCursor,
) (bool, error) {
	return s.queue.AdvanceDeliveryCursor(ctx, cursor)
}

// ReadDeliveryCursor 透传 expectedStateEpoch fence 后读取 cursor。
func (s *ClientDeliveryStore) ReadDeliveryCursor(
	ctx context.Context,
	request broker_store.DeliveryCursorReadRequest,
) (*broker_store.DeliveryCursor, error) {
	return s.queue.ReadDeliveryCursor(ctx, request)
}

func (s *ClientDeliveryStore) ResetClientDeliveryState(ctx context.Context, clientID string) error {
	return s.queue.ResetClientDeliveryState(ctx, clientID)
}

func (s *ClientDeliveryStore) SetDeliverySessionReader(reader broker_store.DeliverySessionReader) {
	if q, ok := s.queue.(broker_store.DeferredDeliveryQueue); ok {
		q.SetDeliverySessionReader(reader)
	}
}

func (s *ClientDeliveryStore) CanDeferQueue(ctx context.Context, id string) (bool, error) {
	if q, ok := s.queue.(broker_store.DeferredDeliveryQueue); ok {
		return q.CanDeferQueue(ctx, id)
	}
	return false, nil
}

func (s *ClientDeliveryStore) ApplyClientStateTransition(
	ctx context.Context,
	transition *proto_session.ClientStateTransition,
) (broker_store.ClientStateTransitionApplyStatus, error) {
	transitionStore, ok := s.queue.(broker_store.ClientStateTransitionStore)
	if !ok {
		return broker_store.ClientStateTransitionUnknown, fmt.Errorf("delivery queue store does not support client state transitions")
	}
	return transitionStore.ApplyClientStateTransition(ctx, transition)
}

func (s *ClientDeliveryStore) DeleteClientSharedDeliveryTasks(ctx context.Context, clientID string, shareGroup string) error {
	deleter, ok := s.queue.(interface {
		DeleteClientSharedDeliveryTasks(context.Context, string, string) error
	})
	if !ok {
		return nil
	}
	return deleter.DeleteClientSharedDeliveryTasks(ctx, clientID, shareGroup)
}

func (s *ClientDeliveryStore) EnsureSchema(ctx context.Context) error {
	if s.shared == nil {
		return nil
	}
	return s.shared.EnsureSchema(ctx)
}

func (s *ClientDeliveryStore) AppendShareGroupTask(ctx context.Context, ts time.Time, task *sharedsubscription.ShareGroupTask) error {
	if s.shared == nil {
		return fmt.Errorf("shared subscription store is unavailable")
	}
	return s.shared.AppendShareGroupTask(ctx, ts, task)
}

func (s *ClientDeliveryStore) ReadShareGroupTasks(ctx context.Context, shareGroup string, lastTS time.Time, lastTaskID uuid.UUID, limit int) ([]*sharedsubscription.ShareGroupTask, error) {
	if s.shared == nil {
		return nil, fmt.Errorf("shared subscription store is unavailable")
	}
	return s.shared.ReadShareGroupTasks(ctx, shareGroup, lastTS, lastTaskID, limit)
}

func (s *ClientDeliveryStore) MarkShareGroupTaskProcessed(ctx context.Context, taskID uuid.UUID, shareGroup string) error {
	if s.shared == nil {
		return fmt.Errorf("shared subscription store is unavailable")
	}
	return s.shared.MarkShareGroupTaskProcessed(ctx, taskID, shareGroup)
}

func (s *ClientDeliveryStore) AtomicUpdateTaskStatus(
	ctx context.Context,
	taskID uuid.UUID,
	shareGroup string,
	oldStatus sharedsubscription.TaskStatus,
	newStatus sharedsubscription.TaskStatus,
) (bool, error) {
	if s.shared == nil {
		return false, fmt.Errorf("shared subscription store is unavailable")
	}
	return s.shared.AtomicUpdateTaskStatus(ctx, taskID, shareGroup, oldStatus, newStatus)
}

func (s *ClientDeliveryStore) GetUnAckedSharedSubscriptionTasks(ctx context.Context, clientID string, shareGroup string, lastTS time.Time, lastTaskID uuid.UUID) ([]*sharedsubscription.ShareGroupTask, error) {
	if s.shared == nil {
		return nil, fmt.Errorf("shared subscription store is unavailable")
	}
	return s.shared.GetUnAckedSharedSubscriptionTasks(ctx, clientID, shareGroup, lastTS, lastTaskID)
}

func (s *ClientDeliveryStore) RollbackSharedSubscriptionTask(ctx context.Context, task *sharedsubscription.ShareGroupTask) error {
	if s.shared == nil {
		return fmt.Errorf("shared subscription store is unavailable")
	}
	return s.shared.RollbackSharedSubscriptionTask(ctx, task)
}

func (s *ClientDeliveryStore) QueryProcessingTasksBefore(ctx context.Context, shareGroup string, beforeTime time.Time) ([]*sharedsubscription.ShareGroupTask, error) {
	if s.shared == nil {
		return nil, fmt.Errorf("shared subscription store is unavailable")
	}
	return s.shared.QueryProcessingTasksBefore(ctx, shareGroup, beforeTime)
}

// ClaimShareGroupTask 将唯一成员 claim 转发给 metadata store。
// Combined store 不提供旧 API 回退，底层不支持原子绑定时直接报错，避免退化为分步写入。
func (s *ClientDeliveryStore) ClaimShareGroupTask(ctx context.Context, taskID uuid.UUID, shareGroup string, assignment sharedsubscription.TaskAssignment) (*sharedsubscription.ShareGroupTask, bool, error) {
	assigned, ok := s.shared.(broker_store.AssignedSharedSubscriptionStore)
	if !ok {
		return nil, false, fmt.Errorf("shared subscription store does not support durable assignment")
	}
	return assigned.ClaimShareGroupTask(ctx, taskID, shareGroup, assignment)
}

// ReadAssignedShareGroupTasks 转发固定 assignee 的恢复读取。
func (s *ClientDeliveryStore) ReadAssignedShareGroupTasks(ctx context.Context, shareGroup string, limit int) ([]*sharedsubscription.ShareGroupTask, error) {
	assigned, ok := s.shared.(broker_store.AssignedSharedSubscriptionStore)
	if !ok {
		return nil, fmt.Errorf("shared subscription store does not support durable assignment")
	}
	return assigned.ReadAssignedShareGroupTasks(ctx, shareGroup, limit)
}

// CompleteAssignedShareGroupTask 转发带 assignee 校验的严格完成操作。
func (s *ClientDeliveryStore) CompleteAssignedShareGroupTask(ctx context.Context, taskID uuid.UUID, shareGroup, clientID string) error {
	assigned, ok := s.shared.(broker_store.AssignedSharedSubscriptionStore)
	if !ok {
		return fmt.Errorf("shared subscription store does not support durable assignment")
	}
	return assigned.CompleteAssignedShareGroupTask(ctx, taskID, shareGroup, clientID)
}

func (s *ClientDeliveryStore) ReadShareGroupCursor(ctx context.Context, shareGroup string) (*sharedsubscription.ShareGroupCursor, error) {
	if s.shared == nil {
		return nil, fmt.Errorf("shared subscription store is unavailable")
	}
	return s.shared.ReadShareGroupCursor(ctx, shareGroup)
}

func (s *ClientDeliveryStore) AppendShareGroupCursor(ctx context.Context, shareGroup string, cursor *sharedsubscription.ShareGroupCursor) error {
	if s.shared == nil {
		return fmt.Errorf("shared subscription store is unavailable")
	}
	return s.shared.AppendShareGroupCursor(ctx, shareGroup, cursor)
}

func (s *ClientDeliveryStore) QueryShareGroupTaskByMessageID(ctx context.Context, shareGroup string, messageID uuid.UUID, statuses []sharedsubscription.TaskStatus) (*sharedsubscription.ShareGroupTask, error) {
	if s.shared == nil {
		return nil, fmt.Errorf("shared subscription store is unavailable")
	}
	return s.shared.QueryShareGroupTaskByMessageID(ctx, shareGroup, messageID, statuses)
}

func (s *ClientDeliveryStore) DeliveryBacklogSummary(ctx context.Context) (broker_store.DeliveryBacklogSummary, error) {
	summaryStore, ok := s.queue.(broker_store.DeliveryBacklogSummaryStore)
	if !ok {
		return broker_store.DeliveryBacklogSummary{}, fmt.Errorf("%w: queue store does not support backlog summary", broker_store.ErrUnsupported)
	}
	return summaryStore.DeliveryBacklogSummary(ctx)
}

func (s *ClientDeliveryStore) Close() error {
	var err error
	if closer, ok := s.queue.(io.Closer); ok {
		err = errors.Join(err, closer.Close())
	}
	if closer, ok := s.payload.(io.Closer); ok {
		err = errors.Join(err, closer.Close())
	}
	return err
}

// PlanJournal shares the metadata database with the destination queues.
func (s *ClientDeliveryStore) PlanJournal() broker_store.PlanJournal {
	journal, _ := s.queue.(broker_store.PlanJournal)
	return journal
}
