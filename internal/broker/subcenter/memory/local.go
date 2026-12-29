package memory

import (
	"github.com/BAN1ce/skyTree/proto/proto_session"
	pb "github.com/BAN1ce/skyTree/proto/proto_topic"
)

// NewLocalCenter 创建按会话过期时间区分持久性的单机订阅树。
func NewLocalCenter() *MemorySubCenter {
	c := NewMemorySubCenter()
	c.local = true
	c.replayingLocal = true
	return c
}

// FinishReplay 在单机 WAL 重放完成、对外提供服务前调用。
func (t *MemorySubCenter) FinishReplay() {
	t.stateMux.Lock()
	defer t.stateMux.Unlock()
	t.replayingLocal = false
}

// PersistentOwner 只允许当前持久会话的有效 owner 产生订阅日志。
func (t *MemorySubCenter) PersistentOwner(id, owner string, epoch uint64) bool {
	t.stateMux.RLock()
	defer t.stateMux.RUnlock()
	return t.clientFenceMatchesLocked(id, owner, epoch) && !t.clientStates[id].temporary
}

// LocalSession 返回当前 epoch 及其是否为临时会话。非活动客户端的 epoch 为零。
func (t *MemorySubCenter) LocalSession(id string) (epoch uint64, temporary bool) {
	t.stateMux.RLock()
	defer t.stateMux.RUnlock()
	if state := t.clientStates[id]; state != nil && state.active {
		return state.stateEpoch, state.temporary
	}
	return 0, false
}

// LocalTransitionStatus 在同一客户端的写锁内判断迟到或重复命令，避免把临时状态下拒绝的命令记入 WAL。
func (t *MemorySubCenter) LocalTransitionStatus(tr *proto_session.ClientStateTransition) *pb.ApplyClientStateTransitionResponse {
	t.stateMux.RLock()
	defer t.stateMux.RUnlock()
	return t.transitionStatus(tr, t.clientStates[tr.GetClientID()])
}

func (t *MemorySubCenter) transitionStatus(tr *proto_session.ClientStateTransition, current *protoClientState) *pb.ApplyClientStateTransitionResponse {
	if current != nil {
		// 旧 CONNECT 日志的同 epoch 接管可能复用 ACTIVATE 标识。单机还需核对 owner，
		// 否则新连接无法接管，也无法将订阅在临时与持久之间切换。
		rotation := t.local && tr.GetKind() == proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE &&
			current.active && tr.GetToEpoch() == current.stateEpoch && tr.GetOwnerToken() != current.ownerToken
		if current.lastTransition == tr.GetTransitionID() && !rotation {
			return transitionResponse(pb.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_ALREADY_APPLIED)
		}
		if transitionNotNewer(tr, current) {
			return transitionResponse(pb.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE)
		}
	}
	return nil
}

func (t *MemorySubCenter) durableShard(core *pb.SubCore) (*pb.SubCore, error) {
	var out *SubCore
	for id, subs := range core.GetClients().GetClients() {
		if state := t.clientStates[id]; state == nil || state.temporary || !state.active {
			continue
		}
		for _, opt := range subs.GetTopics() {
			if out == nil {
				out = NewSubCoreFromProto(&pb.SubCore{
					Root:    &pb.TopicSubTree{TreeRoot: &pb.TreeNode{TopicSection: "/", Topic: "/", ChildNode: map[string]*pb.TreeNode{}}},
					Clients: &pb.ClientManager{Clients: map[string]*pb.ClientSubTopic{}},
				})
			}
			if err := out.createSub(id, opt); err != nil {
				return nil, err
			}
		}
	}
	if out == nil {
		return nil, nil
	}
	return out.core, nil
}

func (t *MemorySubCenter) applyLocalModeLocked(req *pb.ApplyClientStateTransitionRequest, previous *protoClientState) {
	tr := req.GetTransition()
	state := t.clientStates[tr.ClientID]
	state.temporary = req.GetExpireOnDisconnect() || (previous != nil && previous.temporary && !state.active)
	if !t.replayingLocal {
		return
	}
	if state.temporary {
		// 旧持久会话切换到零过期后，仅在线接管期间保留其订阅，不能随 WAL 复活。
		t.removeClientSubscriptionsLocked(tr.ClientID)
		delete(t.clientStates, tr.ClientID)
		return
	}
	if promoted := req.GetPromotedSubscriptions(); promoted != nil {
		options := make([]*pb.SubOption, 0, len(promoted.Topics))
		for _, opt := range promoted.Topics {
			options = append(options, opt)
		}
		_, _ = t.createSubLocked(&pb.SubRequest{ClientID: tr.ClientID, OwnerToken: state.ownerToken, StateEpoch: state.stateEpoch, Topics: options})
	}
}

// FilterRecoveredClients 在接受连接前用会话中心的恢复结果核对订阅。
// 兼容旧版的零过期记录，也覆盖会话删除已落盘、订阅清理尚未执行时退出的情况。
func (t *MemorySubCenter) FilterRecoveredClients(keep func(string, uint64) (bool, error)) error {
	t.stateMux.Lock()
	defer t.stateMux.Unlock()
	for id, state := range t.clientStates {
		if !state.active {
			continue
		}
		valid, err := keep(id, state.stateEpoch)
		if err != nil {
			return err
		}
		if !valid {
			t.removeClientSubscriptionsLocked(id)
			delete(t.clientStates, id)
		}
	}
	return nil
}
