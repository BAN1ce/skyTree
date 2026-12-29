package memory

import (
	"context"
	"fmt"

	"github.com/BAN1ce/skyTree/proto/proto_session"
)

// openSessionForTest 仅为既有领域测试构造非零 epoch 的 session；生产代码不存在旧 CONNECT 写路径。
func (s *Core) openSessionForTest(
	ctx context.Context,
	request *proto_session.OpenSessionForConnectRequest,
) (*proto_session.OpenSessionForConnectResponse, error) {
	_ = ctx
	s.mux.Lock()
	defer s.mux.Unlock()
	clientID := request.GetClientID()
	if clientID == "" {
		return nil, fmt.Errorf("client id is required")
	}
	oldSession := s.sessions.GetSessions()[clientID]
	now := request.GetNowUnixNano()
	if now <= 0 {
		now = 1
	}
	if sessionExpired(oldSession, now) {
		s.retireSessionAuthorityLocked(clientID, oldSession, now)
		oldSession = nil
	}
	effective := cloneSession(oldSession)
	if effective == nil {
		s.sessions.StateSequence++
		effective = &proto_session.Session{ClientID: clientID, StateEpoch: s.sessions.StateSequence}
	}
	effective.WillMessage = cloneWillMessage(request.GetWillMessage())
	effective.SessionExpiryInterval = request.GetSessionExpiryInterval()
	effective.ExpireAtUnixNano = 0
	s.sessions.Sessions[clientID] = effective
	return &proto_session.OpenSessionForConnectResponse{
		OldSession: cloneSession(oldSession), OldSessionExists: oldSession != nil, Session: cloneSession(effective),
	}, nil
}

// takeOverSessionOwnerForTest 仅为既有领域测试设置 owner；生产 CONNECT 只能走原子 acquire。
func (s *Core) takeOverSessionOwnerForTest(
	ctx context.Context,
	request *proto_session.TakeOverSessionOwnerRequest,
) (*proto_session.TakeOverSessionOwnerResponse, error) {
	_ = ctx
	s.mux.Lock()
	defer s.mux.Unlock()
	if request == nil || request.GetOwner() == nil {
		return nil, fmt.Errorf("owner is required")
	}
	oldOwner := s.sessions.GetOwners()[request.GetOwner().GetClientID()]
	owner := cloneOwner(request.GetOwner())
	s.sessions.Owners[owner.GetClientID()] = owner
	return &proto_session.TakeOverSessionOwnerResponse{
		PreviousOwner: cloneOwner(oldOwner), PreviousOwnerExists: oldOwner != nil, Owner: cloneOwner(owner),
	}, nil
}
