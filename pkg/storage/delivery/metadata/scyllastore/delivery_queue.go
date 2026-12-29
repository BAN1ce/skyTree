package scyllastore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	brokerstore "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/gocql/gocql"
	"github.com/google/uuid"
)

// 每个 ClientID 一个分区，队列头记录当前有效的 StateEpoch。
// 队尾递增、去重标记和任务写入必须在同一条件批次中提交，拆开会产生空洞。
// 即使旧请求在会话替换后才到达，条件写也会拒绝旧版本。
const headerKey = " WHERE client_id=? AND kind='head' AND epoch=0 AND seq=0 AND task_key=''"
const queueAttempts = 16

type queueHead struct {
	epoch     uint64
	active    bool
	tail, ack int64
	cursor    []byte
}

func (s *DeliveryQueueStore) head(ctx context.Context, id string) (queueHead, error) {
	var h queueHead
	err := s.session.Query("SELECT current_epoch,active,tail,ack,body FROM delivery_queue"+headerKey, id).WithContext(ctx).Scan(&h.epoch, &h.active, &h.tail, &h.ack, &h.cursor)
	return h, err
}

func (s *DeliveryQueueStore) SetDeliverySessionReader(reader brokerstore.DeliverySessionReader) {
	s.sessions = reader
}

func (s *DeliveryQueueStore) CanDeferQueue(ctx context.Context, id string) (bool, error) {
	if s.sessions == nil {
		return false, nil
	}
	_, err := s.head(ctx, id)
	if errors.Is(err, errNotFound) {
		return true, nil
	}
	return false, err
}

// currentEpoch 核对权威会话。读失败不能当成会话过期，否则会丢弃待重试的投递。
func (s *DeliveryQueueStore) currentEpoch(ctx context.Context, id string, epoch uint64) (*proto_session.Session, error) {
	resp, err := s.sessions.GetSession(ctx, &proto_session.ReadSessionRequest{ClientID: id, NowUnixNano: time.Now().UnixNano()})
	if err != nil {
		// Raft 读超时和 leader 切换不一定返回 context.DeadlineExceeded。
		// 交给投递计划按原 TaskID 退避重试，不得当作旧会话成功跳过。
		return nil, fmt.Errorf("%w: verify first delivery: %w", brokerstore.ErrRetryable, err)
	}
	session := resp.GetSession()
	if resp == nil || resp.GetExist() && (session == nil || session.GetClientID() != id || session.GetStateEpoch() == 0) {
		return nil, errors.New("invalid session response for first delivery")
	}
	if !resp.GetExist() || session.GetStateEpoch() != epoch {
		return nil, brokerstore.ErrDeliveryStateStale
	}
	return session, nil
}

// 首次写可能由另一台 Broker 执行，不能仅凭计划里的版本号创建队列。
// 返回写入前的队列头和同分区条件语句。版本过期时禁止把任务转到新会话。
func (s *DeliveryQueueStore) appendHead(ctx context.Context, id string, epoch uint64, n int64) (queueHead, cqlBatchStatement, error) {
	var stmt cqlBatchStatement
	if tail, ok := s.hints.tails.Get(progressKey{id, epoch}); ok && epoch != 0 {
		h := queueHead{epoch: epoch, active: true, tail: tail.(int64)}
		return h, advanceTail(id, h, n), nil
	}
	h, err := s.head(ctx, id)
	missing := errors.Is(err, errNotFound)
	if err != nil && !missing {
		return h, stmt, err
	}
	if epoch == 0 || h.epoch > epoch || h.epoch == epoch && !h.active {
		return h, stmt, brokerstore.ErrDeliveryStateStale
	}
	if missing || h.epoch < epoch {
		if s.sessions == nil {
			return h, stmt, brokerstore.ErrDeliveryStateStale
		}
		session, e := s.currentEpoch(ctx, id, epoch)
		if e != nil {
			return h, stmt, e
		}
		if session.GetSessionExpiryInterval() != 0 {
			return h, stmt, brokerstore.ErrDeliveryStateStale
		}
		if missing {
			// 头、去重标记和任务同批提交。若另一个写者抢先创建，走既有 CAS 冲突处理。
			return h, cqlBatchStatement{Query: "INSERT INTO delivery_queue (client_id,kind,epoch,seq,task_key,current_epoch,active,tail,ack) VALUES (?,'head',0,0,'',?,true,?,0) IF NOT EXISTS", Values: []any{id, epoch, n}}, nil
		}
		// 旧会话首写可能在新连接检查空队列之后才落盘。只允许权威新版本推进旧头。
		tr := session.GetLastConnectTransition()
		if tr.GetClientID() != id || tr.GetToEpoch() != epoch || tr.GetKind() != proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE || tr.GetFromEpoch() != 0 {
			return h, stmt, brokerstore.ErrDeliveryStateStale
		}
		if _, e = s.ApplyClientStateTransition(ctx, tr); e != nil {
			return h, stmt, e
		}
		h, err = s.activeHead(ctx, id, epoch)
		if err != nil {
			return h, stmt, err
		}
	}
	return h, advanceTail(id, h, n), nil
}

