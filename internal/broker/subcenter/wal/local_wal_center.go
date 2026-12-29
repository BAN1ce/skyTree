package wal

import (
	"context"
	"fmt"
	"hash/maphash"
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/subcenter/memory"
	"github.com/BAN1ce/skyTree/internal/broker/subcenter/statemachine"
	"github.com/BAN1ce/skyTree/internal/localstate/walsm"
	subscription "github.com/BAN1ce/skyTree/pkg/brokerapi/subscription"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	proto "github.com/BAN1ce/skyTree/proto/proto_topic"
	pb "google.golang.org/protobuf/proto"
)

// LocalWALCenter 是 subscription.Center 的单机持久化实现。
// 临时会话和持久会话共用匹配树，只有持久状态变更进入 WAL。
type LocalWALCenter struct {
	engine *walsm.Engine
	live   *memory.MemorySubCenter
	// 同一客户端的模式选择、owner 变更和写入有序，不同客户端仍可合并刷盘。
	clients [256]sync.Mutex
	seed    maphash.Seed
	gate    sync.RWMutex
}

var _ subscription.Center = (*LocalWALCenter)(nil)

// NewLocalWALCenter 创建单机 WAL 订阅中心。
func NewLocalWALCenter(baseDir string, snapshotInterval time.Duration, snapshotEntries uint64) (*LocalWALCenter, error) {
	live := memory.NewLocalCenter()
	sm := statemachine.NewLocalStateMachine(live)
	engine, err := walsm.NewEngine(sm, walsm.Options{
		Name:             "sub_center",
		BaseDir:          baseDir,
		SnapshotEntries:  snapshotEntries,
		SnapshotInterval: snapshotInterval,
	})
	if err != nil {
		return nil, err
	}
	live.FinishReplay()
	return &LocalWALCenter{engine: engine, live: live, seed: maphash.MakeSeed()}, nil
}

// Close 关闭底层 WAL 引擎。
func (c *LocalWALCenter) Close() error {
	c.gate.Lock()
	defer c.gate.Unlock()

	if c.engine == nil {
		return nil
	}
	return c.engine.Close()
}

func (c *LocalWALCenter) lockClient(id string) func() {
	mu := &c.clients[maphash.String(c.seed, id)%uint64(len(c.clients))]
	mu.Lock()
	c.gate.RLock()
	return func() { c.gate.RUnlock(); mu.Unlock() }
}

// CreateSub 在确认前完成订阅树更新。
func (c *LocalWALCenter) CreateSub(ctx context.Context, option *proto.SubRequest) (*proto.SubResponse, error) {
	defer c.lockClient(option.GetClientID())()

	if !c.live.PersistentOwner(option.GetClientID(), option.GetOwnerToken(), option.GetStateEpoch()) {
		if err := c.engine.Err(); err != nil {
			return nil, err
		}
		copy := pb.Clone(option).(*proto.SubRequest)
		return c.live.CreateSub(ctx, copy)
	}
	updateBytes, err := statemachine.EncodeUpdate(option)
	if err != nil {
		return nil, err
	}
	res, err := c.engine.Write(updateBytes)
	if err != nil {
		return nil, err
	}
	out := &proto.SubResponse{}
	if err := statemachine.DecodeUpdateResult(res, out); err != nil {
		return nil, err
	}
	_ = ctx
	return out, nil
}

// DeleteSub 按当前会话模式删除订阅。
func (c *LocalWALCenter) DeleteSub(ctx context.Context, option *proto.UnSubRequest) (*proto.UnSubResponse, error) {
	defer c.lockClient(option.GetClientID())()

	if !c.live.PersistentOwner(option.GetClientID(), option.GetOwnerToken(), option.GetStateEpoch()) {
		if err := c.engine.Err(); err != nil {
			return nil, err
		}
		return c.live.DeleteSub(ctx, option)
	}
	updateBytes, err := statemachine.EncodeUpdate(option)
	if err != nil {
		return nil, err
	}
	res, err := c.engine.Write(updateBytes)
	if err != nil {
		return nil, err
	}
	out := &proto.UnSubResponse{}
	if err := statemachine.DecodeUpdateResult(res, out); err != nil {
		return nil, err
	}
	_ = ctx
	return out, nil
}

