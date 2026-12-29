package badgerstore

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"time"

	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/fsutil"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/dgraph-io/badger"
	"github.com/google/uuid"
)

// LocalDeliveryQueueStore is a non-Raft implementation backed by a local Badger DB.
// It is used when cluster mode is disabled.
type LocalDeliveryQueueStore struct {
	transitionSlots chan struct{}
	receiptTTL      time.Duration
	sm              *DeliveryStateMachine
}

var _ store.DeliveryQueueStore = (*LocalDeliveryQueueStore)(nil)
var _ store.DeliveryBacklogSummaryStore = (*LocalDeliveryQueueStore)(nil)
var _ store.ClientStateTransitionStore = (*LocalDeliveryQueueStore)(nil)

func NewLocalDeliveryQueueStore(basePath string, nodeID uint64) (*LocalDeliveryQueueStore, error) {
	path := filepath.Join(basePath, fmt.Sprintf("%d", nodeID), "delivery_queue_local")
	if err := fsutil.CreateDir(path); err != nil {
		return nil, err
	}
	opt := badger.DefaultOptions(path)
	// 单节点 Badger 选择性能优先的异步刷盘；进程异常通常可恢复，机器掉电时
	// 最近写入仍可能丢失，因此它不是分布式/强持久 delivery 后端。
	opt.SyncWrites = false
	db, err := badger.Open(opt)
	if err != nil {
		return nil, err
	}
	return &LocalDeliveryQueueStore{sm: NewDeliveryStateMachine(db), receiptTTL: 24 * time.Hour, transitionSlots: make(chan struct{}, 8*runtime.GOMAXPROCS(0))}, nil
}

func (s *LocalDeliveryQueueStore) EnsureDeliverySchema(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b, err := marshalUpdate(opEnsureSchema, nil)
	if err != nil {
		return err
	}
	_, err = s.sm.Update(b)
	return err
}

func (s *LocalDeliveryQueueStore) AppendDeliveryTask(ctx context.Context, task store.DeliveryTask) (store.DeliveryAppendStatus, error) {
	if err := ctx.Err(); err != nil {
		return store.DeliveryAppendUnknown, err
	}
	sharedTaskID := ""
	if task.SharedTaskID != uuid.Nil {
		sharedTaskID = task.SharedTaskID.String()
	}
	result, err := s.sm.applyAppendTask(appendTaskRequest{
		TSUnixNano:        task.TS.UnixNano(),
		TaskID:            task.TaskID.String(),
		ClientID:          task.ClientID,
		MessageID:         task.MessageID.String(),
		StateEpoch:        task.StateEpoch,
		DeliveryQoS:       task.DeliveryQoS,
		SubscriptionIDs:   task.SubscriptionIDs,
		NoLocal:           task.NoLocal,
		RetainAsPublished: task.RetainAsPublished,
		ShareGroup:        task.ShareGroup,
		SharedTaskID:      sharedTaskID,
	})
	if err != nil {
		return store.DeliveryAppendUnknown, err
	}
	status := store.DeliveryAppendStatus(result.Value)
	if status == store.DeliveryAppendStale {
		return status, store.ErrDeliveryStateStale
	}
	return status, nil
}

func (s *LocalDeliveryQueueStore) ReadDeliveryTasks(ctx context.Context, request store.DeliveryReadRequest) ([]*store.DeliveryTask, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resp, err := s.sm.Lookup(&readTasksQuery{
		ClientID:           request.ClientID,
		ExpectedStateEpoch: request.ExpectedStateEpoch,
		LastTSUnixNano:     request.AfterTS.UnixNano(),
		LastTaskID:         request.AfterTaskID,
		Limit:              request.Limit,
	})
	if err != nil || resp == nil {
		return nil, err
	}
	if out, ok := resp.([]*store.DeliveryTask); ok {
		return out, nil
	}
	return nil, fmt.Errorf("unexpected response type %T", resp)
}

