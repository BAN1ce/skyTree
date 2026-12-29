package scyllastore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	brokerstore "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"
	"github.com/gocql/gocql"
	"github.com/google/uuid"
)

const sharedDeliveryReadBatchSize = 200

func (s *DeliveryQueueStore) AppendShareGroupTask(ctx context.Context, ts time.Time, task *sharedsubscription.ShareGroupTask) error {
	return s.appendAssignedShareTask(ctx, ts, task)
}

func (s *DeliveryQueueStore) ReadShareGroupTasks(ctx context.Context, shareGroup string, lastTS time.Time, lastTaskID uuid.UUID, limit int) ([]*sharedsubscription.ShareGroupTask, error) {
	return s.readAssignedTasksByStatus(ctx, shareGroup, sharedsubscription.TaskStatusPending, lastTS, lastTaskID, limit)
}

func (s *DeliveryQueueStore) MarkShareGroupTaskProcessed(ctx context.Context, taskID uuid.UUID, shareGroup string) error {
	for _, oldStatus := range []sharedsubscription.TaskStatus{
		sharedsubscription.TaskStatusAssigned,
		sharedsubscription.TaskStatusProcessing,
		sharedsubscription.TaskStatusPending,
		sharedsubscription.TaskStatusRolledBack,
	} {
		updated, err := s.AtomicUpdateTaskStatus(ctx, taskID, shareGroup, oldStatus, sharedsubscription.TaskStatusCompleted)
		if err != nil || updated {
			return err
		}
	}
	return nil
}

func (s *DeliveryQueueStore) AtomicUpdateTaskStatus(ctx context.Context, taskID uuid.UUID, shareGroup string, oldStatus sharedsubscription.TaskStatus, newStatus sharedsubscription.TaskStatus) (bool, error) {
	row, err := s.findAssignedShareTaskByID(ctx, shareGroup, taskID)
	if err != nil || row == nil {
		return false, err
	}
	if row.Status != oldStatus {
		return false, nil
	}
	if row.Status == sharedsubscription.TaskStatusCompleted {
		return false, nil
	}
	if row.Status == sharedsubscription.TaskStatusAssigned && newStatus == sharedsubscription.TaskStatusPending {
		return false, nil
	}
	next := *row
	next.Status = newStatus
	now := time.Now().UnixNano()
	if newStatus == sharedsubscription.TaskStatusPending {
		next.TSNano = now
		next.ProcessedAtNano = 0
		next.AssignedClientID = ""
		next.AssignedOwnerNode = 0
	} else {
		next.ProcessedAtNano = now
	}
	return s.updateAssignedShareTaskStatus(ctx, *row, next)
}

func (s *DeliveryQueueStore) GetUnAckedSharedSubscriptionTasks(ctx context.Context, clientID string, shareGroup string, lastTS time.Time, lastTaskID uuid.UUID) ([]*sharedsubscription.ShareGroupTask, error) {
	out := make([]*sharedsubscription.ShareGroupTask, 0)
	for {
		tasks, err := s.ReadDeliveryTasks(ctx, deliveryReadRequestForShared(clientID, lastTS, lastTaskID))
		if err != nil {
			return nil, err
		}
		if len(tasks) == 0 {
			return out, nil
		}
		for _, task := range tasks {
			if task == nil {
				continue
			}
			lastTS = task.TS
			lastTaskID = task.TaskID
			if task.ShareGroup != shareGroup || task.SharedTaskID == uuid.Nil {
				continue
			}
			out = append(out, shareGroupTaskFromDeliveryTask(task))
		}
		if len(tasks) < sharedDeliveryReadBatchSize {
			return out, nil
		}
	}
}

func (s *DeliveryQueueStore) RollbackSharedSubscriptionTask(ctx context.Context, task *sharedsubscription.ShareGroupTask) error {
	if task == nil {
		return fmt.Errorf("shared subscription task is nil")
	}
	existing, err := s.findAssignedShareTaskByID(ctx, task.ShareGroup, task.TaskID)
	if err != nil {
		return err
	}
	if existing == nil {
		task.Status = sharedsubscription.TaskStatusPending
		return s.AppendShareGroupTask(ctx, time.Now(), task)
	}
	if existing.Status == sharedsubscription.TaskStatusCompleted || existing.Status == sharedsubscription.TaskStatusAssigned {
		return nil
	}
	_, err = s.AtomicUpdateTaskStatus(ctx, task.TaskID, task.ShareGroup, existing.Status, sharedsubscription.TaskStatusPending)
	return err
}

func (s *DeliveryQueueStore) QueryProcessingTasksBefore(ctx context.Context, shareGroup string, beforeTime time.Time) ([]*sharedsubscription.ShareGroupTask, error) {
	tasks, err := s.readAssignedTasksByStatus(ctx, shareGroup, sharedsubscription.TaskStatusProcessing, time.Time{}, uuid.Nil, 1024)
	if err != nil {
		return nil, err
	}
	out := make([]*sharedsubscription.ShareGroupTask, 0, len(tasks))
	for _, task := range tasks {
		if task == nil {
			continue
		}
		if beforeTime.IsZero() || task.ProcessedAt.Before(beforeTime) || task.ProcessedAt.Equal(beforeTime) {
			out = append(out, task)
		}
	}
	return out, nil
}

