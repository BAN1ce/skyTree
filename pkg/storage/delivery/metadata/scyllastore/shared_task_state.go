package scyllastore

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"time"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"
	"github.com/gocql/gocql"
	"github.com/google/uuid"
)

// sharedTaskShardCount 固定共享任务的分片数。
// 分片只用于限制单个 Scylla 分区的大小；同一任务的 canonical、状态索引和消息索引
// 始终使用同一个 shard，因此可以放入单分区 conditional batch。
const sharedTaskShardCount = 32

const (
	sharedRowTask    = "task"
	sharedRowMessage = "message"
)

// sharedStatusRow 返回状态索引行的 row_kind。
// row_kind 将 canonical、状态索引和消息索引复用到同一张表，同时保持查询边界清晰。
func sharedStatusRow(status sharedsubscription.TaskStatus) string {
	return "status_" + statusString(status)
}

// assignedShareTaskRow 是 share_group_task_state 的内部行模型。
// 它同时承载 canonical 行和状态索引行需要的字段，不暴露给存储层调用方。
type assignedShareTaskRow struct {
	TaskID            uuid.UUID
	ShareGroup        string
	Shard             int
	Status            sharedsubscription.TaskStatus
	TSNano            int64
	TopicFilter       string
	MessageID         uuid.UUID
	PublishQoS        int
	PublisherClient   string
	DeliveryQoS       int
	SubscriptionIDs   string
	WinnerNoLocal     bool
	WinnerRAP         bool
	AssignedClientID  string
	AssignedOwnerNode uint64
	ProcessedAtNano   int64
}

// shareTaskShard 根据稳定 MessageID 计算任务分片。
// 必须使用稳定标识计算，确保任务重试仍命中原来的 Scylla 分区。
func shareTaskShard(id uuid.UUID) int {
	return int(crc32.ChecksumIEEE(id[:]) % sharedTaskShardCount)
}

