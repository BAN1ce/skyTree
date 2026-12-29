package statemachine

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/sessioncenter/internal/pool"
	"github.com/BAN1ce/skyTree/internal/broker/sessioncenter/memory"
	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	dbsm "github.com/lni/dragonboat/v3/statemachine"
	"google.golang.org/protobuf/proto"
)

const stateMachineRequestTimeout = 5 * time.Second

// StateMachine 将 session center 日志请求应用到 memory.Core。
//
// 该状态机被 Raft 和本地 WAL 复用，负责请求校验、Update/Lookup 分发以及快照恢复。
type StateMachine struct {
	core  *memory.Core
	local bool
}

// NewStateMachine 创建 session center 状态机。
func NewStateMachine() *StateMachine {
	return &StateMachine{
		core: memory.NewCore(),
	}
}

// NewLocalStateMachine 将临时更新与持久写入复用同一个会话核心。
func NewLocalStateMachine(core *memory.Core) *StateMachine {
	return &StateMachine{core: core, local: true}
}

// ValidateUpdate 校验 SessionRequest 类型及其 protobuf payload，拒绝不可应用的日志命令。
func (s *StateMachine) ValidateUpdate(bytes []byte) error {
	rawReq := pool.RawRequest.Get()
	defer func() {
		pool.RawRequest.Put(rawReq)
	}()

	if err := proto.Unmarshal(bytes, rawReq); err != nil {
		return err
	}
	switch rawReq.GetType() {
	case proto_session.SessionRequestType_LOCAL_SESSION_COMMIT:
		if !s.local {
			return fmt.Errorf("local commit not permitted on Raft")
		}
		var update proto_session.LocalSessionCommit
		if err := proto.Unmarshal(rawReq.GetData(), &update); err != nil {
			return err
		}
		return memory.ValidateLocalCommit(&update)
	case proto_session.SessionRequestType_ACQUIRE_SESSION_STATE_FOR_CONNECT:
		req := &proto_session.AcquireSessionStateForConnectRequest{}
		if err := proto.Unmarshal(rawReq.GetData(), req); err != nil {
			return err
		}
		if req.GetNowUnixNano() <= 0 {
			return fmt.Errorf("now unix nano must be positive")
		}
		return nil
	case proto_session.SessionRequestType_DELETE_SESSION:
		return validateSessionPayload(rawReq.GetData(), pool.DeleteSessionRequest.Get(), pool.DeleteSessionRequest.Put)
	case proto_session.SessionRequestType_DELETE_EXPIRED_SESSIONS:
		req := &proto_session.DeleteExpiredSessionsRequest{}
		if err := proto.Unmarshal(rawReq.GetData(), req); err != nil {
			return err
		}
		if req.GetNowUnixNano() <= 0 {
			return fmt.Errorf("now unix nano must be positive")
		}
		return nil
	case proto_session.SessionRequestType_SAVE_OFFLINE_STATE:
		return validateSessionPayload(rawReq.GetData(), pool.UpdateSessionRequest.Get(), pool.UpdateSessionRequest.Put)
	case proto_session.SessionRequestType_REMOVE_OUTGOING_UNFINISHED:
		return validateSessionPayload(rawReq.GetData(), pool.RemoveOutgoingUnfinishedRequest.Get(), pool.RemoveOutgoingUnfinishedRequest.Put)
	case proto_session.SessionRequestType_UPSERT_INCOMING_UNFINISHED:
		return validateSessionPayload(rawReq.GetData(), pool.UpsertIncomingUnfinishedRequest.Get(), pool.UpsertIncomingUnfinishedRequest.Put)
	case proto_session.SessionRequestType_REMOVE_INCOMING_UNFINISHED:
		return validateSessionPayload(rawReq.GetData(), pool.RemoveIncomingUnfinishedRequest.Get(), pool.RemoveIncomingUnfinishedRequest.Put)
	case proto_session.SessionRequestType_COMMIT_OUTGOING_PROGRESS:
		return validateSessionPayload(rawReq.GetData(), &proto_session.CommitOutgoingProgressRequest{}, func(*proto_session.CommitOutgoingProgressRequest) {})
	default:
		return fmt.Errorf("invalid request type of session state: %s", rawReq.GetType())
	}
}

