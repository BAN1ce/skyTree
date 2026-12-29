package badgerstore

import (
	"bytes"
	"encoding/json"
	"fmt"

	brokerstore "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/dgraph-io/badger"
	"github.com/google/uuid"
	"github.com/lni/dragonboat/v3/statemachine"
)

func decodeUpdateData[T any](req *updateRequest) (T, error) {
	var r T
	err := json.Unmarshal(req.Data, &r)
	return r, err
}

func (s *DeliveryStateMachine) updateAppendTask(req *updateRequest) (statemachine.Result, error) {
	r, err := decodeUpdateData[appendTaskRequest](req)
	if err != nil {
		return statemachine.Result{}, err
	}
	return s.applyAppendTask(r)
}

func (s *DeliveryStateMachine) applyAppendTask(r appendTaskRequest) (statemachine.Result, error) {
	if r.ClientID == "" {
		return statemachine.Result{}, fmt.Errorf("client_id is empty")
	}
	taskUUID, err := uuid.Parse(r.TaskID)
	if err != nil {
		return statemachine.Result{}, err
	}
	taskBytes := [16]byte(taskUUID)
	val, err := json.Marshal(taskValue{
		MessageID:         r.MessageID,
		StateEpoch:        r.StateEpoch,
		DeliveryQoS:       r.DeliveryQoS,
		SubscriptionIDs:   cloneSubscriptionIDs(r.SubscriptionIDs),
		NoLocal:           r.NoLocal,
		RetainAsPublished: r.RetainAsPublished,
		ShareGroup:        r.ShareGroup,
		SharedTaskID:      r.SharedTaskID,
	})
	if err != nil {
		return statemachine.Result{}, err
	}
	key := taskKey(r.ClientID, r.TSUnixNano, taskBytes)
	status := brokerstore.DeliveryAppendUnknown
	err = withBadgerUpdateRetry(func() error {
		status = brokerstore.DeliveryAppendUnknown
		return s.db.Update(func(txn *badger.Txn) error {
			if stale, err := clientStateStaleInTxn(txn, r.ClientID, r.StateEpoch); err != nil || stale {
				if err != nil {
					return err
				}
				status = brokerstore.DeliveryAppendStale
				return nil
			}
			exists, err := deliveryTaskExistsInTxn(txn, r.ClientID, r.StateEpoch, r.MessageID)
			if err != nil {
				return err
			}
			if exists {
				status = brokerstore.DeliveryAppendDuplicate
				return nil
			}
			status = brokerstore.DeliveryAppendInserted
			return txn.Set(key, val)
		})
	})
	return statemachine.Result{Value: uint64(status)}, err
}

func (s *DeliveryStateMachine) updateAdvanceCursor(req *updateRequest) (statemachine.Result, error) {
	r, err := decodeUpdateData[advanceCursorRequest](req)
	if err != nil {
		return statemachine.Result{}, err
	}
	return s.applyAdvanceCursor(r)
}

func (s *DeliveryStateMachine) applyAdvanceCursor(r advanceCursorRequest) (statemachine.Result, error) {
	if r.ClientID == "" {
		return statemachine.Result{}, fmt.Errorf("client_id is empty")
	}
	if r.LastTaskID == "" {
		return statemachine.Result{}, fmt.Errorf("last_task_id is empty")
	}
	val, err := json.Marshal(cursorValue{
		UpdatedTSUnixNano: r.UpdatedTSUnixNano,
		ClientID:          r.ClientID,
		StateEpoch:        r.StateEpoch,
		LastTSUnixNano:    r.LastTSUnixNano,
		LastTaskID:        r.LastTaskID,
	})
	if err != nil {
		return statemachine.Result{}, err
	}
	key := cursorKey(r.ClientID)
	var advanced bool
	err = s.db.Update(func(txn *badger.Txn) error {
		if stale, err := clientStateStaleInTxn(txn, r.ClientID, r.StateEpoch); err != nil || stale {
			if err != nil {
				return err
			}
			return brokerstore.ErrDeliveryStateStale
		}
		current, err := lookupDeliveryCursorInTxn(txn, r.ClientID)
		if err != nil {
			return err
		}
		nextTaskID, err := uuid.Parse(r.LastTaskID)
		if err != nil {
			return err
		}
		if !deliveryPositionAfter(r.LastTSUnixNano, nextTaskID, current) {
			return nil
		}
		if err := txn.Set(key, val); err != nil {
			return err
		}
		advanced = true
		return deleteDeliveryTasksThroughCursor(txn, r.ClientID, r.LastTSUnixNano, r.LastTaskID)
	})
	if advanced {
		return statemachine.Result{Value: 1}, err
	}
	return statemachine.Result{}, err
}