func (s *DeliveryQueueStore) ReadShareGroupCursor(ctx context.Context, shareGroup string) (*sharedsubscription.ShareGroupCursor, error) {
	if shareGroup == "" {
		return nil, nil
	}
	var (
		lastProcessedNano int64
		taskID            gocql.UUID
		leaderNodeID      int64
		lastRenewal       time.Time
	)
	err := s.session.Query(`SELECT last_processed_ts_nano, last_processed_task_id, leader_node_id, last_renewal FROM share_group_cursor WHERE share_group = ? LIMIT 1`, shareGroup).WithContext(ctx).Scan(&lastProcessedNano, &taskID, &leaderNodeID, &lastRenewal)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &sharedsubscription.ShareGroupCursor{
		ShareGroup:          shareGroup,
		LastProcessedTS:     time.Unix(0, lastProcessedNano),
		LastProcessedTaskID: fromCQLUUID(taskID),
		LeaderNodeID:        uint64(leaderNodeID),
		LastRenewal:         lastRenewal,
	}, nil
}

func (s *DeliveryQueueStore) AppendShareGroupCursor(ctx context.Context, shareGroup string, cursor *sharedsubscription.ShareGroupCursor) error {
	if cursor == nil {
		return fmt.Errorf("share group cursor is nil")
	}
	if shareGroup == "" {
		shareGroup = cursor.ShareGroup
	}
	if shareGroup == "" {
		return fmt.Errorf("shareGroup is empty")
	}
	taskID, err := toCQLUUID(cursor.LastProcessedTaskID)
	if err != nil {
		return err
	}
	return s.session.Query(
		`UPDATE share_group_cursor SET last_processed_ts_nano = ?, last_processed_task_id = ?, leader_node_id = ?, last_renewal = ? WHERE share_group = ?`,
		cursor.LastProcessedTS.UnixNano(),
		taskID,
		int64(cursor.LeaderNodeID),
		cursor.LastRenewal.UTC(),
		shareGroup,
	).WithContext(ctx).Exec()
}

func (s *DeliveryQueueStore) QueryShareGroupTaskByMessageID(ctx context.Context, shareGroup string, messageID uuid.UUID, statuses []sharedsubscription.TaskStatus) (*sharedsubscription.ShareGroupTask, error) {
	if shareGroup == "" || messageID == uuid.Nil {
		return nil, nil
	}
	wanted := make(map[sharedsubscription.TaskStatus]struct{}, len(statuses))
	for _, status := range statuses {
		wanted[status] = struct{}{}
	}
	shard := shareTaskShard(messageID)
	var taskCQL gocql.UUID
	err := s.session.Query(`SELECT task_id FROM share_group_task_state WHERE share_group = ? AND shard = ? AND row_kind = ? AND lookup_id = ?`, shareGroup, shard, sharedRowMessage, mustCQLUUID(messageID)).WithContext(ctx).Scan(&taskCQL)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row, err := s.findAssignedShareTaskByID(ctx, shareGroup, fromCQLUUID(taskCQL))
	if err != nil || row == nil {
		return nil, err
	}
	if len(wanted) > 0 {
		if _, ok := wanted[row.Status]; !ok {
			return nil, nil
		}
	}
	return assignedTaskFromRow(*row), nil
}

func deliveryReadRequestForShared(clientID string, lastTS time.Time, lastTaskID uuid.UUID) brokerstore.DeliveryReadRequest {
	return brokerstore.DeliveryReadRequest{
		ClientID:    clientID,
		AfterTS:     lastTS,
		AfterTaskID: lastTaskID,
		Limit:       sharedDeliveryReadBatchSize,
	}
}

func shareGroupTaskFromDeliveryTask(task *brokerstore.DeliveryTask) *sharedsubscription.ShareGroupTask {
	taskID := task.SharedTaskID
	if taskID == uuid.Nil {
		taskID = task.TaskID
	}
	return &sharedsubscription.ShareGroupTask{
		TaskID:          taskID,
		ShareGroup:      task.ShareGroup,
		MessageID:       task.MessageID,
		DeliveryQoS:     task.DeliveryQoS,
		SubscriptionIDs: subscriptionIDsJSON(task.SubscriptionIDs),
		WinnerNoLocal:   task.NoLocal,
		WinnerRAP:       task.RetainAsPublished,
		Timestamp:       task.TS,
	}
}

func subscriptionIDsJSON(ids []int32) string {
	if len(ids) == 0 {
		return ""
	}
	b, err := json.Marshal(ids)
	if err != nil {
		return ""
	}
	return string(b)
}