// appendAssignedShareTask 原子写入共享任务的 canonical、pending 状态索引和 MessageID 索引。
//
// 三种逻辑行通过不同 row_kind 写入同一张表、同一分区。canonical 和消息索引上的
// IF NOT EXISTS 使相同 MessageID 的重试保持幂等；conditional batch 未应用或失败时，
// Scylla 不会暴露只写入部分索引的半状态。
func (s *DeliveryQueueStore) appendAssignedShareTask(ctx context.Context, ts time.Time, task *sharedsubscription.ShareGroupTask) error {
	if task == nil || task.TaskID == uuid.Nil || task.MessageID == uuid.Nil || task.ShareGroup == "" {
		return fmt.Errorf("invalid shared task")
	}
	if ts.IsZero() {
		ts = task.Timestamp
	}
	if ts.IsZero() {
		ts = time.Now()
	}
	shard := shareTaskShard(task.MessageID)
	status := statusString(task.Status)
	processedAtNano := int64(0)
	if !task.ProcessedAt.IsZero() {
		processedAtNano = task.ProcessedAt.UnixNano()
	}
	values := []any{
		task.ShareGroup, shard, mustCQLUUID(task.TaskID), status, ts.UnixNano(), task.TopicFilter,
		mustCQLUUID(task.MessageID), task.PublishQoS, task.PublisherClient, task.DeliveryQoS,
		task.SubscriptionIDs, task.WinnerNoLocal, task.WinnerRAP, task.AssignedClientID,
		int64(task.AssignedOwnerNodeID), processedAtNano,
	}
	applied, err := s.session.ExecuteBatchCAS(ctx, []cqlBatchStatement{
		{Query: `INSERT INTO share_group_task_state (share_group, shard, row_kind, lookup_id, task_id, status, ts_nano, topic_filter, message_id, publish_qos, publisher_client, delivery_qos, subscription_ids, winner_no_local, winner_rap, assigned_client_id, assigned_owner_node_id, processed_at_nano) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) IF NOT EXISTS`, Values: append([]any{task.ShareGroup, shard, sharedRowTask, mustCQLUUID(task.TaskID)}, values[2:]...)},
		{Query: `INSERT INTO share_group_task_state (share_group, shard, row_kind, lookup_id, task_id, status, ts_nano, topic_filter, message_id, publish_qos, publisher_client, delivery_qos, subscription_ids, winner_no_local, winner_rap, assigned_client_id, assigned_owner_node_id, processed_at_nano) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, Values: []any{
			task.ShareGroup, shard, sharedStatusRow(task.Status), mustCQLUUID(task.TaskID), mustCQLUUID(task.TaskID), status, ts.UnixNano(), task.TopicFilter,
			mustCQLUUID(task.MessageID), task.PublishQoS, task.PublisherClient, task.DeliveryQoS,
			task.SubscriptionIDs, task.WinnerNoLocal, task.WinnerRAP, task.AssignedClientID,
			int64(task.AssignedOwnerNodeID), processedAtNano,
		}},
		{Query: `INSERT INTO share_group_task_state (share_group, shard, row_kind, lookup_id, task_id) VALUES (?, ?, ?, ?, ?) IF NOT EXISTS`, Values: []any{task.ShareGroup, shard, sharedRowMessage, mustCQLUUID(task.MessageID), mustCQLUUID(task.TaskID)}},
	})
	if err != nil {
		return fmt.Errorf("append shared task atomically: %w", err)
	}
	if !applied {
		return nil
	}
	return nil
}

// ClaimShareGroupTask 将 pending 任务原子绑定到唯一客户端。
//
// applied=true 表示本次调用赢得 claim；applied=false 表示任务已被其他 consumer
// 绑定或已完成，调用方不得再向候选客户端写入 delivery。绑定内容包含最终 QoS、
// Subscription Identifier 和 owner node，assigned 后不允许回到 pending 或更换成员。
func (s *DeliveryQueueStore) ClaimShareGroupTask(ctx context.Context, taskID uuid.UUID, shareGroup string, assignment sharedsubscription.TaskAssignment) (*sharedsubscription.ShareGroupTask, bool, error) {
	if assignment.ClientID == "" {
		return nil, false, fmt.Errorf("assignment client is required")
	}
	row, err := s.findAssignedShareTaskByID(ctx, shareGroup, taskID)
	if err != nil || row == nil {
		return nil, false, err
	}
	if row.Status != sharedsubscription.TaskStatusPending {
		return assignedTaskFromRow(*row), false, nil
	}
	now := time.Now().UnixNano()
	next := *row
	next.Status = sharedsubscription.TaskStatusAssigned
	next.AssignedClientID = assignment.ClientID
	next.AssignedOwnerNode = assignment.OwnerNodeID
	next.DeliveryQoS = assignment.DeliveryQoS
	next.SubscriptionIDs = assignment.SubscriptionIDs
	next.WinnerNoLocal = assignment.NoLocal
	next.WinnerRAP = assignment.RAP
	next.ProcessedAtNano = now
	// canonical 的 LWT 是唯一写入栅栏；状态索引删除和新增与它处于同一原子 batch。
	applied, err := s.session.ExecuteBatchCAS(ctx, []cqlBatchStatement{
		{Query: `UPDATE share_group_task_state SET status = ?, delivery_qos = ?, subscription_ids = ?, winner_no_local = ?, winner_rap = ?, assigned_client_id = ?, assigned_owner_node_id = ?, processed_at_nano = ? WHERE share_group = ? AND shard = ? AND row_kind = ? AND lookup_id = ? IF status = ?`, Values: []any{
			statusString(next.Status), next.DeliveryQoS, next.SubscriptionIDs, next.WinnerNoLocal, next.WinnerRAP,
			next.AssignedClientID, int64(next.AssignedOwnerNode), next.ProcessedAtNano, next.ShareGroup, next.Shard,
			sharedRowTask, mustCQLUUID(next.TaskID), statusString(row.Status),
		}},
		{Query: `DELETE FROM share_group_task_state WHERE share_group = ? AND shard = ? AND row_kind = ? AND lookup_id = ?`, Values: []any{row.ShareGroup, row.Shard, sharedStatusRow(row.Status), mustCQLUUID(row.TaskID)}},
		{Query: `INSERT INTO share_group_task_state (share_group, shard, row_kind, lookup_id, task_id, status, ts_nano, topic_filter, message_id, publish_qos, publisher_client, delivery_qos, subscription_ids, winner_no_local, winner_rap, assigned_client_id, assigned_owner_node_id, processed_at_nano) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, Values: assignedUnifiedStatusValues(next)},
	})
	if err != nil {
		return nil, false, fmt.Errorf("claim shared task atomically: %w", err)
	}
	if !applied {
		current, readErr := s.findAssignedShareTaskByID(ctx, shareGroup, taskID)
		return assignedTaskFromRowPtr(current), false, readErr
	}
	return assignedTaskFromRow(next), true, nil
}

