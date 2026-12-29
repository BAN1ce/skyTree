package memory

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"google.golang.org/protobuf/proto"
)

const neverExpireSessionInterval = ^uint32(0)

// Core 是 session center 的内存领域核心。
//
// 它同时维护 session payload 和 session owner，所有写入都在同一把锁下完成，
// 以保证 owner token fencing、离线状态保存和会话过期判断的一致性。
type Core struct {
	sessions        *proto_session.ClusterSessions
	localEpochLimit uint64 // 单机已落盘的预留上限，Raft 和普通内存实现为 0。
	mux             sync.RWMutex
}

// NewCore 创建空的 session center 内存核心。
func NewCore() *Core {
	return &Core{
		sessions: &proto_session.ClusterSessions{
			Sessions: make(map[string]*proto_session.Session),
			Owners:   make(map[string]*proto_session.SessionOwner),
		},
	}
}

// AcquireSessionStateForConnect 在一个临界区内完成逻辑 session 打开或替换、owner takeover
// 以及派生状态通知生成。
//
// 该方法是 Raft/WAL 单条日志的领域边界：调用方只有拿到同一次 apply 的响应，才能确认
// Session、OwnerToken 与 StateEpoch 彼此对应。StateEpoch 只表示逻辑 MQTT session，普通网络
// 重连仅更换 OwnerToken，不会推进 epoch。Transition 只是派生存储 best-effort 通知。
func (s *Core) AcquireSessionStateForConnect(
	ctx context.Context,
	request *proto_session.AcquireSessionStateForConnectRequest,
) (*proto_session.AcquireSessionStateForConnectResponse, error) {
	_ = ctx
	s.mux.Lock()
	defer s.mux.Unlock()

	return s.acquireSessionStateForConnect(request)
}

func (s *Core) SaveOfflineState(ctx context.Context, request *proto_session.SaveOfflineStateRequest) error {
	_ = ctx
	s.mux.Lock()
	defer s.mux.Unlock()

	return s.saveOfflineState(request)
}

func (s *Core) RemoveOutgoingUnfinished(ctx context.Context, request *proto_session.RemoveOutgoingUnfinishedRequest) error {
	_ = ctx
	s.mux.Lock()
	defer s.mux.Unlock()

	return s.removeOutgoingUnfinished(request)
}

func (s *Core) UpsertIncomingUnfinished(ctx context.Context, request *proto_session.UpsertIncomingUnfinishedRequest) error {
	_ = ctx
	s.mux.Lock()
	defer s.mux.Unlock()

	return s.upsertIncomingUnfinished(request)
}

func (s *Core) RemoveIncomingUnfinished(ctx context.Context, request *proto_session.RemoveIncomingUnfinishedRequest) error {
	_ = ctx
	s.mux.Lock()
	defer s.mux.Unlock()

	return s.removeIncomingUnfinished(request)
}

func (s *Core) CommitOutgoingProgress(ctx context.Context, request *proto_session.CommitOutgoingProgressRequest) error {
	_ = ctx
	s.mux.Lock()
	defer s.mux.Unlock()

	return s.commitOutgoingProgress(request)
}

// DeleteSession 将 corrupted session 原子转换为可恢复的 RETIRE transition。
func (s *Core) DeleteSession(ctx context.Context, request *proto_session.DeleteSessionRequest) error {
	_ = ctx
	s.mux.Lock()
	defer s.mux.Unlock()

	return s.deleteSession(request)
}

func (s *Core) GetSession(ctx context.Context, request *proto_session.ReadSessionRequest) (*proto_session.ReadSessionResponse, error) {
	_ = ctx
	s.mux.RLock()
	defer s.mux.RUnlock()

	session := s.sessions.GetSessions()[request.GetClientID()]
	if sessionExpired(session, requestNowUnixNano(request.GetNowUnixNano())) {
		session = nil
	}
	return &proto_session.ReadSessionResponse{
		Session: cloneSession(session),
		Exist:   session != nil,
	}, nil
}