func (s *DeliveryStateMachine) updateApplyClientTransition(req *updateRequest) (statemachine.Result, error) {
	r, err := decodeUpdateData[applyClientTransitionRequest](req)
	if err != nil {
		return statemachine.Result{}, err
	}
	return s.applyClientTransition(r)
}

func (s *DeliveryStateMachine) applyClientTransition(r applyClientTransitionRequest) (statemachine.Result, error) {
	if r.TransitionID == "" {
		return statemachine.Result{}, fmt.Errorf("transition_id is empty")
	}
	if r.ClientID == "" {
		return statemachine.Result{}, fmt.Errorf("client_id is empty")
	}
	status := brokerstore.ClientStateTransitionUnknown
	err := s.db.Update(func(txn *badger.Txn) error {
		if _, err := txn.Get(transitionKey(r.TransitionID)); err == nil {
			status = brokerstore.ClientStateTransitionAlreadyApplied
			return nil
		} else if err != badger.ErrKeyNotFound {
			return err
		}

		current, err := lookupClientStateInTxn(txn, r.ClientID)
		if err != nil {
			return err
		}
		next := clientStateValue{ClientID: r.ClientID, StateEpoch: r.ToEpoch, Active: true, OwnerToken: r.OwnerToken}
		// 投递队列是 Session Center transition 的派生 projection。REPLACE 在 current 缺失时
		// 仍可重建当前 epoch fence；只有本地 active epoch 已经超过 FromEpoch 时才是 stale，
		// 这样 CONNECT 后实时投递不依赖后台 full sync 补偿。
		switch proto_session.ClientStateTransitionKind(r.Kind) {
		case proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE:
			if current != nil && current.Active && current.StateEpoch > r.ToEpoch {
				status = brokerstore.ClientStateTransitionStale
				return nil
			}
		case proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE:
			if current != nil && current.Active && current.StateEpoch != r.FromEpoch {
				status = brokerstore.ClientStateTransitionStale
				return nil
			}
			if err := deleteClientDeliveryState(txn, r.ClientID); err != nil {
				return err
			}
		case proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE:
			if current != nil && current.StateEpoch != r.FromEpoch {
				status = brokerstore.ClientStateTransitionStale
				return nil
			}
			next.StateEpoch = r.FromEpoch
			next.Active = false
			if err := deleteClientDeliveryState(txn, r.ClientID); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported client state transition kind %d", r.Kind)
		}

		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if err := txn.Set(clientStateKey(r.ClientID), raw); err != nil {
			return err
		}
		appliedRaw, err := json.Marshal(transitionApplyValue(r))
		if err != nil {
			return err
		}
		if err := txn.Set(transitionKey(r.TransitionID), appliedRaw); err != nil {
			return err
		}
		status = brokerstore.ClientStateTransitionApplied
		return nil
	})
	return statemachine.Result{Value: uint64(status)}, err
}

func (s *DeliveryStateMachine) updateDeleteClientState(req *updateRequest) (statemachine.Result, error) {
	r, err := decodeUpdateData[deleteClientStateRequest](req)
	if err != nil {
		return statemachine.Result{}, err
	}
	if r.ClientID == "" {
		return statemachine.Result{}, fmt.Errorf("client_id is empty")
	}
	err = s.db.Update(func(txn *badger.Txn) error {
		return deleteClientDeliveryState(txn, r.ClientID)
	})
	return statemachine.Result{}, err
}

