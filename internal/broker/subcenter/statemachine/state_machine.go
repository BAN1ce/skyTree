package statemachine

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/subcenter/memory"
	"github.com/BAN1ce/skyTree/logger"
	proto2 "github.com/BAN1ce/skyTree/proto/proto_topic"
	dbsm "github.com/lni/dragonboat/v3/statemachine"
	"google.golang.org/protobuf/proto"
)

// StateMachine 将订阅中心写请求应用到内存中心，并为 WAL/Raft 提供快照能力。
type StateMachine struct {
	center *memory.MemorySubCenter
}

const subCenterStateMachineTimeout = 3 * time.Second

var protoMarshal = proto.Marshal

// NewStateMachine 创建订阅中心状态机。
func NewStateMachine() *StateMachine {
	return &StateMachine{
		center: memory.NewMemorySubCenter(),
	}
}

// NewLocalStateMachine 让单机临时订阅与持久命令共用同一棵匹配树。
func NewLocalStateMachine(center *memory.MemorySubCenter) *StateMachine {
	return &StateMachine{center: center}
}

func (t *StateMachine) ValidateUpdate(bytes []byte) error {
	req := new(proto2.UpdateRequest)
	if err := proto.Unmarshal(bytes, req); err != nil {
		return err
	}
	switch req.Type {
	case proto2.TopicRequestType_Sub:
		subReq := new(proto2.SubRequest)
		return proto.Unmarshal(req.Data, subReq)
	case proto2.TopicRequestType_UnSub:
		unSubReq := new(proto2.UnSubRequest)
		return proto.Unmarshal(req.Data, unSubReq)
	case proto2.TopicRequestType_DeleteClient:
		deleteClientReq := new(proto2.DeleteClientRequest)
		return proto.Unmarshal(req.Data, deleteClientReq)
	case proto2.TopicRequestType_DeleteTopic:
		deleteTopicReq := new(proto2.DeleteTopicRequest)
		return proto.Unmarshal(req.Data, deleteTopicReq)
	case proto2.TopicRequestType_ApplyClientStateTransition:
		transitionReq := new(proto2.ApplyClientStateTransitionRequest)
		return proto.Unmarshal(req.Data, transitionReq)
	default:
		return fmt.Errorf("unknown request type")
	}
}

// Update 处理订阅中心写请求，并把业务响应封装到 UpdateResponse 中返回。
func (t *StateMachine) Update(bytes []byte) (dbsm.Result, error) {
	var (
		req    = new(proto2.UpdateRequest)
		result = dbsm.Result{}
		err    error
		resp   = &proto2.UpdateResponse{
			RequestID: "",
			Type:      0,
		}
		ctx, cancel = context.WithTimeout(context.Background(), subCenterStateMachineTimeout)
	)
	defer cancel()

	if err := proto.Unmarshal(bytes, req); err != nil {
		return result, err
	}
	resp.RequestID = req.RequestID
	resp.Type = req.Type

	switch req.Type {
	case proto2.TopicRequestType_Sub:
		subReq := new(proto2.SubRequest)
		if err := proto.Unmarshal(req.Data, subReq); err != nil {
			return result, err
		}
		subResp, e := t.center.CreateSub(ctx, subReq)
		err = e
		resp.Data = marshalAppliedPayload(subResp, "sub response")

	case proto2.TopicRequestType_UnSub:
		unSubReq := new(proto2.UnSubRequest)
		if err := proto.Unmarshal(req.Data, unSubReq); err != nil {
			return result, err
		}
		unSubResp, e := t.center.DeleteSub(ctx, unSubReq)
		err = e
		resp.Data = marshalAppliedPayload(unSubResp, "unsub response")

	case proto2.TopicRequestType_DeleteClient:
		deleteClientReq := new(proto2.DeleteClientRequest)
		if err := proto.Unmarshal(req.Data, deleteClientReq); err != nil {
			return result, err
		}
		deleteClientResp, e := t.center.DeleteClient(ctx, deleteClientReq)
		err = e
		resp.Data = marshalAppliedPayload(deleteClientResp, "delete client response")

	case proto2.TopicRequestType_DeleteTopic:
		deleteTopicReq := new(proto2.DeleteTopicRequest)
		if err := proto.Unmarshal(req.Data, deleteTopicReq); err != nil {
			return result, err
		}
		deleteTopicResp, e := t.center.DeleteTopic(ctx, deleteTopicReq)
		err = e
		resp.Data = marshalAppliedPayload(deleteTopicResp, "delete topic response")

	case proto2.TopicRequestType_ApplyClientStateTransition:
		transitionReq := new(proto2.ApplyClientStateTransitionRequest)
		if err := proto.Unmarshal(req.Data, transitionReq); err != nil {
			return result, err
		}
		transitionResp, applyErr := t.center.ApplyClientStateTransition(ctx, transitionReq)
		err = applyErr
		resp.Data = marshalAppliedPayload(transitionResp, "client state transition response")

	default:
		// Unknown types must not fail Update. Dragonboat treats a non-nil
		// IStateMachine.Update error as an unrecoverable replica failure.
		if logger.Logger != nil {
			logger.Logger.Error().Str("type", req.Type.String()).Msg("invalid subcenter request type")
		}
		return result, nil
	}

	if err != nil {
		// Domain failures stay in the response payload when present. They must
		// not be returned as Update errors after memory may already have changed.
		if logger.Logger != nil {
			logger.Logger.Error().Err(err).Msg("subcenter state machine domain error")
		}
	}

	b, marshalErr := protoMarshal(resp)
	if marshalErr != nil {
		// The command has already been applied. Failing Update would panic the replica.
		if logger.Logger != nil {
			logger.Logger.Error().Err(marshalErr).Msg("marshal subcenter update response failed")
		}
		return result, nil
	}
	result.Data = b
	return result, nil
}