func (s *Core) GetSessionOwner(ctx context.Context, request *proto_session.ReadSessionOwnerRequest) (*proto_session.ReadSessionOwnerResponse, error) {
	_ = ctx
	s.mux.RLock()
	defer s.mux.RUnlock()

	owner := s.sessions.GetOwners()[request.GetClientID()]
	return &proto_session.ReadSessionOwnerResponse{
		Owner: cloneOwner(owner),
		Exist: owner != nil,
	}, nil
}

func (s *Core) GetSessionOwners(ctx context.Context, request *proto_session.ReadSessionOwnersRequest) (*proto_session.ReadSessionOwnersResponse, error) {
	_ = ctx
	if len(request.GetClientIDs()) == 0 {
		return &proto_session.ReadSessionOwnersResponse{
			Items: []*proto_session.ReadSessionOwnerItem{},
		}, nil
	}

	s.mux.RLock()
	defer s.mux.RUnlock()

	seen := make(map[string]struct{}, len(request.GetClientIDs()))
	items := make([]*proto_session.ReadSessionOwnerItem, 0, len(request.GetClientIDs()))
	for _, clientID := range request.GetClientIDs() {
		if clientID == "" {
			continue
		}
		if _, ok := seen[clientID]; ok {
			continue
		}
		seen[clientID] = struct{}{}

		owner := s.sessions.GetOwners()[clientID]
		items = append(items, &proto_session.ReadSessionOwnerItem{
			ClientID: clientID,
			Owner:    cloneOwner(owner),
			Exist:    owner != nil,
		})
	}

	return &proto_session.ReadSessionOwnersResponse{
		Items: items,
	}, nil
}

// DeleteExpiredSessions 删除 session center 中已过期的权威 session/owner。
//
// 派生状态清理不再通过 cleanup job 阻塞 CONNECT；调用方拿到 ClientID 后可以尽力清理
// delivery/subscription 残留，失败也只能影响后台清理进度。
func (s *Core) DeleteExpiredSessions(ctx context.Context, nowUnixNano int64) ([]string, error) {
	_ = ctx
	if nowUnixNano <= 0 {
		return nil, fmt.Errorf("now unix nano must be positive")
	}
	s.mux.Lock()
	defer s.mux.Unlock()

	now := requestNowUnixNano(nowUnixNano)
	clientIDs := make([]string, 0)
	for clientID, sessionState := range s.sessions.GetSessions() {
		if !sessionExpired(sessionState, now) {
			continue
		}
		clientIDs = append(clientIDs, clientID)
	}
	sort.Strings(clientIDs)
	for _, clientID := range clientIDs {
		// 过期扫描只删除 session center 权威状态；旧派生状态依赖 epoch/token fencing
		// 与后台 reconcile，不再生成会阻塞 CONNECT 的 cleanup job。
		delete(s.sessions.Sessions, clientID)
		delete(s.sessions.Owners, clientID)
	}
	return clientIDs, nil
}

// retireSessionAuthorityLocked 删除指定 ClientID 的 session center 权威状态。
//
// 调用方必须持有 s.mux 写锁。旧派生状态不在此处同步删除，而是依赖 StateEpoch/OwnerToken
// fencing 防止被新连接使用，再交给后台 reconcile 尽力清理。
func (s *Core) retireSessionAuthorityLocked(clientID string, sessionState *proto_session.Session, nowUnixNano int64) {
	_ = sessionState
	_ = nowUnixNano
	// 降级一致模型下，过期/损坏 session 只删除 session owner。
	// 旧 subscription 与 delivery 由 epoch/token fencing 隔离，并由后台 reconcile 尽力清理。
	delete(s.sessions.Sessions, clientID)
	delete(s.sessions.Owners, clientID)
}

