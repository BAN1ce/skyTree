package memory

import (
	"fmt"
	"math"

	pb "github.com/BAN1ce/skyTree/proto/proto_session"
)

// BeginLocalEpochRange 在重放结束后丢弃旧版遗留的临时连接，并计算新进程序号上限。
// 序号段以 WAL 持久化后才接收连接，避免进程重启复用旧投递记录的 epoch。
func (s *Core) BeginLocalEpochRange() (uint64, error) {
	s.mux.Lock()
	defer s.mux.Unlock()
	s.sessions.StateSequence = max(s.maxObservedStateEpochLocked(), s.localEpochLimit)
	for id, state := range s.sessions.Sessions {
		if state.GetSessionExpiryInterval() == 0 {
			delete(s.sessions.Sessions, id)
			delete(s.sessions.Owners, id)
		}
	}
	const size = uint64(1) << 40
	if s.sessions.StateSequence > math.MaxUint64-size {
		return 0, fmt.Errorf("local session epoch exhausted")
	}
	return s.sessions.StateSequence + size, nil
}

// LocalMode 返回连接是否存在、是否为持久会话和当前 owner，含尚未完成清理的离线会话。
func (s *Core) LocalMode(id string) (exists, persistent bool, owner string) {
	s.mux.RLock()
	defer s.mux.RUnlock()
	state := s.sessions.Sessions[id]
	return state != nil, state.GetSessionExpiryInterval() != 0, s.sessions.Owners[id].GetOwnerToken()
}

// PrepareLocalConnect 在单会话副本上执行原领域校验与接管，预留 epoch 但不提前发布新 owner。
// 调用方串行化同名写入，成功落盘后再安装结果。
func (s *Core) PrepareLocalConnect(req *pb.AcquireSessionStateForConnectRequest) (*pb.AcquireSessionStateForConnectResponse, error) {
	s.mux.Lock()
	defer s.mux.Unlock()
	id := req.GetClientID()
	work := NewCore()
	work.localEpochLimit = s.localEpochLimit
	work.sessions.StateSequence = s.sessions.StateSequence
	work.sessions.Sessions[id] = s.sessions.Sessions[id]
	work.sessions.Owners[id] = s.sessions.Owners[id]
	result, err := work.acquireSessionStateForConnect(req)
	if err != nil {
		return nil, err
	}
	s.sessions.StateSequence = work.sessions.StateSequence
	return result, nil
}

func ValidateLocalCommit(update *pb.LocalSessionCommit) error {
	if update.GetEpochLimit() != 0 {
		if update.Session != nil || update.Owner != nil {
			return fmt.Errorf("epoch reservation must not carry client state")
		}
		return nil
	}
	state := update.GetSession()
	owner := update.GetOwner()
	if state.GetClientID() == "" || state.GetSessionExpiryInterval() == 0 || state.GetStateEpoch() == 0 || owner.GetClientID() != state.GetClientID() || owner.GetOwnerToken() == "" {
		return fmt.Errorf("invalid durable session commit")
	}
	return nil
}

// ApplyLocalCommit 的入参由 WAL 反序列化，字段所有权转移给会话核心。
func (s *Core) ApplyLocalCommit(update *pb.LocalSessionCommit) error {
	if err := ValidateLocalCommit(update); err != nil {
		return err
	}
	s.mux.Lock()
	defer s.mux.Unlock()
	if limit := update.EpochLimit; limit != 0 {
		s.localEpochLimit = max(s.localEpochLimit, limit)
		return nil
	}
	state := update.Session
	s.sessions.Sessions[state.ClientID] = state
	s.sessions.Owners[state.ClientID] = update.Owner
	s.sessions.StateSequence = max(s.sessions.StateSequence, state.StateEpoch)
	return nil
}

// InstallTemporary 仅在旧持久会话的删除命令已落盘后发布同名临时会话。
func (s *Core) InstallTemporary(result *pb.AcquireSessionStateForConnectResponse) {
	s.mux.Lock()
	defer s.mux.Unlock()
	id := result.Session.ClientID
	s.sessions.Sessions[id] = cloneSession(result.Session)
	s.sessions.Owners[id] = cloneOwner(result.Owner)
}

func (s *Core) persistentSnapshotLocked() *pb.ClusterSessions {
	out := &pb.ClusterSessions{StateSequence: s.localEpochLimit, Sessions: map[string]*pb.Session{}, Owners: map[string]*pb.SessionOwner{}}
	for id, state := range s.sessions.Sessions {
		if state.GetSessionExpiryInterval() == 0 {
			continue
		}
		out.Sessions[id] = state
		if owner := s.sessions.Owners[id]; owner != nil {
			out.Owners[id] = owner
		}
	}
	return out
}