// CompleteAssignedShareGroupTask 严格完成已绑定任务。
//
// 只有持久化 assignee 与 clientID 一致且状态仍为 assigned 时才允许完成。
// completed 的同 assignee 重试是幂等成功；成员不匹配或状态非法都会返回错误，
// 防止旧 consumer、超时扫描或断线回滚错误地完成其他成员的任务。
func (s *DeliveryQueueStore) CompleteAssignedShareGroupTask(ctx context.Context, taskID uuid.UUID, shareGroup, clientID string) error {
	row, err := s.findAssignedShareTaskByID(ctx, shareGroup, taskID)
	if err != nil {
		return err
	}
	if row == nil {
		return fmt.Errorf("shared task not found")
	}
	if row.AssignedClientID != clientID {
		return fmt.Errorf("shared task assignee mismatch")
	}
	if row.Status == sharedsubscription.TaskStatusCompleted {
		return nil
	}
	if row.Status != sharedsubscription.TaskStatusAssigned {
		return fmt.Errorf("shared task is not assigned")
	}
	now := time.Now().UnixNano()
	applied, err := s.session.ExecuteBatchCAS(ctx, []cqlBatchStatement{
		{Query: `UPDATE share_group_task_state SET status = ?, processed_at_nano = ? WHERE share_group = ? AND shard = ? AND row_kind = ? AND lookup_id = ? IF status = ? AND assigned_client_id = ?`, Values: []any{statusString(sharedsubscription.TaskStatusCompleted), now, shareGroup, row.Shard, sharedRowTask, mustCQLUUID(taskID), statusString(sharedsubscription.TaskStatusAssigned), clientID}},
		{Query: `DELETE FROM share_group_task_state WHERE share_group = ? AND shard = ? AND row_kind = ? AND lookup_id = ?`, Values: []any{shareGroup, row.Shard, sharedStatusRow(row.Status), mustCQLUUID(taskID)}},
	})
	if err != nil {
		return fmt.Errorf("complete shared task atomically: %w", err)
	}
	if !applied {
		return fmt.Errorf("shared task completion was not applied")
	}
	return nil
}

