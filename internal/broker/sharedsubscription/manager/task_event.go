package manager

import (
	"context"
	"fmt"

	delivery_notify "github.com/BAN1ce/skyTree/internal/broker/delivery/notify"
	"github.com/google/uuid"
)

// TaskAppendedEvent 描述一个已经持久化的共享订阅任务。
//
// manager 使用该事件确保 consumer 存在并唤醒本地/远程节点重新扫描 share group。
type TaskAppendedEvent struct {
	ShareGroup  string
	TopicFilter string
	TaskID      uuid.UUID
}

// Validate 校验事件是否包含定位共享任务所需的最小字段。
func (e TaskAppendedEvent) Validate() error {
	if e.ShareGroup == "" {
		return fmt.Errorf("shareGroup is empty")
	}
	if e.TopicFilter == "" {
		return fmt.Errorf("topicFilter is empty")
	}
	if e.TaskID == uuid.Nil {
		return fmt.Errorf("taskID is empty")
	}
	return nil
}

// NotifyTaskAppended 是共享订阅任务持久化后的领域入口。
func (m *SharedSubscriptionManager) NotifyTaskAppended(ctx context.Context, event TaskAppendedEvent) error {
	if m == nil {
		return nil
	}
	if err := event.Validate(); err != nil {
		return err
	}
	if err := m.ensureConsumer(ctx, event.ShareGroup, event.TopicFilter); err != nil {
		return fmt.Errorf("ensure shared consumer: %w", err)
	}
	m.wakeConsumer(event.ShareGroup)
	if err := m.broadcastSharedWake(ctx, event); err != nil {
		return fmt.Errorf("broadcast shared wake: %w", err)
	}
	return nil
}

// HandleRemoteTaskAppended 处理其他节点广播的共享任务追加事件，并唤醒本地 consumer。
func (m *SharedSubscriptionManager) HandleRemoteTaskAppended(ctx context.Context, event TaskAppendedEvent) error {
	if m == nil {
		return nil
	}
	if err := event.Validate(); err != nil {
		return err
	}
	if err := m.ensureConsumer(ctx, event.ShareGroup, event.TopicFilter); err != nil {
		return fmt.Errorf("ensure remote shared consumer: %w", err)
	}
	m.wakeConsumer(event.ShareGroup)
	return nil
}

func (m *SharedSubscriptionManager) broadcastSharedWake(ctx context.Context, event TaskAppendedEvent) error {
	if m == nil || m.deliveryEvent == nil {
		return nil
	}
	return m.deliveryEvent.NotifySharedWake(ctx, delivery_notify.SharedWakePayload{
		ShareGroup:  event.ShareGroup,
		TopicFilter: event.TopicFilter,
		TaskID:      event.TaskID.String(),
	})
}