// acquireSessionStateForConnect 把 CONNECT 对 session、owner 和派生状态通知组合成一个原子决定。
//
// Session Center 是逻辑 MQTT session 的唯一权威状态日志：它分配 StateEpoch、接管 OwnerToken，
// 并生成可重放的 ClientStateTransition。订阅中心和投递队列只是派生 projection，必须通过
// 同一条 transition 幂等追上这里的权威状态；补偿 full sync 只用于运维修复，不是正常上线链路。
func (s *Core) acquireSessionStateForConnect(
	request *proto_session.AcquireSessionStateForConnectRequest,
) (*proto_session.AcquireSessionStateForConnectResponse, error) {
	if request == nil || request.GetClientID() == "" {
		return nil, fmt.Errorf("client id is required")
	}
	owner := request.GetOwner()
	if owner == nil {
		return nil, fmt.Errorf("owner is required")
	}
	clientID := request.GetClientID()
	if owner.GetClientID() != clientID {
		return nil, fmt.Errorf("owner client id does not match request client id")
	}
	if owner.GetOwnerToken() == "" {
		return nil, fmt.Errorf("owner token is required")
	}
	if request.GetNowUnixNano() <= 0 {
		return nil, fmt.Errorf("now unix nano must be positive")
	}
	now := request.GetNowUnixNano()
	oldSession := s.sessions.GetSessions()[clientID]
	oldOwner := s.sessions.GetOwners()[clientID]
	corruptedSession := oldSession != nil && oldSession.GetStateEpoch() == 0
	expiredSession := sessionExpired(oldSession, now)

	// A retried Dragonboat NoOP-session SyncPropose carries the same OwnerToken.
	// MQTT 5.0 session takeover is a different command: a new connection with a
	// new OwnerToken for the same ClientID. The same command must not allocate
	// another StateEpoch or emit a second REPLACE.
	if isSameOwnerConnectRetry(oldSession, oldOwner, request, corruptedSession, expiredSession) {
		return connectRetryResponse(oldSession, oldOwner)
	}

	newLogicalSession := oldSession == nil || request.GetCleanStart() || corruptedSession || expiredSession
	effective := cloneSession(oldSession)
	if effective == nil || request.GetCleanStart() || corruptedSession || expiredSession {
		effective = &proto_session.Session{ClientID: clientID}
	}
	if newLogicalSession {
		stateEpoch, err := s.allocateStateEpochLocked()
		if err != nil {
			return nil, err
		}
		effective.StateEpoch = stateEpoch
	}
	effective.ClientID = clientID
	effective.WillMessage = cloneWillMessage(request.GetWillMessage())
	effective.SessionExpiryInterval = request.GetSessionExpiryInterval()
	effective.ExpireAtUnixNano = 0

	newOwner := cloneOwner(owner)
	var transition *proto_session.ClientStateTransition
	if newLogicalSession {
		kind := proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE
		fromEpoch := uint64(0)
		if oldSession != nil && !corruptedSession {
			kind = proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE
			fromEpoch = oldSession.GetStateEpoch()
		}
		transition = newClientStateTransition(clientStateTransitionSpec{
			clientID:      clientID,
			kind:          kind,
			fromEpoch:     fromEpoch,
			toEpoch:       effective.GetStateEpoch(),
			ownerToken:    newOwner.GetOwnerToken(),
			createdAtNano: now,
		})
	} else {
		// 普通重连不推进 StateEpoch，但仍返回 owner 轮换通知。订阅中心用同一
		// epoch + 新 OwnerToken 更新当前连接的订阅权限。
		transition = newClientStateTransition(clientStateTransitionSpec{
			clientID:      clientID,
			kind:          proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE,
			fromEpoch:     effective.GetStateEpoch(),
			toEpoch:       effective.GetStateEpoch(),
			ownerToken:    newOwner.GetOwnerToken(),
			createdAtNano: now,
		})
	}
	effective.LastConnectTransition = cloneTransition(transition)
	s.sessions.Sessions[clientID] = effective
	s.sessions.Owners[clientID] = newOwner

	logger.Logger.Debug().
		Str("client", clientID).
		Uint64("state_epoch", effective.GetStateEpoch()).
		Bool("clean_start", request.GetCleanStart()).
		Bool("derived_state_notification", transition != nil).
		Msg("acquired session state and owner atomically")
	return &proto_session.AcquireSessionStateForConnectResponse{
		OldSession:          cloneSession(oldSession),
		OldSessionExists:    oldSession != nil,
		Session:             cloneSession(effective),
		PreviousOwner:       cloneOwner(oldOwner),
		PreviousOwnerExists: oldOwner != nil,
		Owner:               cloneOwner(newOwner),
		Transition:          cloneTransition(transition),
	}, nil
}