func (s *DeliveryQueueStore) updateAssignedShareTaskStatus(ctx context.Context, oldRow assignedShareTaskRow, next assignedShareTaskRow) (bool, error) {
	next.Shard = oldRow.Shard
	applied, err := s.session.ExecuteBatchCAS(ctx, []cqlBatchStatement{
		{Query: `UPDATE share_group_task_state SET status = ?, assigned_client_id = ?, assigned_owner_node_id = ?, processed_at_nano = ? WHERE share_group = ? AND shard = ? AND row_kind = ? AND lookup_id = ? IF status = ?`, Values: []any{
			statusString(next.Status), next.AssignedClientID, int64(next.AssignedOwnerNode), next.ProcessedAtNano,
			oldRow.ShareGroup, oldRow.Shard, sharedRowTask, mustCQLUUID(oldRow.TaskID), statusString(oldRow.Status),
		}},
		{Query: `DELETE FROM share_group_task_state WHERE share_group = ? AND shard = ? AND row_kind = ? AND lookup_id = ?`, Values: []any{oldRow.ShareGroup, oldRow.Shard, sharedStatusRow(oldRow.Status), mustCQLUUID(oldRow.TaskID)}},
		{Query: `INSERT INTO share_group_task_state (share_group, shard, row_kind, lookup_id, task_id, status, ts_nano, topic_filter, message_id, publish_qos, publisher_client, delivery_qos, subscription_ids, winner_no_local, winner_rap, assigned_client_id, assigned_owner_node_id, processed_at_nano) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, Values: assignedUnifiedStatusValues(next)},
	})
	if err != nil {
		return false, fmt.Errorf("update shared task status atomically: %w", err)
	}
	return applied, nil
}

// ReadAssignedShareGroupTasks 读取等待恢复入队的 assigned 任务。
// 返回的任务保留原 assignee 和最终投递参数，恢复流程只能重试该客户端。
func (s *DeliveryQueueStore) ReadAssignedShareGroupTasks(ctx context.Context, shareGroup string, limit int) ([]*sharedsubscription.ShareGroupTask, error) {
	return s.readAssignedTasksByStatus(ctx, shareGroup, sharedsubscription.TaskStatusAssigned, time.Time{}, uuid.Nil, limit)
}

// readAssignedTasksByStatus 跨固定 32 个 shard 合并读取指定状态。
// Scylla 只负责单分区读取，方法在内存中应用游标、全局排序和 limit，避免跨分区
// ALLOW FILTERING，同时维持原有 (timestamp, taskID) 的稳定遍历顺序。
func (s *DeliveryQueueStore) readAssignedTasksByStatus(ctx context.Context, shareGroup string, status sharedsubscription.TaskStatus, lastTS time.Time, lastTaskID uuid.UUID, limit int) ([]*sharedsubscription.ShareGroupTask, error) {
	if shareGroup == "" || limit <= 0 {
		return nil, nil
	}
	rows := make([]assignedShareTaskRow, 0, limit)
	for shard := 0; shard < sharedTaskShardCount; shard++ {
		iter := s.session.Query(`SELECT ts_nano, task_id, topic_filter, message_id, publish_qos, publisher_client, delivery_qos, subscription_ids, winner_no_local, winner_rap, assigned_client_id, assigned_owner_node_id, processed_at_nano FROM share_group_task_state WHERE share_group = ? AND shard = ? AND row_kind = ?`, shareGroup, shard, sharedStatusRow(status)).WithContext(ctx).Iter()
		for {
			row := assignedShareTaskRow{ShareGroup: shareGroup, Shard: shard, Status: status}
			var taskCQL, messageCQL gocql.UUID
			var ownerNode int64
			if !iter.Scan(&row.TSNano, &taskCQL, &row.TopicFilter, &messageCQL, &row.PublishQoS, &row.PublisherClient, &row.DeliveryQoS, &row.SubscriptionIDs, &row.WinnerNoLocal, &row.WinnerRAP, &row.AssignedClientID, &ownerNode, &row.ProcessedAtNano) {
				break
			}
			row.TaskID = fromCQLUUID(taskCQL)
			row.MessageID = fromCQLUUID(messageCQL)
			row.AssignedOwnerNode = uint64(ownerNode)
			rowTime := time.Unix(0, row.TSNano)
			if rowTime.Before(lastTS) || (rowTime.Equal(lastTS) && row.TaskID.String() <= lastTaskID.String()) {
				continue
			}
			rows = append(rows, row)
		}
		if err := iter.Close(); err != nil {
			return nil, err
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].TSNano != rows[j].TSNano {
			return rows[i].TSNano < rows[j].TSNano
		}
		return rows[i].TaskID.String() < rows[j].TaskID.String()
	})
	if len(rows) > limit {
		rows = rows[:limit]
	}
	out := make([]*sharedsubscription.ShareGroupTask, 0, len(rows))
	for _, row := range rows {
		out = append(out, assignedTaskFromRow(row))
	}
	return out, nil
}

// findAssignedShareTaskByID 定位任务的 canonical 行。
// TaskID 与 MessageID 在测试或迁移后的新数据中未必相同，因此这里扫描固定 32 个
// shard，而不从 TaskID 推断分区；分片数固定使该读取成本有明确上界。
func (s *DeliveryQueueStore) findAssignedShareTaskByID(ctx context.Context, shareGroup string, taskID uuid.UUID) (*assignedShareTaskRow, error) {
	for shard := 0; shard < sharedTaskShardCount; shard++ {
		row := assignedShareTaskRow{ShareGroup: shareGroup, Shard: shard, TaskID: taskID}
		var status string
		var messageCQL gocql.UUID
		var ownerNode int64
		err := s.session.Query(`SELECT status, ts_nano, topic_filter, message_id, publish_qos, publisher_client, delivery_qos, subscription_ids, winner_no_local, winner_rap, assigned_client_id, assigned_owner_node_id, processed_at_nano FROM share_group_task_state WHERE share_group = ? AND shard = ? AND row_kind = ? AND lookup_id = ?`, shareGroup, shard, sharedRowTask, mustCQLUUID(taskID)).WithContext(ctx).Scan(&status, &row.TSNano, &row.TopicFilter, &messageCQL, &row.PublishQoS, &row.PublisherClient, &row.DeliveryQoS, &row.SubscriptionIDs, &row.WinnerNoLocal, &row.WinnerRAP, &row.AssignedClientID, &ownerNode, &row.ProcessedAtNano)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		row.Status = sharedsubscription.TaskStatus(status)
		row.MessageID = fromCQLUUID(messageCQL)
		row.AssignedOwnerNode = uint64(ownerNode)
		return &row, nil
	}
	return nil, nil
}

// assignedUnifiedStatusValues 按统一表 INSERT 的列顺序生成状态索引参数。
// 集中维护顺序可避免 claim 时 canonical 与 assigned 索引写入不同投递参数。
func assignedUnifiedStatusValues(row assignedShareTaskRow) []any {
	return []any{row.ShareGroup, row.Shard, sharedStatusRow(row.Status), mustCQLUUID(row.TaskID), mustCQLUUID(row.TaskID), statusString(row.Status), row.TSNano, row.TopicFilter, mustCQLUUID(row.MessageID), row.PublishQoS, row.PublisherClient, row.DeliveryQoS, row.SubscriptionIDs, row.WinnerNoLocal, row.WinnerRAP, row.AssignedClientID, int64(row.AssignedOwnerNode), row.ProcessedAtNano}
}

// assignedTaskFromRowPtr 将可空内部行转换为领域任务。
func assignedTaskFromRowPtr(row *assignedShareTaskRow) *sharedsubscription.ShareGroupTask {
	if row == nil {
		return nil
	}
	return assignedTaskFromRow(*row)
}

// assignedTaskFromRow 将 Scylla 行转换为共享订阅领域任务。
func assignedTaskFromRow(row assignedShareTaskRow) *sharedsubscription.ShareGroupTask {
	return &sharedsubscription.ShareGroupTask{
		TaskID: row.TaskID, ShareGroup: row.ShareGroup, TopicFilter: row.TopicFilter, MessageID: row.MessageID,
		PublishQoS: row.PublishQoS, PublisherClient: row.PublisherClient, DeliveryQoS: row.DeliveryQoS,
		SubscriptionIDs: row.SubscriptionIDs, WinnerNoLocal: row.WinnerNoLocal, WinnerRAP: row.WinnerRAP,
		Status: row.Status, Timestamp: time.Unix(0, row.TSNano), ProcessedAt: time.Unix(0, row.ProcessedAtNano),
		AssignedClientID: row.AssignedClientID, AssignedOwnerNodeID: row.AssignedOwnerNode,
	}
}