func (s *DeliveryStateMachine) updateDeleteSharedTasks(req *updateRequest) (statemachine.Result, error) {
	r, err := decodeUpdateData[deleteSharedTasksRequest](req)
	if err != nil {
		return statemachine.Result{}, err
	}
	if r.ClientID == "" {
		return statemachine.Result{}, fmt.Errorf("client_id is empty")
	}
	if r.ShareGroup == "" {
		return statemachine.Result{}, fmt.Errorf("share_group is empty")
	}
	err = s.db.Update(func(txn *badger.Txn) error {
		return deleteClientSharedDeliveryTasks(txn, r.ClientID, r.ShareGroup)
	})
	return statemachine.Result{}, err
}

func (s *DeliveryStateMachine) updateAppendShareTask(req *updateRequest) (statemachine.Result, error) {
	r, err := decodeUpdateData[appendShareTaskRequest](req)
	if err != nil {
		return statemachine.Result{}, err
	}
	if r.ShareGroup == "" {
		return statemachine.Result{}, fmt.Errorf("share_group is empty")
	}
	taskUUID, err := uuid.Parse(r.TaskID)
	if err != nil {
		return statemachine.Result{}, err
	}
	status := r.Status
	if status == "" {
		status = sharedsubscription.TaskStatusPending
	}
	val, err := json.Marshal(shareTaskValue{
		ShareGroup:      r.ShareGroup,
		TopicFilter:     r.TopicFilter,
		MessageID:       r.MessageID,
		DeliveryQoS:     r.DeliveryQoS,
		PublishQoS:      r.PublishQoS,
		PublisherClient: r.PublisherClient,
		SubscriptionIDs: r.SubscriptionIDs,
		WinnerNoLocal:   r.WinnerNoLocal,
		WinnerRAP:       r.WinnerRAP,
		Status:          status,
		ProcessedByNode: r.ProcessedByNode,
		ProcessedAtNano: r.ProcessedAtNano,
		RollbackReason:  r.RollbackReason,
	})
	if err != nil {
		return statemachine.Result{}, err
	}
	taskBytes := [16]byte(taskUUID)
	key := shareTaskKey(r.ShareGroup, r.TSUnixNano, taskBytes)
	return statemachine.Result{}, s.db.Update(func(txn *badger.Txn) error {
		return txn.Set(key, val)
	})
}

func (s *DeliveryStateMachine) updateShareTaskStatus(req *updateRequest) (statemachine.Result, error) {
	r, err := decodeUpdateData[updateShareTaskStatusRequest](req)
	if err != nil {
		return statemachine.Result{}, err
	}
	if r.ShareGroup == "" {
		return statemachine.Result{}, fmt.Errorf("share_group is empty")
	}
	taskUUID, err := uuid.Parse(r.TaskID)
	if err != nil {
		return statemachine.Result{}, err
	}
	var updated bool
	err = s.db.Update(func(txn *badger.Txn) error {
		updated, err = updateShareTaskStatus(txn, r.ShareGroup, taskUUID, r.OldStatus, r.NewStatus, r.NowNano)
		return err
	})
	if updated {
		return statemachine.Result{Value: 1}, err
	}
	return statemachine.Result{}, err
}