// allocateStateEpochLocked 分配严格大于所有持久 fence 的下一个 StateEpoch。
// 溢出时在修改 sequence、session 或 owner 前返回错误，保证 acquire 原子失败。
func (s *Core) allocateStateEpochLocked() (uint64, error) {
	maxEpoch := s.sessions.StateSequence
	// Raft 在同一条命令内推进序号。恢复旧快照时一次性校准，删除会话不回收序号。
	if s.localEpochLimit != 0 && maxEpoch >= s.localEpochLimit {
		return 0, fmt.Errorf("local session epoch range exhausted")
	}
	if maxEpoch == math.MaxUint64 {
		return 0, fmt.Errorf("state epoch exhausted")
	}
	next := maxEpoch + 1
	s.sessions.StateSequence = next
	return next, nil
}

func (s *Core) maxObservedStateEpochLocked() uint64 {
	maxEpoch := s.sessions.GetStateSequence()
	observe := func(epoch uint64) {
		if epoch > maxEpoch {
			maxEpoch = epoch
		}
	}
	for _, sessionState := range s.sessions.GetSessions() {
		observe(sessionState.GetStateEpoch())
	}
	return maxEpoch
}

type clientStateTransitionSpec struct {
	clientID      string
	kind          proto_session.ClientStateTransitionKind
	fromEpoch     uint64
	toEpoch       uint64
	ownerToken    string
	createdAtNano int64
}

// ErrLastConnectTransitionMissing is returned when a command looks like a
// retried CONNECT (same OwnerToken) but the session has no stored
// LastConnectTransition. Idempotency is defined by replaying that stored
// result; inventing a same-epoch ACTIVATE would hide a missing record and
// could skip a Clean Start that was never durably recorded.
var ErrLastConnectTransitionMissing = errors.New("last connect transition is missing")

// isSameOwnerConnectRetry is true only when the incoming command is the same
// MQTT connection as the stored owner, not a new takeover and not a new
// logical session. Corrupted or expired sessions are new logical sessions.
func isSameOwnerConnectRetry(
	oldSession *proto_session.Session,
	oldOwner *proto_session.SessionOwner,
	request *proto_session.AcquireSessionStateForConnectRequest,
	corruptedSession, expiredSession bool,
) bool {
	if request == nil || oldSession == nil || oldOwner == nil || corruptedSession || expiredSession {
		return false
	}
	owner := request.GetOwner()
	if owner == nil || owner.GetOwnerToken() == "" {
		return false
	}
	return oldOwner.GetOwnerToken() == owner.GetOwnerToken()
}

// connectRetryResponse returns the already-applied CONNECT result. The caller
// must have established that this is a same-OwnerToken retry. The stored
// LastConnectTransition is required; there is no compatibility path that
// synthesizes one.
func connectRetryResponse(
	sessionState *proto_session.Session,
	owner *proto_session.SessionOwner,
) (*proto_session.AcquireSessionStateForConnectResponse, error) {
	if sessionState == nil || owner == nil {
		return nil, ErrLastConnectTransitionMissing
	}
	transition := cloneTransition(sessionState.GetLastConnectTransition())
	if transition == nil {
		return nil, ErrLastConnectTransitionMissing
	}
	return &proto_session.AcquireSessionStateForConnectResponse{
		OldSession:          cloneSession(sessionState),
		OldSessionExists:    true,
		Session:             cloneSession(sessionState),
		PreviousOwner:       cloneOwner(owner),
		PreviousOwnerExists: true,
		Owner:               cloneOwner(owner),
		Transition:          transition,
	}, nil
}