func advanceTail(id string, h queueHead, n int64) cqlBatchStatement {
	return cqlBatchStatement{Query: "UPDATE delivery_queue SET tail=?" + headerKey + " IF current_epoch=? AND active=true AND tail=?", Values: []any{h.tail + n, id, h.epoch, h.tail}}
}

func (s *DeliveryQueueStore) confirmAppend(ctx context.Context, first bool, id string, epoch uint64, status brokerstore.DeliveryAppendStatus) (brokerstore.DeliveryAppendStatus, error) {
	if !first {
		return status, nil
	}
	err := s.confirmFirstAppend(ctx, id, epoch)
	if errors.Is(err, brokerstore.ErrDeliveryStateStale) {
		return brokerstore.DeliveryAppendStale, err
	}
	if err != nil {
		return 0, err
	}
	return status, nil
}

// 首次建队和断开可能交错。若清理先看到了空队列，提交者负责按旧版本补清理。
// 同一 epoch 转持久时仍有效，绝不能按 clientID 删除新队列。
func (s *DeliveryQueueStore) confirmFirstAppend(ctx context.Context, id string, epoch uint64) error {
	_, err := s.currentEpoch(ctx, id, epoch)
	if !errors.Is(err, brokerstore.ErrDeliveryStateStale) {
		return err
	}
	_, retireErr := s.ApplyClientStateTransition(ctx, &proto_session.ClientStateTransition{ClientID: id, FromEpoch: epoch, Kind: proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE})
	if retireErr != nil {
		return retireErr
	}
	return err
}

func (s *DeliveryQueueStore) activeHead(ctx context.Context, id string, epoch uint64) (queueHead, error) {
	h, err := s.head(ctx, id)
	if errors.Is(err, errNotFound) || err == nil && (!h.active || h.epoch != epoch) {
		return h, brokerstore.ErrDeliveryStateStale
	}
	return h, err
}

