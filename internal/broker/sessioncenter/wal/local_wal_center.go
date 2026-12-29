package wal

import (
	"context"
	"fmt"
	"hash/maphash"
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/sessioncenter/memory"
	"github.com/BAN1ce/skyTree/internal/broker/sessioncenter/statemachine"
	"github.com/BAN1ce/skyTree/internal/localstate/walsm"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/session"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"google.golang.org/protobuf/proto"
)

// LocalWALCenter 是 session.Center 的单节点持久化实现。
//
// 零过期会话只留在内存。同一客户端串行选择持久性，跨客户端仍能批量提交。
type LocalWALCenter struct {
	engine    *walsm.Engine
	live      *memory.Core
	seed      maphash.Seed
	clients   [512]sync.Mutex
	lifecycle sync.RWMutex
	demotion  sync.RWMutex
}

func (c *LocalWALCenter) lockClient(id string) func() {
	mu := &c.clients[maphash.String(c.seed, id)%uint64(len(c.clients))]
	mu.Lock()
	c.lifecycle.RLock()
	return func() { c.lifecycle.RUnlock(); mu.Unlock() }
}

var _ session.Center = (*LocalWALCenter)(nil)

// NewLocalWALCenter 创建单机 WAL 版 session center。
func NewLocalWALCenter(baseDir string, snapshotInterval time.Duration, snapshotEntries uint64) (*LocalWALCenter, error) {
	live := memory.NewCore()
	sm := statemachine.NewLocalStateMachine(live)
	engine, err := walsm.NewEngine(sm, walsm.Options{
		Name:             "session_center",
		BaseDir:          baseDir,
		SnapshotEntries:  snapshotEntries,
		SnapshotInterval: snapshotInterval,
	})
	if err != nil {
		return nil, err
	}
	center := &LocalWALCenter{engine: engine, live: live, seed: maphash.MakeSeed()}
	limit, err := live.BeginLocalEpochRange()
	if err == nil {
		err = center.commit(&proto_session.LocalSessionCommit{EpochLimit: limit})
	}
	if err != nil {
		_ = engine.Close()
		return nil, err
	}
	return center, nil
}

func (c *LocalWALCenter) commit(update *proto_session.LocalSessionCommit) error {
	data, err := statemachine.EncodeRequest(proto_session.SessionRequestType_LOCAL_SESSION_COMMIT, update.GetSession().GetClientID(), 0, update)
	if err != nil {
		return err
	}
	_, err = c.engine.Write(data)
	return err
}

// AcquireSessionStateForConnect 按本次 CONNECT 的有效过期时间选择存储，不依据 Clean Start。
func (c *LocalWALCenter) AcquireSessionStateForConnect(ctx context.Context, req *proto_session.AcquireSessionStateForConnectRequest) (*proto_session.AcquireSessionStateForConnectResponse, error) {
	if req == nil {
		return nil, fmt.Errorf("nil acquire session state request")
	}
	if req.NowUnixNano <= 0 {
		req = proto.Clone(req).(*proto_session.AcquireSessionStateForConnectRequest)
		req.NowUnixNano = time.Now().UnixNano()
	}
	id := req.ClientID
	defer c.lockClient(id)()
	_, persistent, owner := c.live.LocalMode(id)
	// 同一 owner 是命令重试。不能因为重复请求携带不同过期时间而改变原来的持久性。
	retry := owner != "" && owner == req.GetOwner().GetOwnerToken()
	if !persistent && (req.SessionExpiryInterval == 0 || retry) {
		if err := c.engine.Err(); err != nil {
			return nil, err
		}
		return c.live.AcquireSessionStateForConnect(ctx, req)
	}
	prepared, err := c.live.PrepareLocalConnect(req)
	if err != nil {
		return nil, err
	}
	if prepared.Session.SessionExpiryInterval == 0 {
		// 仅写旧持久会话删除记录。读者不能看到删除和发布临时 owner 之间的空档。
		c.demotion.Lock()
		defer c.demotion.Unlock()
		if err := c.deletePersistent(id); err != nil {
			return nil, err
		}
		c.live.InstallTemporary(prepared)
	} else {
		// 同一 epoch 从临时提升为持久时，必须同时记录之前未进 WAL 的 QoS 进度。
		if err := c.commit(&proto_session.LocalSessionCommit{Session: prepared.Session, Owner: prepared.Owner}); err != nil {
			return nil, err
		}
	}
	return prepared, nil
}