func (s *LocalDeliveryQueueStore) AdvanceDeliveryCursor(ctx context.Context, cursor store.DeliveryCursor) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	result, err := s.sm.applyAdvanceCursor(advanceCursorRequest{
		UpdatedTSUnixNano: cursor.UpdatedTS.UnixNano(),
		ClientID:          cursor.ClientID,
		StateEpoch:        cursor.StateEpoch,
		LastTSUnixNano:    cursor.LastTS.UnixNano(),
		LastTaskID:        cursor.LastTaskID.String(),
	})
	return result.Value == 1, err
}

func (s *LocalDeliveryQueueStore) ReadDeliveryCursor(ctx context.Context, request store.DeliveryCursorReadRequest) (*store.DeliveryCursor, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resp, err := s.sm.Lookup(&readCursorQuery{ClientID: request.ClientID, ExpectedStateEpoch: request.ExpectedStateEpoch})
	if err != nil || resp == nil {
		return nil, err
	}
	if out, ok := resp.(*store.DeliveryCursor); ok {
		return out, nil
	}
	return nil, fmt.Errorf("unexpected response type %T", resp)
}

func (s *LocalDeliveryQueueStore) DeliveryBacklogSummary(ctx context.Context) (store.DeliveryBacklogSummary, error) {
	if err := ctx.Err(); err != nil {
		return store.DeliveryBacklogSummary{}, err
	}
	resp, err := s.sm.Lookup(&readBacklogSummaryQuery{})
	if err != nil || resp == nil {
		return store.DeliveryBacklogSummary{}, err
	}
	if out, ok := resp.(*store.DeliveryBacklogSummary); ok {
		return *out, nil
	}
	return store.DeliveryBacklogSummary{}, fmt.Errorf("unexpected response type %T", resp)
}

func (s *LocalDeliveryQueueStore) ResetClientDeliveryState(ctx context.Context, clientID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if clientID == "" {
		return fmt.Errorf("clientID is empty")
	}
	b, err := marshalUpdate(opDeleteClientState, deleteClientStateRequest{ClientID: clientID})
	if err != nil {
		return err
	}
	_, err = s.sm.Update(b)
	return err
}

func (s *LocalDeliveryQueueStore) DeleteClientSharedDeliveryTasks(ctx context.Context, clientID string, shareGroup string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if clientID == "" {
		return fmt.Errorf("clientID is empty")
	}
	if shareGroup == "" {
		return fmt.Errorf("shareGroup is empty")
	}
	b, err := marshalUpdate(opDeleteSharedTasks, deleteSharedTasksRequest{ClientID: clientID, ShareGroup: shareGroup})
	if err != nil {
		return err
	}
	_, err = s.sm.Update(b)
	return err
}

func (s *LocalDeliveryQueueStore) ApplyClientStateTransition(
	ctx context.Context,
	transition *proto_session.ClientStateTransition,
) (store.ClientStateTransitionApplyStatus, error) {
	if err := ctx.Err(); err != nil {
		return store.ClientStateTransitionUnknown, err
	}
	if transition == nil {
		return store.ClientStateTransitionUnknown, fmt.Errorf("transition is nil")
	}
	// 在创建读写事务之前排队，避免集中上线时长期持有旧的读取版本。
	select {
	case s.transitionSlots <- struct{}{}:
		defer func() { <-s.transitionSlots }()
	case <-ctx.Done():
		return store.ClientStateTransitionUnknown, ctx.Err()
	}
	result, err := s.sm.applyClientTransition(applyClientTransitionRequest{
		TransitionID:      transition.GetTransitionID(),
		ClientID:          transition.GetClientID(),
		Kind:              int32(transition.GetKind()),
		FromEpoch:         transition.GetFromEpoch(),
		ToEpoch:           transition.GetToEpoch(),
		OwnerToken:        transition.GetOwnerToken(),
		CreatedAtUnixNano: transition.GetCreatedAtUnixNano(),
	})
	if err != nil {
		return store.ClientStateTransitionUnknown, err
	}
	return store.ClientStateTransitionApplyStatus(result.Value), nil
}

func (s *LocalDeliveryQueueStore) Close() error {
	if s == nil || s.sm == nil {
		return nil
	}
	return s.sm.Close()
}