// marshalAppliedPayload encodes a response after the memory mutation has already
// run. Marshal failures are logged and omitted from the Raft result; they must
// not become IStateMachine.Update errors.
func marshalAppliedPayload(msg proto.Message, label string) []byte {
	if msg == nil {
		return nil
	}
	b, err := protoMarshal(msg)
	if err != nil {
		if logger.Logger != nil {
			logger.Logger.Error().Err(err).Str("payload", label).Msg("marshal subcenter applied payload failed")
		}
		return nil
	}
	return b
}

// Lookup 处理订阅中心只读查询。
func (t *StateMachine) Lookup(i interface{}) (interface{}, error) {
	ctx, cancel := context.WithTimeout(context.Background(), subCenterStateMachineTimeout)
	defer cancel()

	switch req := i.(type) {
	case *proto2.GetAllMatchTopicsRequest:
		return t.center.GetAllMatchTopics(ctx, req)
	case *proto2.GetAllMatchTopicsForWildTopicRequest:
		return t.center.GetAllMatchTopicsForWildTopic(ctx, req)
	case *proto2.GetAllSubTopicClientRequest:
		return t.center.GetAllMatchClient(ctx, req)
	case *proto2.GetAllMatchClientV2Request:
		return t.center.GetAllMatchClientV2(ctx, req)
	case *proto2.GetSubTreeRequest:
		return t.center.GetSubTree(ctx, req)
	case *proto2.GetClientSubscriptionsRequest:
		return t.center.GetClientSubscriptions(ctx, req)
	case *proto2.GetShareGroupMembersRequest:
		return t.center.GetShareGroupMembers(ctx, req)
	default:
		return nil, fmt.Errorf("unknown request type")
	}
}

// SaveSnapshot 保存订阅中心快照。
func (t *StateMachine) SaveSnapshot(writer io.Writer, collection dbsm.ISnapshotFileCollection, i <-chan struct{}) error {
	_ = collection
	_ = i
	return t.center.WriteSnapshot(writer)
}

// RecoverFromSnapshot 从快照恢复订阅中心状态。
func (t *StateMachine) RecoverFromSnapshot(reader io.Reader, files []dbsm.SnapshotFile, i <-chan struct{}) error {
	_ = files
	_ = i
	return t.center.RecoverSnapshot(reader)
}

// Close 关闭状态机；当前没有额外资源需要释放。
func (t *StateMachine) Close() error {
	return nil
}