// Close 关闭本地 WAL 引擎并释放 Session Center 持久化资源。
func (c *LocalWALCenter) Close() error {
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()
	if c.engine == nil {
		return nil
	}
	return c.engine.Close()
}

// SaveOfflineState 零过期时只清理在线状态，不保存消息体和游标。
func (c *LocalWALCenter) SaveOfflineState(ctx context.Context, request *proto_session.SaveOfflineStateRequest) error {
	id := request.GetClientID()
	defer c.lockClient(id)()
	exists, persistent, owner := c.live.LocalMode(id)
	if !exists || (request.GetOwnerToken() != "" && request.GetOwnerToken() != owner) {
		return c.engine.Err()
	}
	if !persistent {
		if err := c.engine.Err(); err != nil {
			return err
		}
		if request.GetSessionExpiryInterval() != 0 {
			return fmt.Errorf("cannot extend a zero-expiry session at disconnect")
		}
		return c.live.SaveOfflineState(ctx, request)
	}
	if request.GetSessionExpiryInterval() == 0 {
		return c.deletePersistent(id)
	}
	data, err := statemachine.EncodeRequest(proto_session.SessionRequestType_SAVE_OFFLINE_STATE, id, 0, request)
	if err != nil {
		return err
	}
	_, err = c.engine.Write(data)
	return err
}

// RemoveOutgoingUnfinished 删除出站未完成消息。
func (c *LocalWALCenter) RemoveOutgoingUnfinished(ctx context.Context, request *proto_session.RemoveOutgoingUnfinishedRequest) error {
	defer c.lockClient(request.GetClientID())()
	_, persistent, _ := c.live.LocalMode(request.GetClientID())
	if !persistent {
		if err := c.engine.Err(); err != nil {
			return err
		}
		return c.live.RemoveOutgoingUnfinished(ctx, request)
	}
	updateBytes, err := statemachine.EncodeRequest(proto_session.SessionRequestType_REMOVE_OUTGOING_UNFINISHED, request.GetClientID(), 0, request)
	if err != nil {
		return err
	}
	_, err = c.engine.Write(updateBytes)
	return err
}

// UpsertIncomingUnfinished 按当前会话的持久性记录入站未完成消息。
func (c *LocalWALCenter) UpsertIncomingUnfinished(ctx context.Context, request *proto_session.UpsertIncomingUnfinishedRequest) error {
	defer c.lockClient(request.GetClientID())()
	exists, persistent, owner := c.live.LocalMode(request.GetClientID())
	if !persistent || (request.GetOwnerToken() != "" && request.GetOwnerToken() != owner) {
		if err := c.engine.Err(); err != nil {
			return err
		}
		if !exists {
			return nil
		}
		return c.live.UpsertIncomingUnfinished(ctx, request)
	}
	updateBytes, err := statemachine.EncodeRequest(proto_session.SessionRequestType_UPSERT_INCOMING_UNFINISHED, request.GetClientID(), 0, request)
	if err != nil {
		return err
	}
	_, err = c.engine.Write(updateBytes)
	return err
}

// RemoveIncomingUnfinished 删除入站未完成消息，保留 QoS 2 的消息与 owner 校验。
func (c *LocalWALCenter) RemoveIncomingUnfinished(ctx context.Context, request *proto_session.RemoveIncomingUnfinishedRequest) error {
	defer c.lockClient(request.GetClientID())()
	_, persistent, owner := c.live.LocalMode(request.GetClientID())
	if !persistent || (request.GetOwnerToken() != "" && request.GetOwnerToken() != owner) {
		if err := c.engine.Err(); err != nil {
			return err
		}
		return c.live.RemoveIncomingUnfinished(ctx, request)
	}
	updateBytes, err := statemachine.EncodeRequest(proto_session.SessionRequestType_REMOVE_INCOMING_UNFINISHED, request.GetClientID(), 0, request)
	if err != nil {
		return err
	}
	_, err = c.engine.Write(updateBytes)
	return err
}