// updateClaimShareTask 在一个 Badger 写事务内执行 pending 到 assigned 的条件转换。
// canonical 值与状态索引同时更新，因此崩溃后不会出现“已绑定但索引仍为 pending”
// 或“索引为 assigned 但缺少 assignee”的半状态。
func (s *DeliveryStateMachine) updateClaimShareTask(req *updateRequest) (statemachine.Result, error) {
	r, err := decodeUpdateData[claimShareTaskRequest](req)
	if err != nil {
		return statemachine.Result{}, err
	}
	taskID, err := uuid.Parse(r.TaskID)
	if err != nil {
		return statemachine.Result{}, err
	}
	if r.ShareGroup == "" || r.Assignment.ClientID == "" {
		return statemachine.Result{}, fmt.Errorf("share group and assignment client are required")
	}
	var applied bool
	err = s.db.Update(func(txn *badger.Txn) error {
		key, _, value, ok, findErr := findShareTask(txn, r.ShareGroup, taskID)
		if findErr != nil || !ok {
			return findErr
		}
		if value.Status != sharedsubscription.TaskStatusPending {
			return nil
		}
		value.Status = sharedsubscription.TaskStatusAssigned
		value.AssignedClientID = r.Assignment.ClientID
		value.AssignedOwnerNodeID = r.Assignment.OwnerNodeID
		value.DeliveryQoS = r.Assignment.DeliveryQoS
		value.SubscriptionIDs = r.Assignment.SubscriptionIDs
		value.WinnerNoLocal = r.Assignment.NoLocal
		value.WinnerRAP = r.Assignment.RAP
		value.ProcessedAtNano = r.NowNano
		raw, marshalErr := json.Marshal(value)
		if marshalErr != nil {
			return marshalErr
		}
		if setErr := txn.Set(key, raw); setErr != nil {
			return setErr
		}
		applied = true
		return nil
	})
	if applied {
		return statemachine.Result{Value: 1}, err
	}
	return statemachine.Result{}, err
}

// updateCompleteShareTask 在一个 Badger 写事务内严格完成 assigned 任务。
// clientID 是 fencing 条件的一部分，防止旧 consumer 或其他成员误完成该任务。
func (s *DeliveryStateMachine) updateCompleteShareTask(req *updateRequest) (statemachine.Result, error) {
	r, err := decodeUpdateData[completeShareTaskRequest](req)
	if err != nil {
		return statemachine.Result{}, err
	}
	taskID, err := uuid.Parse(r.TaskID)
	if err != nil {
		return statemachine.Result{}, err
	}
	err = s.db.Update(func(txn *badger.Txn) error {
		key, _, value, ok, findErr := findShareTask(txn, r.ShareGroup, taskID)
		if findErr != nil {
			return findErr
		}
		if !ok {
			return fmt.Errorf("shared task not found")
		}
		if value.AssignedClientID != r.ClientID {
			return fmt.Errorf("shared task assignee mismatch")
		}
		if value.Status == sharedsubscription.TaskStatusCompleted {
			return nil
		}
		if value.Status != sharedsubscription.TaskStatusAssigned {
			return fmt.Errorf("shared task is not assigned")
		}
		value.Status = sharedsubscription.TaskStatusCompleted
		value.ProcessedAtNano = r.NowNano
		raw, marshalErr := json.Marshal(value)
		if marshalErr != nil {
			return marshalErr
		}
		return txn.Set(key, raw)
	})
	return statemachine.Result{}, err
}

func (s *DeliveryStateMachine) updateRollbackShareGroupTask(req *updateRequest) (statemachine.Result, error) {
	r, err := decodeUpdateData[appendShareTaskRequest](req)
	if err != nil {
		return statemachine.Result{}, err
	}
	if r.ShareGroup == "" {
		return statemachine.Result{}, fmt.Errorf("share_group is empty")
	}
	err = s.db.Update(func(txn *badger.Txn) error {
		return rollbackShareTask(txn, r)
	})
	return statemachine.Result{}, err
}

