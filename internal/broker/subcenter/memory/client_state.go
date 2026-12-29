package memory

import (
	"context"
	"errors"

	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/BAN1ce/skyTree/proto/proto_topic"
)

// clientFenceMatchesLocked 要求 SUBSCRIBE/UNSUBSCRIBE 同时命中 OwnerToken 与 StateEpoch。
// StateEpoch 只标识逻辑 MQTT session，不标识网络连接；同一 session 的普通重连仅更新 OwnerToken。
func (t *MemorySubCenter) clientFenceMatchesLocked(clientID, ownerToken string, stateEpoch uint64) bool {
	state := t.clientStates[clientID]
	return state != nil &&
		state.active &&
		ownerToken != "" &&
		stateEpoch != 0 &&
		state.ownerToken == ownerToken &&
		state.stateEpoch == stateEpoch
}

// ApplyClientStateTransition 幂等应用 Session Center 生成的 durable transition。
//
// Session Center 是 CONNECT 的权威状态日志；订阅中心只是由同一条 transition 驱动的
// 派生 projection。projection 可能因 WAL 恢复、节点重启或历史版本缺口而缺失/落后，
// 因此 REPLACE 必须能重建当前 epoch fence；但如果本地已经有更高 active epoch，则必须
// 返回 stale，防止旧 transition 回滚 OwnerToken 或删除新会话订阅。
func (t *MemorySubCenter) ApplyClientStateTransition(
	_ context.Context,
	req *proto_topic.ApplyClientStateTransitionRequest,
) (*proto_topic.ApplyClientStateTransitionResponse, error) {
	if req == nil || req.GetTransition() == nil {
		return nil, errors.New("client state transition is required")
	}
	transition := req.GetTransition()
	if err := validateClientStateTransition(transition); err != nil {
		return nil, err
	}

	t.stateMux.Lock()
	defer t.stateMux.Unlock()

	current := t.clientStates[transition.GetClientID()]
	if status := t.transitionStatus(transition, current); status != nil {
		return status, nil
	}
	status := t.applyClientStateTransitionLocked(transition, current)
	if t.local && status == proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED {
		t.applyLocalModeLocked(req, current)
	}
	return transitionResponse(status), nil
}

func (t *MemorySubCenter) applyClientStateTransitionLocked(
	transition *proto_session.ClientStateTransition,
	current *protoClientState,
) proto_topic.ClientStateTransitionApplyStatus {
	switch transition.GetKind() {
	case proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE:
		sameSessionOwnerRotation := current != nil &&
			current.active &&
			transition.GetFromEpoch() == current.stateEpoch &&
			transition.GetToEpoch() == current.stateEpoch
		if sameSessionOwnerRotation {
			// 普通重连不创建新的逻辑 MQTT session。ACTIVATE 在 from=to=current 时只轮换
			// OwnerToken，保留订阅；durable TransitionID 使 leader 恢复可安全重放该 owner takeover。
			current.ownerToken = transition.GetOwnerToken()
			current.lastTransition = transition.GetTransitionID()
			current.lastCreatedAt = transition.GetCreatedAtUnixNano()
			return proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED
		}
		if transition.GetFromEpoch() != 0 || transition.GetToEpoch() == 0 {
			return proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE
		}
		if current != nil && current.active && current.stateEpoch > transition.GetToEpoch() {
			return proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE
		}
		// 即使投影缺少旧 fence，历史订阅索引也可能仍存在。首次激活在同一把锁下清理。
		if current == nil || !current.active || current.stateEpoch < transition.GetToEpoch() {
			t.removeClientSubscriptionsLocked(transition.GetClientID())
		}
		t.clientStates[transition.GetClientID()] = stateFromTransition(transition, true)
		return proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED

	case proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE:
		if transition.GetToEpoch() <= transition.GetFromEpoch() {
			return proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE
		}
		if current != nil && current.active && current.stateEpoch > transition.GetFromEpoch() {
			return proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE
		}
		// Clean Start 的 projection 边界就在此处：无论旧订阅是否仍在本投影内，
		// 都在同一把 stateMux 写锁下删除旧订阅并发布新 epoch/token。这样 CONNECT
		// 后实时投递可以直接使用新 fence，300 秒补偿只作为运维修复，不是正常上线链路。
		t.removeClientSubscriptionsLocked(transition.GetClientID())
		t.clientStates[transition.GetClientID()] = stateFromTransition(transition, true)
		return proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED

	case proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE:
		retireOwnerMatches := current != nil && transition.GetOwnerToken() == current.ownerToken
		if !transitionMatchesCurrent(transition, current) || !retireOwnerMatches {
			return proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE
		}
		t.removeClientSubscriptionsLocked(transition.GetClientID())
		t.clientStates[transition.GetClientID()] = &protoClientState{
			stateEpoch:     current.stateEpoch,
			lastTransition: transition.GetTransitionID(),
			lastCreatedAt:  transition.GetCreatedAtUnixNano(),
			active:         false,
		}
		return proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED
	default:
		return proto_topic.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE
	}
}

func validateClientStateTransition(transition *proto_session.ClientStateTransition) error {
	if transition.GetTransitionID() == "" {
		return errors.New("transition id is required")
	}
	if transition.GetClientID() == "" {
		return errors.New("client id is required")
	}
	if transition.GetKind() == proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_UNSPECIFIED {
		return errors.New("client state transition kind is required")
	}
	if transition.GetCreatedAtUnixNano() <= 0 {
		return errors.New("client state transition created at unix nano must be positive")
	}
	if transition.GetKind() != proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE &&
		transition.GetToEpoch() == 0 {
		return errors.New("to epoch is required")
	}
	if transition.GetKind() != proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE &&
		transition.GetOwnerToken() == "" {
		return errors.New("owner token is required")
	}
	return nil
}

func transitionMatchesCurrent(transition *proto_session.ClientStateTransition, current *protoClientState) bool {
	return current != nil && current.active && current.stateEpoch == transition.GetFromEpoch()
}

func stateFromTransition(transition *proto_session.ClientStateTransition, active bool) *protoClientState {
	return &protoClientState{
		ownerToken:     transition.GetOwnerToken(),
		stateEpoch:     transition.GetToEpoch(),
		lastTransition: transition.GetTransitionID(),
		lastCreatedAt:  transition.GetCreatedAtUnixNano(),
		active:         active,
	}
}

// transitionNotNewer 只接受严格更新的持久时间戳。
// TransitionID 只负责相同请求幂等，不能被当作顺序；相同时间戳的不同 transition 一律 stale，
// 避免字典序偶然决定是否回滚 OwnerToken 或清理订阅。
func transitionNotNewer(transition *proto_session.ClientStateTransition, current *protoClientState) bool {
	return transition.GetCreatedAtUnixNano() <= current.lastCreatedAt
}

func transitionResponse(status proto_topic.ClientStateTransitionApplyStatus) *proto_topic.ApplyClientStateTransitionResponse {
	return &proto_topic.ApplyClientStateTransitionResponse{Status: status}
}