// ApplyClientStateTransition 通过一条 WAL 状态机命令原子应用 client 生命周期 transition。
func (c *LocalWALCenter) ApplyClientStateTransition(
	ctx context.Context,
	req *proto.ApplyClientStateTransitionRequest,
) (*proto.ApplyClientStateTransitionResponse, error) {
	tr := req.GetTransition()
	id := tr.GetClientID()
	defer c.lockClient(id)()

	if tr == nil {
		return nil, fmt.Errorf("missing subscription transition")
	}
	if status := c.live.LocalTransitionStatus(tr); status != nil {
		return status, c.engine.Err()
	}
	epoch, temporary := c.live.LocalSession(id)
	retire := tr.GetKind() == proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE
	if retire && (temporary || epoch == 0) {
		if err := c.engine.Err(); err != nil {
			return nil, err
		}
		return c.live.ApplyClientStateTransition(ctx, req)
	}
	// 只接受中心自己从当前会话读出的订阅，不信任调用方携带的历史数据。
	req = &proto.ApplyClientStateTransitionRequest{Transition: tr, ExpireOnDisconnect: !retire && req.GetExpireOnDisconnect()}
	resume := tr.Kind == proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE && tr.FromEpoch != 0 && tr.FromEpoch == tr.ToEpoch
	if resume && (epoch == 0 || temporary && !req.ExpireOnDisconnect) {
		// 纯内存的原始 ACTIVATE 不存在于恢复日志中，提升为持久会话时要能独立重放。
		req.Transition = pb.Clone(tr).(*proto_session.ClientStateTransition)
		req.Transition.FromEpoch = 0
		if temporary && epoch == tr.ToEpoch && !req.ExpireOnDisconnect {
			subs, err := c.live.GetClientSubscriptions(ctx, &proto.GetClientSubscriptionsRequest{ClientID: id, StateEpoch: epoch})
			if err != nil {
				return nil, err
			}
			req.PromotedSubscriptions = &proto.ClientSubTopic{Topics: subs.Topics}
		}
	}
	if req.ExpireOnDisconnect && (epoch == 0 || temporary) {
		if err := c.engine.Err(); err != nil {
			return nil, err
		}
		return c.live.ApplyClientStateTransition(ctx, req)
	}
	// 持久转临时仍须提交旧状态的清理标记，否则重启会复活原订阅。
	updateBytes, err := statemachine.EncodeUpdate(req)
	if err != nil {
		return nil, err
	}
	res, err := c.engine.Write(updateBytes)
	if err != nil {
		return nil, err
	}
	out := &proto.ApplyClientStateTransitionResponse{}
	if err := statemachine.DecodeUpdateResult(res, out); err != nil {
		return nil, err
	}
	_ = ctx
	return out, nil
}

// DeleteClient 删除客户端的所有订阅。
func (c *LocalWALCenter) DeleteClient(ctx context.Context, req *proto.DeleteClientRequest) (*proto.DeleteClientResponse, error) {
	defer c.lockClient(req.GetClientID())()

	if !c.live.PersistentOwner(req.GetClientID(), req.GetOwnerToken(), req.GetStateEpoch()) {
		if err := c.engine.Err(); err != nil {
			return nil, err
		}
		return c.live.DeleteClient(ctx, req)
	}
	updateBytes, err := statemachine.EncodeUpdate(req)
	if err != nil {
		return nil, err
	}
	res, err := c.engine.Write(updateBytes)
	if err != nil {
		return nil, err
	}
	out := &proto.DeleteClientResponse{}
	if err := statemachine.DecodeUpdateResult(res, out); err != nil {
		return nil, err
	}
	_ = ctx
	return out, nil
}

// DeleteTopic 通过 WAL 状态机删除指定 topic filter 下的订阅。
func (c *LocalWALCenter) DeleteTopic(ctx context.Context, req *proto.DeleteTopicRequest) (*proto.DeleteTopicResponse, error) {
	c.gate.Lock()
	defer c.gate.Unlock()
	updateBytes, err := statemachine.EncodeUpdate(req)
	if err != nil {
		return nil, err
	}
	res, err := c.engine.Write(updateBytes)
	if err != nil {
		return nil, err
	}
	out := &proto.DeleteTopicResponse{}
	if err := statemachine.DecodeUpdateResult(res, out); err != nil {
		return nil, err
	}
	_ = ctx
	return out, nil
}