// CommitOutgoingProgress 提交在线出站进度。
func (c *LocalWALCenter) CommitOutgoingProgress(ctx context.Context, request *proto_session.CommitOutgoingProgressRequest) error {
	defer c.lockClient(request.GetClientID())()
	_, persistent, owner := c.live.LocalMode(request.GetClientID())
	if !persistent || (request.GetOwnerToken() != "" && request.GetOwnerToken() != owner) {
		if err := c.engine.Err(); err != nil {
			return err
		}
		return c.live.CommitOutgoingProgress(ctx, request)
	}
	updateBytes, err := statemachine.EncodeRequest(proto_session.SessionRequestType_COMMIT_OUTGOING_PROGRESS, request.GetClientID(), 0, request)
	if err != nil {
		return err
	}
	_, err = c.engine.Write(updateBytes)
	return err
}

// DeleteSession 移除损坏的会话。
func (c *LocalWALCenter) DeleteSession(ctx context.Context, request *proto_session.DeleteSessionRequest) error {
	defer c.lockClient(request.GetClientID())()
	_, persistent, _ := c.live.LocalMode(request.GetClientID())
	if !persistent {
		if err := c.engine.Err(); err != nil {
			return err
		}
		return c.live.DeleteSession(ctx, request)
	}
	return c.deletePersistent(request.GetClientID())
}

func (c *LocalWALCenter) deletePersistent(id string) error {
	request := &proto_session.DeleteSessionRequest{ClientID: id}
	updateBytes, err := statemachine.EncodeRequest(proto_session.SessionRequestType_DELETE_SESSION, request.GetClientID(), 0, request)
	if err != nil {
		return err
	}
	_, err = c.engine.Write(updateBytes)
	return err
}

// DeleteExpiredSessions 通过本地 WAL 删除到期 session center 权威状态，并返回对应 ClientID。
// 派生状态清理由后台尽力执行；失败不影响后续 CONNECT。
func (c *LocalWALCenter) DeleteExpiredSessions(ctx context.Context, nowUnixNano int64) ([]string, error) {
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()
	if nowUnixNano <= 0 {
		nowUnixNano = time.Now().UnixNano()
	}
	request := &proto_session.DeleteExpiredSessionsRequest{NowUnixNano: nowUnixNano}
	updateBytes, err := statemachine.EncodeRequest(proto_session.SessionRequestType_DELETE_EXPIRED_SESSIONS, "", 0, request)
	if err != nil {
		return nil, err
	}
	res, err := c.engine.Write(updateBytes)
	if err != nil {
		return nil, err
	}
	resp := &proto_session.DeleteExpiredSessionsResponse{}
	if err := proto.Unmarshal(res.Data, resp); err != nil {
		return nil, err
	}
	return resp.GetClientIDs(), nil
}

// GetSession 从本地状态机读取逻辑 session。
func (c *LocalWALCenter) GetSession(ctx context.Context, request *proto_session.ReadSessionRequest) (*proto_session.ReadSessionResponse, error) {
	c.demotion.RLock()
	defer c.demotion.RUnlock()
	out, err := c.engine.Read(request)
	if err != nil {
		return nil, err
	}
	resp, ok := out.(*proto_session.ReadSessionResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", out)
	}
	return resp, nil
}

// GetSessionOwner 从本地状态机读取单个 session owner。
func (c *LocalWALCenter) GetSessionOwner(ctx context.Context, request *proto_session.ReadSessionOwnerRequest) (*proto_session.ReadSessionOwnerResponse, error) {
	c.demotion.RLock()
	defer c.demotion.RUnlock()
	out, err := c.engine.Read(request)
	if err != nil {
		return nil, err
	}
	resp, ok := out.(*proto_session.ReadSessionOwnerResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", out)
	}
	return resp, nil
}

// GetSessionOwners 从本地状态机批量读取 session owner。
func (c *LocalWALCenter) GetSessionOwners(ctx context.Context, request *proto_session.ReadSessionOwnersRequest) (*proto_session.ReadSessionOwnersResponse, error) {
	c.demotion.RLock()
	defer c.demotion.RUnlock()
	out, err := c.engine.Read(request)
	if err != nil {
		return nil, err
	}
	resp, ok := out.(*proto_session.ReadSessionOwnersResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", out)
	}
	return resp, nil
}

// TracksTemporaryQoS2 表示零过期的连接也能在同进程接管时保留入站握手，且不会写恢复日志。
func (*LocalWALCenter) TracksTemporaryQoS2() bool { return true }