func (s *DeliveryQueueStore) appendOne(ctx context.Context, t brokerstore.DeliveryTask) (brokerstore.DeliveryAppendStatus, error) {
	if t.ClientID == "" || t.TaskID == uuid.Nil || t.MessageID == uuid.Nil || t.TS.IsZero() {
		return 0, errors.New("invalid delivery task")
	}
	id, epoch, taskKey := t.ClientID, t.StateEpoch, t.TaskID.String()
	timeoutRetries := 0
	for attempt := 0; attempt < queueAttempts; attempt++ {
		h, first, err := s.appendHead(ctx, id, epoch, 1)
		if errors.Is(err, brokerstore.ErrDeliveryStateStale) {
			return brokerstore.DeliveryAppendStale, err
		}
		if err != nil {
			return 0, err
		}
		t.Seq = h.tail + 1
		body, err := json.Marshal(t)
		if err != nil {
			return 0, err
		}
		batch := []cqlBatchStatement{
			first,
			{Query: "INSERT INTO delivery_queue (client_id,kind,epoch,seq,task_key,tail) VALUES (?,'seen',?,0,?,?) IF NOT EXISTS", Values: []any{id, epoch, taskKey, t.Seq}},
			{Query: "INSERT INTO delivery_queue (client_id,kind,epoch,seq,task_key,body) VALUES (?,'task',?,?,'',?)", Values: []any{id, epoch, t.Seq, body}},
		}
		if t.Retention > 0 {
			batch[1].Query += " USING TTL ?"
			batch[1].Values = append(batch[1].Values, int(t.Retention/time.Second)+1)
		}
		if attempt > 0 {
			metric.AppendRetries.Inc()
		}
		ok, writeErr := s.session.ExecuteBatchCAS(ctx, batch)
		if ok && writeErr == nil {
			status, err := s.confirmAppend(ctx, h.epoch == 0, id, epoch, brokerstore.DeliveryAppendInserted)
			if err == nil {
				s.hints.tails.Add(progressKey{id, epoch}, t.Seq)
			}
			return status, err
		}
		// 写结果未知或条件不再满足，重试必须重新读取真实队尾。
		s.hints.tails.Remove(progressKey{id, epoch})
		// 条件写超时可能已经提交。先查稳定的任务 ID，找到标记即可确认已入队。
		// 未查到也不能断定失败，重试必须复用原 ID 和 IF NOT EXISTS，避免分配第二个序号。
		var seq int64
		err = s.session.Query("SELECT tail FROM delivery_queue WHERE client_id=? AND kind='seen' AND epoch=? AND seq=0 AND task_key=?", id, epoch, taskKey).WithContext(ctx).Scan(&seq)
		if err == nil {
			// 首写提交后复核可能暂时失败。重复提交同一任务时仍要检查当前版本。
			if _, e := s.activeHead(ctx, id, epoch); e != nil {
				if errors.Is(e, brokerstore.ErrDeliveryStateStale) {
					return brokerstore.DeliveryAppendStale, e
				}
				return 0, e
			}
			firstBatch := h.epoch == 0 || (s.sessions != nil && seq == 1)
			return s.confirmAppend(ctx, firstBatch, id, epoch, brokerstore.DeliveryAppendDuplicate)
		}
		if !errors.Is(err, errNotFound) {
			return 0, errors.Join(writeErr, err)
		}
		if writeErr != nil {
			var timeout *gocql.RequestErrWriteTimeout
			transient := errors.As(writeErr, &timeout) || errors.Is(writeErr, gocql.ErrTimeoutNoResponse) || errors.Is(writeErr, gocql.ErrConnectionClosed)
			if !transient || timeoutRetries >= 2 || attempt+1 == queueAttempts {
				return 0, writeErr
			}
			timeoutRetries++
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(time.Duration(timeoutRetries) * 25 * time.Millisecond):
			}
		}
	}
	return 0, errors.New("delivery append contention")
}

// 缺少队列头的临时会话可读为空，推进游标仍必须匹配已存在的活动队列。
func (s *DeliveryQueueStore) readHead(ctx context.Context, id string, epoch uint64) (queueHead, error) {
	h, err := s.head(ctx, id)
	if errors.Is(err, errNotFound) && s.sessions != nil && epoch != 0 {
		return queueHead{}, nil
	}
	if errors.Is(err, errNotFound) || err == nil && (!h.active || h.epoch != epoch) {
		return h, brokerstore.ErrDeliveryStateStale
	}
	return h, err
}

func (s *DeliveryQueueStore) ReadDeliveryTasks(ctx context.Context, r brokerstore.DeliveryReadRequest) ([]*brokerstore.DeliveryTask, error) {
	if r.Limit <= 0 {
		return nil, nil
	}
	h, err := s.readHead(ctx, r.ClientID, r.ExpectedStateEpoch)
	if err != nil {
		return nil, err
	}
	if r.AfterSeq >= h.tail {
		return nil, nil
	}
	if err := s.loadProgress(ctx, r.ClientID, &h); err != nil {
		return nil, err
	}
	after := max(r.AfterSeq, h.ack)
	if after >= h.tail {
		return nil, nil
	}
	it := s.session.Query("SELECT seq,body FROM delivery_queue WHERE client_id=? AND kind='task' AND epoch=? AND seq>? AND seq<=? LIMIT ?", r.ClientID, h.epoch, after, h.tail, r.Limit).WithContext(ctx).Iter()
	var out []*brokerstore.DeliveryTask
	var seq int64
	var raw []byte
	for it.Scan(&seq, &raw) {
		var t brokerstore.DeliveryTask
		if err = json.Unmarshal(raw, &t); err != nil {
			break
		}
		if seq != after+1 || t.Seq != seq || t.StateEpoch != h.epoch || t.ClientID != r.ClientID {
			err = fmt.Errorf("delivery gap after %d: got %d", after, seq)
			break
		}
		out = append(out, &t)
		after = seq
	}
	if e := it.Close(); e != nil {
		return nil, e
	}
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("delivery task missing at %d", after+1)
	}
	for _, task := range out {
		s.hints.tasks.Add(taskIdentity{progressKey{r.ClientID, h.epoch}, task.Seq}, task.TaskID)
	}
	return out, nil
}