// 同一连接重试复用标识。持久会话重连时 epoch 不变，须区分每次连接的所有者。
func newClientStateTransition(spec clientStateTransitionSpec) *proto_session.ClientStateTransition {
	id := fmt.Sprintf("%s/state/%020d/%s", spec.clientID, spec.toEpoch, spec.kind.String())
	if spec.fromEpoch == spec.toEpoch {
		id += "/" + spec.ownerToken
	}
	return &proto_session.ClientStateTransition{
		TransitionID:      id,
		ClientID:          spec.clientID,
		Kind:              spec.kind,
		FromEpoch:         spec.fromEpoch,
		ToEpoch:           spec.toEpoch,
		OwnerToken:        spec.ownerToken,
		CreatedAtUnixNano: spec.createdAtNano,
	}
}

func cloneTransition(transition *proto_session.ClientStateTransition) *proto_session.ClientStateTransition {
	if transition == nil {
		return nil
	}
	return proto.Clone(transition).(*proto_session.ClientStateTransition)
}

func (s *Core) saveOfflineState(request *proto_session.SaveOfflineStateRequest) error {
	clientID := request.GetClientID()
	if clientID == "" {
		return fmt.Errorf("client id is required")
	}
	if ownerToken := request.GetOwnerToken(); ownerToken != "" {
		owner := s.sessions.GetOwners()[clientID]
		if owner != nil && owner.GetOwnerToken() != ownerToken {
			logger.Logger.Warn().
				Str("client", clientID).
				Str("request_owner_token", ownerToken).
				Str("current_owner_token", owner.GetOwnerToken()).
				Msg("ignored stale offline session state")
			return nil
		}
	}

	sessionState := s.sessions.GetSessions()[clientID]
	sessionExpiryInterval := request.GetSessionExpiryInterval()
	if sessionExpiryInterval == 0 {
		// Session Expiry Interval=0 也是正式过期入口：原子生成 job，而不是直接删除 Session
		// 后由 client 生命周期代码分步清理订阅和 delivery。
		now := requestNowUnixNano(request.GetNowUnixNano())
		if sessionState == nil {
			sessionState = &proto_session.Session{ClientID: clientID, ExpireAtUnixNano: now}
		} else {
			sessionState.ExpireAtUnixNano = now
		}
		s.retireSessionAuthorityLocked(clientID, sessionState, now)
		return nil
	}
	if sessionState == nil {
		sessionState = &proto_session.Session{ClientID: clientID}
	}
	sessionState.ClientID = clientID
	sessionState.UnfinishedMessages = mergeOfflineUnfinishedMessages(
		sessionState.GetUnfinishedMessages(),
		request.GetUnfinishedMessages(),
	)
	sessionState.OutgoingReplayCursor = cloneOutgoingReplayCursor(request.GetOutgoingReplayCursor())
	sessionState.SessionExpiryInterval = sessionExpiryInterval
	sessionState.ExpireAtUnixNano = sessionExpiryDeadlineUnixNano(sessionExpiryInterval, requestNowUnixNano(request.GetNowUnixNano()))
	switch {
	case request.GetClearWill():
		sessionState.WillMessage = nil
	case request.GetWillMessage() != nil:
		sessionState.WillMessage = cloneWillMessage(request.GetWillMessage())
	}
	s.sessions.Sessions[clientID] = sessionState

	if owner := s.sessions.GetOwners()[clientID]; owner != nil {
		owner = cloneOwner(owner)
		owner.Online = false
		s.sessions.Owners[clientID] = owner
	}

	logger.Logger.Debug().
		Str("client", clientID).
		Int("unfinished_count", len(sessionState.GetUnfinishedMessages())).
		Bool("has_outgoing_replay_cursor", sessionState.GetOutgoingReplayCursor() != nil).
		Bool("clear_will", request.GetClearWill()).
		Msg("saved offline session state")
	return nil
}