type resettableProtoMessage interface {
	proto.Message
	Reset()
}

func validateSessionPayload[T resettableProtoMessage](data []byte, req T, put func(T)) error {
	defer func() {
		put(req)
	}()
	return proto.Unmarshal(data, req)
}

// Update 将一条已提交 Raft/WAL 日志应用到 Session Center 内存核心。
func (s *StateMachine) Update(bytes []byte) (dbsm.Result, error) {
	var (
		rawReq      = pool.RawRequest.Get()
		result      = dbsm.Result{}
		err         error
		ctx, cancel = context.WithTimeout(context.Background(), stateMachineRequestTimeout)
	)

	defer func() {
		pool.RawRequest.Put(rawReq)
		cancel()
	}()

	if err := proto.Unmarshal(bytes, rawReq); err != nil {
		return result, err
	}

	switch rawReq.GetType() {
	case proto_session.SessionRequestType_LOCAL_SESSION_COMMIT:
		return result, s.applyLocalCommit(rawReq.GetData())
	case proto_session.SessionRequestType_ACQUIRE_SESSION_STATE_FOR_CONNECT:
		req := &proto_session.AcquireSessionStateForConnectRequest{}
		if err := proto.Unmarshal(rawReq.GetData(), req); err != nil {
			return result, err
		}
		// 一个 CONNECT 只写一条 Raft/WAL 日志，因此 session epoch、owner takeover 和
		// durable transition 要么共同可见，要么共同不可见，不会暴露中间态。
		response, e := s.core.AcquireSessionStateForConnect(ctx, req)
		if e != nil {
			// Pre-mutation validation failed; still must not fail IStateMachine.Update.
			if logger.Logger != nil {
				logger.Logger.Error().Err(e).Msg("acquire session state for connect rejected")
			}
			break
		}
		result.Data, err = proto.Marshal(response)
		if err != nil {
			if logger.Logger != nil {
				logger.Logger.Error().Err(err).Msg("marshal acquire session state response failed")
			}
			err = nil
		}

	case proto_session.SessionRequestType_DELETE_SESSION:
		req := pool.DeleteSessionRequest.Get()
		defer func() {
			pool.DeleteSessionRequest.Put(req)
		}()
		if err := proto.Unmarshal(rawReq.GetData(), req); err != nil {
			return result, err
		}
		err = s.core.DeleteSession(ctx, req)

	case proto_session.SessionRequestType_DELETE_EXPIRED_SESSIONS:
		req := &proto_session.DeleteExpiredSessionsRequest{}
		if err := proto.Unmarshal(rawReq.GetData(), req); err != nil {
			return result, err
		}
		response, e := s.core.DeleteExpiredSessions(ctx, req.GetNowUnixNano())
		err = e
		if err != nil {
			if logger.Logger != nil {
				logger.Logger.Error().Err(err).Msg("delete expired sessions failed")
			}
			err = nil
			break
		}
		result.Data, err = proto.Marshal(&proto_session.DeleteExpiredSessionsResponse{
			ClientIDs: response,
		})
		if err != nil {
			if logger.Logger != nil {
				logger.Logger.Error().Err(err).Msg("marshal delete expired sessions response failed")
			}
			err = nil
		}

	case proto_session.SessionRequestType_SAVE_OFFLINE_STATE:
		req := pool.UpdateSessionRequest.Get()
		defer func() {
			pool.UpdateSessionRequest.Put(req)
		}()
		if err := proto.Unmarshal(rawReq.GetData(), req); err != nil {
			return result, err
		}
		err = s.core.SaveOfflineState(ctx, req)

	case proto_session.SessionRequestType_REMOVE_OUTGOING_UNFINISHED:
		req := pool.RemoveOutgoingUnfinishedRequest.Get()
		defer func() {
			pool.RemoveOutgoingUnfinishedRequest.Put(req)
		}()
		if err := proto.Unmarshal(rawReq.GetData(), req); err != nil {
			return result, err
		}
		err = s.core.RemoveOutgoingUnfinished(ctx, req)

	case proto_session.SessionRequestType_UPSERT_INCOMING_UNFINISHED:
		req := pool.UpsertIncomingUnfinishedRequest.Get()
		defer func() {
			pool.UpsertIncomingUnfinishedRequest.Put(req)
		}()
		if err := proto.Unmarshal(rawReq.GetData(), req); err != nil {
			return result, err
		}
		err = s.core.UpsertIncomingUnfinished(ctx, req)

	case proto_session.SessionRequestType_REMOVE_INCOMING_UNFINISHED:
		req := pool.RemoveIncomingUnfinishedRequest.Get()
		defer func() {
			pool.RemoveIncomingUnfinishedRequest.Put(req)
		}()
		if err := proto.Unmarshal(rawReq.GetData(), req); err != nil {
			return result, err
		}
		err = s.core.RemoveIncomingUnfinished(ctx, req)

	case proto_session.SessionRequestType_COMMIT_OUTGOING_PROGRESS:
		req := &proto_session.CommitOutgoingProgressRequest{}
		if err := proto.Unmarshal(rawReq.GetData(), req); err != nil {
			return result, err
		}
		err = s.core.CommitOutgoingProgress(ctx, req)

	default:
		// Unknown types must not fail Update. Dragonboat treats a non-nil
		// IStateMachine.Update error as an unrecoverable replica failure.
		if logger.Logger != nil {
			logger.Logger.Error().Str("type", rawReq.GetType().String()).Msg("invalid session state request type")
		}
		return result, nil
	}

	if err != nil {
		// Domain failures are logged and returned as an empty result. They must
		// not be returned as Update errors, which would panic the replica.
		if logger.Logger != nil {
			logger.Logger.Error().Err(err).Msg("session state machine domain error")
		}
		return result, nil
	}
	return result, nil
}