// GetAllMatchTopics 从 WAL 状态机读取匹配发布 topic 的订阅过滤器。
func (c *LocalWALCenter) GetAllMatchTopics(ctx context.Context, req *proto.GetAllMatchTopicsRequest) (*proto.GetAllMatchTopicsResponse, error) {
	out, err := c.engine.Read(req)
	if err != nil {
		return nil, err
	}
	resp, ok := out.(*proto.GetAllMatchTopicsResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", out)
	}
	_ = ctx
	return resp, nil
}

// GetAllMatchTopicsForWildTopic 从 WAL 状态机读取通配过滤器覆盖的订阅 topic。
func (c *LocalWALCenter) GetAllMatchTopicsForWildTopic(ctx context.Context, req *proto.GetAllMatchTopicsForWildTopicRequest) (*proto.GetAllMatchTopicsForWildTopicResponse, error) {
	out, err := c.engine.Read(req)
	if err != nil {
		return nil, err
	}
	resp, ok := out.(*proto.GetAllMatchTopicsForWildTopicResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", out)
	}
	_ = ctx
	return resp, nil
}

// GetAllMatchClient 从 WAL 状态机读取匹配发布 topic 的客户端。
func (c *LocalWALCenter) GetAllMatchClient(ctx context.Context, req *proto.GetAllSubTopicClientRequest) (*proto.GetAllSubTopicClientResponse, error) {
	out, err := c.engine.Read(req)
	if err != nil {
		return nil, err
	}
	resp, ok := out.(*proto.GetAllSubTopicClientResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", out)
	}
	_ = ctx
	return resp, nil
}

// GetAllMatchClientV2 从 WAL 状态机读取客户端维度的完整匹配结果。
func (c *LocalWALCenter) GetAllMatchClientV2(ctx context.Context, req *proto.GetAllMatchClientV2Request) (*proto.GetAllMatchClientV2Response, error) {
	out, err := c.engine.Read(req)
	if err != nil {
		return nil, err
	}
	resp, ok := out.(*proto.GetAllMatchClientV2Response)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", out)
	}
	_ = ctx
	return resp, nil
}

// GetSubTree 从 WAL 状态机读取订阅树快照。
func (c *LocalWALCenter) GetSubTree(ctx context.Context, req *proto.GetSubTreeRequest) (*proto.GetSubTreeResponse, error) {
	out, err := c.engine.Read(req)
	if err != nil {
		return nil, err
	}
	resp, ok := out.(*proto.GetSubTreeResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", out)
	}
	_ = ctx
	return resp, nil
}

// GetClientSubscriptions 从 WAL 状态机读取客户端当前订阅。
func (c *LocalWALCenter) GetClientSubscriptions(ctx context.Context, req *proto.GetClientSubscriptionsRequest) (*proto.GetClientSubscriptionsResponse, error) {
	out, err := c.engine.Read(req)
	if err != nil {
		return nil, err
	}
	resp, ok := out.(*proto.GetClientSubscriptionsResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", out)
	}
	_ = ctx
	return resp, nil
}

// GetShareGroupMembers 从 WAL 状态机读取共享订阅组成员。
func (c *LocalWALCenter) GetShareGroupMembers(ctx context.Context, req *proto.GetShareGroupMembersRequest) (*proto.GetShareGroupMembersResponse, error) {
	out, err := c.engine.Read(req)
	if err != nil {
		return nil, err
	}
	resp, ok := out.(*proto.GetShareGroupMembersResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", out)
	}
	_ = ctx
	return resp, nil
}

// FilterRecoveredClients 仅在两个本地中心均完成重放、尚未对外服务时调用。
func (c *LocalWALCenter) FilterRecoveredClients(keep func(string, uint64) (bool, error)) error {
	c.gate.Lock()
	defer c.gate.Unlock()
	return c.live.FilterRecoveredClients(keep)
}