func (s *Core) removeOutgoingUnfinished(request *proto_session.RemoveOutgoingUnfinishedRequest) error {
	clientID := request.GetClientID()
	if clientID == "" {
		return fmt.Errorf("client id is required")
	}
	messageID := request.GetMessageID()
	if messageID == "" {
		return fmt.Errorf("message id is required")
	}

	sessionState := s.sessions.GetSessions()[clientID]
	if sessionExpired(sessionState, requestNowUnixNano(request.GetNowUnixNano())) {
		delete(s.sessions.Sessions, clientID)
		delete(s.sessions.Owners, clientID)
		return nil
	}
	if sessionState == nil || len(sessionState.GetUnfinishedMessages()) == 0 {
		return nil
	}

	kept := make([]*proto_session.UnfinishedMessage, 0, len(sessionState.GetUnfinishedMessages()))
	for _, m := range sessionState.GetUnfinishedMessages() {
		if m == nil {
			continue
		}
		if m.GetIsOutgoing() && m.GetMessageID() == messageID {
			continue
		}
		kept = append(kept, proto.Clone(m).(*proto_session.UnfinishedMessage))
	}
	sessionState = cloneSession(sessionState)
	sessionState.UnfinishedMessages = kept
	s.sessions.Sessions[clientID] = sessionState
	return nil
}

// commitOutgoingProgress updates only the outgoing delivery progress of an online session:
// the QoS1 replay cursor and the outgoing (QoS2/retained) unfinished messages. It preserves
// incoming unfinished messages, the will, session expiry, and owner online state, so it is
// safe to call periodically while the client is connected. It never creates a session.
func (s *Core) commitOutgoingProgress(request *proto_session.CommitOutgoingProgressRequest) error {
	clientID := request.GetClientID()
	if clientID == "" {
		return fmt.Errorf("client id is required")
	}
	if !s.ownerTokenMatches(clientID, request.GetOwnerToken(), "ignored stale outgoing progress commit") {
		return nil
	}

	sessionState := s.sessions.GetSessions()[clientID]
	if sessionExpired(sessionState, requestNowUnixNano(request.GetNowUnixNano())) {
		delete(s.sessions.Sessions, clientID)
		delete(s.sessions.Owners, clientID)
		return nil
	}
	if sessionState == nil {
		// No persistent session to update (e.g. clean session). Nothing to commit.
		return nil
	}

	sessionState = cloneSession(sessionState)
	sessionState.ClientID = clientID
	// Replace only the outgoing portion; reuse the offline merge which keeps incoming entries
	// and overwrites outgoing ones with the supplied (outgoing-only) snapshot.
	sessionState.UnfinishedMessages = mergeOfflineUnfinishedMessages(
		sessionState.GetUnfinishedMessages(),
		request.GetUnfinishedMessages(),
	)
	sessionState.OutgoingReplayCursor = cloneOutgoingReplayCursor(request.GetOutgoingReplayCursor())
	s.sessions.Sessions[clientID] = sessionState
	return nil
}

func (s *Core) upsertIncomingUnfinished(request *proto_session.UpsertIncomingUnfinishedRequest) error {
	clientID := request.GetClientID()
	if clientID == "" {
		return fmt.Errorf("client id is required")
	}
	packetID := request.GetPacketID()
	if packetID == 0 {
		return fmt.Errorf("packet id is required")
	}
	if request.GetUnfinishedMessage() == nil {
		return fmt.Errorf("unfinished message is required")
	}
	if !s.ownerTokenMatches(clientID, request.GetOwnerToken(), "ignored stale incoming unfinished upsert") {
		return nil
	}

	sessionState := s.sessions.GetSessions()[clientID]
	if sessionExpired(sessionState, requestNowUnixNano(request.GetNowUnixNano())) {
		delete(s.sessions.Sessions, clientID)
		delete(s.sessions.Owners, clientID)
		sessionState = nil
	}
	if sessionState == nil {
		sessionState = &proto_session.Session{ClientID: clientID}
	}

	unfinished := proto.Clone(request.GetUnfinishedMessage()).(*proto_session.UnfinishedMessage)
	unfinished.PacketID = packetID
	unfinished.Qos = 2
	unfinished.State = proto_session.UnfinishedMessage_WAITING_PUBREL
	unfinished.IsOutgoing = false

	sessionState = cloneSession(sessionState)
	sessionState.ClientID = clientID
	sessionState.UnfinishedMessages = upsertIncomingUnfinishedMessage(sessionState.GetUnfinishedMessages(), unfinished)
	s.sessions.Sessions[clientID] = sessionState
	return nil
}