// Lookup 在线性一致读边界内分发 session、owner 和兼容 transition 查询。
func (s *StateMachine) Lookup(i interface{}) (interface{}, error) {
	ctx, cancel := context.WithTimeout(context.Background(), stateMachineRequestTimeout)
	defer cancel()

	switch req := i.(type) {
	case *proto_session.ReadSessionRequest:
		return s.core.GetSession(ctx, req)
	case *proto_session.ReadSessionOwnerRequest:
		return s.core.GetSessionOwner(ctx, req)
	case *proto_session.ReadSessionOwnersRequest:
		return s.core.GetSessionOwners(ctx, req)
	default:
		logger.Logger.Error().Msg("invalid request type of session state")
		return nil, fmt.Errorf("invalid request type of session state")
	}
}

// SaveSnapshot 持久化 session center 权威状态。
func (s *StateMachine) SaveSnapshot(writer io.Writer, collection dbsm.ISnapshotFileCollection, i <-chan struct{}) error {
	_ = collection
	_ = i
	return s.core.WriteSnapshot(writer)
}

// RecoverFromSnapshot 恢复完整状态，使新 leader 能继续重放未完成 transition。
func (s *StateMachine) RecoverFromSnapshot(reader io.Reader, files []dbsm.SnapshotFile, i <-chan struct{}) error {
	_ = files
	_ = i
	return s.core.RecoverSnapshot(reader)
}

// Close 关闭无额外资源的 Session Center 状态机。
func (s *StateMachine) Close() error {
	return nil
}

func (s *StateMachine) applyLocalCommit(data []byte) error {
	if !s.local {
		return nil
	}
	var update proto_session.LocalSessionCommit
	if err := proto.Unmarshal(data, &update); err != nil {
		return err
	}
	return s.core.ApplyLocalCommit(&update)
}
