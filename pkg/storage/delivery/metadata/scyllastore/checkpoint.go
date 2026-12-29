package scyllastore

import (
	"context"
	"encoding/json"
	"errors"
	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/google/uuid"
)

// 进度独立于 LWT 队列头。每个版本取最大序号，延迟抵达的低序号不能回滚游标。
// 旧格式队列头中的 ack 是离线升级时的下界。
func (s *DeliveryQueueStore) loadProgress(ctx context.Context, id string, h *queueHead) error {
	if h.tail == 0 {
		return nil
	}
	var seq int64
	var raw []byte
	err := s.session.Query("SELECT seq,body FROM delivery_queue WHERE client_id=? AND kind='progress' AND epoch=? ORDER BY seq DESC LIMIT 1", id, h.epoch).WithContext(ctx).Scan(&seq, &raw)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if seq <= h.ack {
		return nil
	}
	var c store.DeliveryCursor
	if err = json.Unmarshal(raw, &c); err != nil {
		return err
	}
	if c.ClientID != id || c.StateEpoch != h.epoch || c.AckSeq != seq || c.LastTaskID == uuid.Nil {
		return errors.New("invalid delivery checkpoint")
	}
	// 两次读之间可能已有新的追加和确认。让调用方重新获取一致的队尾。
	if seq > h.tail {
		return errors.New("delivery checkpoint ahead of observed tail")
	}
	h.ack, h.cursor = seq, raw
	return nil
}

func (s *DeliveryQueueStore) ReadDeliveryCursor(ctx context.Context, r store.DeliveryCursorReadRequest) (*store.DeliveryCursor, error) {
	h, err := s.readHead(ctx, r.ClientID, r.ExpectedStateEpoch)
	if err != nil {
		return nil, err
	}
	if err = s.loadProgress(ctx, r.ClientID, &h); err != nil || h.ack == 0 {
		return nil, err
	}
	var cur store.DeliveryCursor
	if err = json.Unmarshal(h.cursor, &cur); err != nil {
		return nil, err
	}
	return &cur, nil
}

// 调用方只提交已连续完成的前缀。队列头的版本只能增加，任务在版本内不可变。
// 即使读后被接管，迟到的写和范围删除也只能触及原版本。
func (s *DeliveryQueueStore) AdvanceDeliveryCursor(ctx context.Context, c store.DeliveryCursor) (bool, error) {
	id, epoch := c.ClientID, c.StateEpoch
	if id == "" || epoch == 0 || c.AckSeq <= 0 || c.LastTaskID == uuid.Nil {
		return false, errors.New("invalid delivery cursor")
	}
	h, err := s.activeHead(ctx, id, epoch)
	if err != nil {
		return false, err
	}
	if c.AckSeq > h.tail {
		return false, errors.New("delivery cursor exceeds tail")
	}
	if err = s.loadProgress(ctx, id, &h); err != nil {
		return false, err
	}
	if c.AckSeq <= h.ack {
		return false, nil
	}
	// 上面仍须读取活动版本及最新进度，不能用本地记录替代接管和重复确认检查。
	if !s.hints.matches(progressKey{id, epoch}, c.AckSeq, c.LastTaskID) {
		var body []byte
		err = s.session.Query("SELECT body FROM delivery_queue WHERE client_id=? AND kind='task' AND epoch=? AND seq=? AND task_key=''", id, epoch, c.AckSeq).WithContext(ctx).Scan(&body)
		if err != nil {
			return false, err
		}
		var task store.DeliveryTask
		if err = json.Unmarshal(body, &task); err != nil {
			return false, err
		}
		if task.TaskID != c.LastTaskID || task.Seq != c.AckSeq || task.ClientID != id || task.StateEpoch != epoch {
			return false, errors.New("delivery cursor task mismatch")
		}
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return false, err
	}
	stmt := "INSERT INTO delivery_queue (client_id,kind,epoch,seq,task_key,body) VALUES (?,'progress',?,?,'',?)"
	// Progress rows are immutable per sequence. A retirement at a later
	// logical revision must also fence a late ACK for the old epoch.
	if s.raftQueue {
		stmt += " USING TIMESTAMP 1"
	}
	err = s.session.Query(stmt, id, epoch, c.AckSeq, raw).WithContext(ctx).Exec()
	if err != nil {
		return false, err
	}
	if s.cleanup != nil {
		s.cleanup.enqueue(progressKey{id, epoch}, c.AckSeq)
	}
	return true, nil
}