func (s *Core) removeIncomingUnfinished(request *proto_session.RemoveIncomingUnfinishedRequest) error {
	clientID := request.GetClientID()
	if clientID == "" {
		return fmt.Errorf("client id is required")
	}
	packetID := request.GetPacketID()
	if packetID == 0 {
		return fmt.Errorf("packet id is required")
	}
	if !s.ownerTokenMatches(clientID, request.GetOwnerToken(), "ignored stale incoming unfinished removal") {
		return nil
	}

	sessionState := s.sessions.GetSessions()[clientID]
	if sessionExpired(sessionState, requestNowUnixNano(request.GetNowUnixNano())) {
		delete(s.sessions.Sessions, clientID)
		delete(s.sessions.Owners, clientID)
		return nil
	}
	if sessionState == nil || len(sessionState.GetUnfinishedMessages()) == 0 {
		return nil
	}

	kept := make([]*proto_session.UnfinishedMessage, 0, len(sessionState.GetUnfinishedMessages()))
	for _, m := range sessionState.GetUnfinishedMessages() {
		if m == nil {
			continue
		}
		if !m.GetIsOutgoing() && m.GetPacketID() == packetID {
			continue
		}
		kept = append(kept, proto.Clone(m).(*proto_session.UnfinishedMessage))
	}
	sessionState = cloneSession(sessionState)
	sessionState.UnfinishedMessages = kept
	s.sessions.Sessions[clientID] = sessionState
	return nil
}

func (s *Core) ownerTokenMatches(clientID, ownerToken, staleMessage string) bool {
	if ownerToken == "" {
		return true
	}
	owner := s.sessions.GetOwners()[clientID]
	if owner == nil || owner.GetOwnerToken() == ownerToken {
		return true
	}
	logger.Logger.Warn().
		Str("client", clientID).
		Str("request_owner_token", ownerToken).
		Str("current_owner_token", owner.GetOwnerToken()).
		Msg(staleMessage)
	return false
}

func requestNowUnixNano(now int64) int64 {
	if now > 0 {
		return now
	}
	// Raft/WAL apply 不得读取本地时钟，否则不同副本会生成不同状态。旧请求缺少时间时使用
	// 稳定下界仅维持非时间敏感操作的兼容；所有新写路径必须在写日志前填入显式时间。
	return 1
}

func sessionExpired(session *proto_session.Session, now int64) bool {
	if session == nil {
		return false
	}
	expireAt := session.GetExpireAtUnixNano()
	return expireAt > 0 && now >= expireAt
}

func sessionExpiryDeadlineUnixNano(interval uint32, now int64) int64 {
	if interval == 0 || interval == neverExpireSessionInterval {
		return 0
	}
	return now + int64(interval)*int64(time.Second)
}

func (s *Core) deleteSession(request *proto_session.DeleteSessionRequest) error {
	clientID := request.GetClientID()
	if clientID == "" {
		return fmt.Errorf("client id is required")
	}
	sessionState := s.sessions.GetSessions()[clientID]
	if sessionState == nil {
		return nil
	}
	// corrupted-session 不能直接丢弃派生状态恢复线索。它与 expiry 共用 RETIRE transition，
	// ExpectedStateEpoch 把清理限制在当前逻辑 session；旧 transition 即使延迟重放也不能
	// 删除后来创建的新 epoch。createdAt 使用日志内稳定的 0，避免 Raft apply 读取本地时钟。
	s.retireSessionAuthorityLocked(clientID, sessionState, 0)
	logger.Logger.Debug().Str("client", clientID).Msg("retired corrupted session")
	return nil
}