func (s *DeliveryStateMachine) updateAppendShareGroupCursor(req *updateRequest) (statemachine.Result, error) {
	r, err := decodeUpdateData[appendShareGroupCursorRequest](req)
	if err != nil {
		return statemachine.Result{}, err
	}
	if r.ShareGroup == "" {
		return statemachine.Result{}, fmt.Errorf("share_group is empty")
	}
	val, err := json.Marshal(shareCursorValue{
		ShareGroup:          r.ShareGroup,
		LastProcessedTSNano: r.LastProcessedTSNano,
		LastProcessedTaskID: r.LastProcessedTaskID,
		LeaderNodeID:        r.LeaderNodeID,
		LastRenewalNano:     r.LastRenewalNano,
	})
	if err != nil {
		return statemachine.Result{}, err
	}
	key := shareCursorKey(r.ShareGroup)
	return statemachine.Result{}, s.db.Update(func(txn *badger.Txn) error {
		return txn.Set(key, val)
	})
}

func deleteDeliveryTasksThroughCursor(txn *badger.Txn, clientID string, lastTSUnixNano int64, lastTaskID string) error {
	taskUUID, err := uuid.Parse(lastTaskID)
	if err != nil {
		return err
	}
	lastTaskBytes := [16]byte(taskUUID)
	endKey := taskKey(clientID, lastTSUnixNano, lastTaskBytes)
	clientPrefix := taskKeyPrefix(clientID)

	for item := range clientTasks(txn, clientPrefix, clientPrefix) {
		key := item.KeyCopy(nil)
		if bytes.Compare(key, endKey) > 0 {
			break
		}
		if err := txn.Delete(key); err != nil {
			return err
		}
	}
	return nil
}

func deleteClientDeliveryState(txn *badger.Txn, clientID string) error {
	clientPrefix := taskKeyPrefix(clientID)

	for item := range clientTasks(txn, clientPrefix, clientPrefix) {
		key := item.KeyCopy(nil)
		if err := txn.Delete(key); err != nil {
			return err
		}
	}
	if err := txn.Delete(cursorKey(clientID)); err != nil && err != badger.ErrKeyNotFound {
		return err
	}
	return nil
}

func deliveryTaskExistsInTxn(txn *badger.Txn, clientID string, stateEpoch uint64, messageID string) (bool, error) {
	if clientID == "" || messageID == "" {
		return false, nil
	}
	clientPrefix := taskKeyPrefix(clientID)

	for item := range clientTasks(txn, clientPrefix, clientPrefix) {
		var tv taskValue
		if err := item.Value(func(val []byte) error {
			return json.Unmarshal(val, &tv)
		}); err != nil {
			return false, err
		}
		if tv.MessageID == messageID {
			if tv.StateEpoch != stateEpoch {
				continue
			}
			return true, nil
		}
	}
	return false, nil
}

func clientStateStaleInTxn(txn *badger.Txn, clientID string, expectedStateEpoch uint64) (bool, error) {
	state, err := lookupClientStateInTxn(txn, clientID)
	if err != nil {
		return false, err
	}
	if state == nil {
		return expectedStateEpoch != 0, nil
	}
	return !state.Active || state.StateEpoch != expectedStateEpoch, nil
}

func lookupClientStateInTxn(txn *badger.Txn, clientID string) (*clientStateValue, error) {
	item, err := txn.Get(clientStateKey(clientID))
	if err == badger.ErrKeyNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out clientStateValue
	if err := item.Value(func(val []byte) error {
		return json.Unmarshal(val, &out)
	}); err != nil {
		return nil, err
	}
	return &out, nil
}

func deleteClientSharedDeliveryTasks(txn *badger.Txn, clientID string, shareGroup string) error {
	clientPrefix := taskKeyPrefix(clientID)

	for item := range clientTasks(txn, clientPrefix, clientPrefix) {
		shouldDelete := false
		if err := item.Value(func(val []byte) error {
			var tv taskValue
			if err := json.Unmarshal(val, &tv); err != nil {
				return err
			}
			shouldDelete = tv.ShareGroup == shareGroup && tv.SharedTaskID != ""
			return nil
		}); err != nil {
			return err
		}
		if shouldDelete {
			key := item.KeyCopy(nil)
			if err := txn.Delete(key); err != nil {
				return err
			}
		}
	}
	return nil
}