func (s *DeliveryQueueStore) ResetClientDeliveryState(ctx context.Context, id string) error {
	h, err := s.head(ctx, id)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.ApplyClientStateTransition(ctx, &proto_session.ClientStateTransition{ClientID: id, FromEpoch: h.epoch, Kind: proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE})
	return err
}

func (s *DeliveryQueueStore) ApplyClientStateTransition(ctx context.Context, t *proto_session.ClientStateTransition) (brokerstore.ClientStateTransitionApplyStatus, error) {
	id, epoch, active := t.GetClientID(), t.GetToEpoch(), true
	switch t.GetKind() {
	case proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE:
		epoch = t.GetFromEpoch()
		active = false
	case proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE:
	default:
		return 0, errors.New("unknown transition")
	}
	if id == "" || epoch == 0 {
		return 0, errors.New("invalid transition")
	}
	if s.raftQueue {
		return s.raftTransition(ctx, id, epoch, active)
	}
	for attempt := 0; attempt < queueAttempts; attempt++ {
		h, err := s.head(ctx, id)
		var ok bool
		switch {
		case errors.Is(err, errNotFound):
			ok, err = s.session.Query("INSERT INTO delivery_queue (client_id,kind,epoch,seq,task_key,current_epoch,active,tail,ack) VALUES (?,'head',0,0,'',?,?,0,0) IF NOT EXISTS", id, epoch, active).WithContext(ctx).MapScanCAS(map[string]any{})
		case err != nil:
			return 0, err
		case h.epoch == epoch && active == h.active:
			return brokerstore.ClientStateTransitionAlreadyApplied, nil
		case h.epoch > epoch || h.epoch == epoch && !h.active:
			return brokerstore.ClientStateTransitionStale, nil
		default:
			ok, err = s.session.ExecuteBatchCAS(ctx, []cqlBatchStatement{
				{Query: "UPDATE delivery_queue SET current_epoch=?,active=?,tail=0,ack=0,body=null" + headerKey + " IF current_epoch=? AND active=?", Values: []any{epoch, active, id, h.epoch, h.active}},
				{Query: "DELETE FROM delivery_queue WHERE client_id=? AND kind='task' AND epoch=?", Values: []any{id, h.epoch}},
				{Query: "DELETE FROM delivery_queue WHERE client_id=? AND kind='progress' AND epoch=?", Values: []any{id, h.epoch}},
				{Query: "DELETE FROM delivery_queue WHERE client_id=? AND kind='seen' AND epoch=?", Values: []any{id, h.epoch}},
			})
		}
		if err != nil {
			return 0, err
		}
		if ok {
			return brokerstore.ClientStateTransitionApplied, nil
		}
	}
	return 0, errors.New("delivery transition contention")
}

func (s *DeliveryQueueStore) DeliveryBacklogSummary(ctx context.Context) (brokerstore.DeliveryBacklogSummary, error) {
	var summary brokerstore.DeliveryBacklogSummary
	it := s.session.Query("SELECT client_id,current_epoch,tail,ack FROM delivery_queue WHERE kind='head' ALLOW FILTERING").WithContext(ctx).Iter()
	var id string
	var h queueHead
	for it.Scan(&id, &h.epoch, &h.tail, &h.ack) {
		if h.tail <= h.ack {
			continue
		}
		if err := s.loadProgress(ctx, id, &h); err != nil {
			it.Close()
			return summary, err
		}
		if h.tail > h.ack {
			summary.ActiveClients++
			summary.PendingTasks += h.tail - h.ack
		}
	}
	return summary, it.Close()
}
func toCQLUUID(id uuid.UUID) (gocql.UUID, error) {
	if id == uuid.Nil {
		return gocql.UUID{}, nil
	}
	out, err := gocql.ParseUUID(id.String())
	if err != nil {
		return gocql.UUID{}, fmt.Errorf("parse uuid: %w", err)
	}
	return out, nil
}

func mustCQLUUID(id uuid.UUID) gocql.UUID {
	out, err := toCQLUUID(id)
	if err != nil {
		panic(err)
	}
	return out
}

func fromCQLUUID(id gocql.UUID) uuid.UUID {
	if id == (gocql.UUID{}) {
		return uuid.Nil
	}
	out, err := uuid.Parse(id.String())
	if err != nil {
		return uuid.Nil
	}
	return out
}

func (s *DeliveryQueueStore) ActiveDeliveryEpoch(ctx context.Context, id string) (uint64, error) {
	h, err := s.head(ctx, id)
	if errors.Is(err, errNotFound) || err == nil && !h.active {
		return 0, nil
	}
	return h.epoch, err
}