// WriteSnapshot serializes current sessions into writer.
func (s *Core) WriteSnapshot(writer io.Writer) error {
	s.mux.RLock()
	defer s.mux.RUnlock()

	sessions := s.sessions
	if s.localEpochLimit != 0 {
		sessions = s.persistentSnapshotLocked()
	}
	data, err := (proto.MarshalOptions{Deterministic: true}).Marshal(sessions)
	if err != nil {
		return err
	}
	_, err = writer.Write(data)
	return err
}

// RecoverSnapshot 从 reader 恢复 session、owner 和序列。
func (s *Core) RecoverSnapshot(reader io.Reader) error {
	data, err := io.ReadAll(reader)
	if err != nil {
		return err
	}

	s.mux.Lock()
	defer s.mux.Unlock()

	s.sessions = &proto_session.ClusterSessions{}
	if err := proto.Unmarshal(data, s.sessions); err != nil {
		return err
	}
	if s.sessions.Sessions == nil {
		s.sessions.Sessions = make(map[string]*proto_session.Session)
	}
	if s.sessions.Owners == nil {
		s.sessions.Owners = make(map[string]*proto_session.SessionOwner)
	}
	s.sessions.StateSequence = s.maxObservedStateEpochLocked()
	return nil
}

func cloneSession(in *proto_session.Session) *proto_session.Session {
	if in == nil {
		return nil
	}
	return proto.Clone(in).(*proto_session.Session)
}

func cloneOwner(in *proto_session.SessionOwner) *proto_session.SessionOwner {
	if in == nil {
		return nil
	}
	return proto.Clone(in).(*proto_session.SessionOwner)
}

func cloneWillMessage(in *proto_session.WillMessage) *proto_session.WillMessage {
	if in == nil {
		return nil
	}
	return proto.Clone(in).(*proto_session.WillMessage)
}

func cloneOutgoingReplayCursor(in *proto_session.OutgoingReplayCursor) *proto_session.OutgoingReplayCursor {
	if in == nil {
		return nil
	}
	return proto.Clone(in).(*proto_session.OutgoingReplayCursor)
}

func cloneUnfinishedMessages(in []*proto_session.UnfinishedMessage) []*proto_session.UnfinishedMessage {
	if in == nil {
		return nil
	}
	out := make([]*proto_session.UnfinishedMessage, 0, len(in))
	for _, msg := range in {
		if msg == nil {
			continue
		}
		out = append(out, proto.Clone(msg).(*proto_session.UnfinishedMessage))
	}
	return out
}

func mergeOfflineUnfinishedMessages(
	existing []*proto_session.UnfinishedMessage,
	offline []*proto_session.UnfinishedMessage,
) []*proto_session.UnfinishedMessage {
	out := make([]*proto_session.UnfinishedMessage, 0, len(existing)+len(offline))
	offlineIncoming := make(map[uint32]struct{})
	for _, msg := range offline {
		if msg == nil || msg.GetIsOutgoing() {
			continue
		}
		offlineIncoming[msg.GetPacketID()] = struct{}{}
	}
	for _, msg := range existing {
		if msg == nil || msg.GetIsOutgoing() {
			continue
		}
		if _, replaced := offlineIncoming[msg.GetPacketID()]; replaced {
			continue
		}
		out = append(out, proto.Clone(msg).(*proto_session.UnfinishedMessage))
	}
	for _, msg := range offline {
		if msg == nil {
			continue
		}
		out = append(out, proto.Clone(msg).(*proto_session.UnfinishedMessage))
	}
	return out
}

func upsertIncomingUnfinishedMessage(
	messages []*proto_session.UnfinishedMessage,
	unfinished *proto_session.UnfinishedMessage,
) []*proto_session.UnfinishedMessage {
	out := make([]*proto_session.UnfinishedMessage, 0, len(messages)+1)
	for _, msg := range messages {
		if msg == nil {
			continue
		}
		if !msg.GetIsOutgoing() && msg.GetPacketID() == unfinished.GetPacketID() {
			continue
		}
		out = append(out, proto.Clone(msg).(*proto_session.UnfinishedMessage))
	}
	out = append(out, proto.Clone(unfinished).(*proto_session.UnfinishedMessage))
	return out
}
