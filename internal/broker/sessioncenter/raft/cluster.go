package raft

import (
	"context"
	"fmt"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/sessioncenter/statemachine"
	"github.com/BAN1ce/skyTree/pkg/cluster"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"google.golang.org/protobuf/proto"
)

// Cluster 是 session.Center 的 Raft 客户端代理。
//
// 它只负责请求编码和读写路径选择，真正的 session 状态由 Raft 状态机中的 memory.Core 维护。
type Cluster struct {
	client      cluster.Client
	localNodeID uint64
}

// NewCluster 创建集群版 session center 代理。
func NewCluster(localNodeID uint64, client cluster.Client) *Cluster {
	return &Cluster{
		localNodeID: localNodeID,
		client:      client,
	}
}

// AcquireSessionStateForConnect 通过一条 Raft 写请求原子提交 session、owner 与 transition。
// 代理不拆分请求，避免 leader 切换发生在中间步骤时暴露“新 session + 旧 owner”等状态。
func (c *Cluster) AcquireSessionStateForConnect(
	ctx context.Context,
	request *proto_session.AcquireSessionStateForConnectRequest,
) (*proto_session.AcquireSessionStateForConnectResponse, error) {
	if request == nil {
		return nil, fmt.Errorf("nil acquire session state request")
	}
	if request.GetNowUnixNano() <= 0 {
		request = proto.Clone(request).(*proto_session.AcquireSessionStateForConnectRequest)
		request.NowUnixNano = time.Now().UnixNano()
	}
	data, err := statemachine.EncodeRequest(
		proto_session.SessionRequestType_ACQUIRE_SESSION_STATE_FOR_CONNECT,
		request.GetClientID(),
		c.localNodeID,
		request,
	)
	if err != nil {
		return nil, err
	}
	result, err := c.client.Write(ctx, data)
	if err != nil {
		return nil, err
	}
	response := &proto_session.AcquireSessionStateForConnectResponse{}
	if err := proto.Unmarshal(result.Data, response); err != nil {
		return nil, err
	}
	return response, nil
}

func (c *Cluster) SaveOfflineState(ctx context.Context, request *proto_session.SaveOfflineStateRequest) error {
	data, err := statemachine.EncodeRequest(
		proto_session.SessionRequestType_SAVE_OFFLINE_STATE,
		request.GetClientID(),
		uint64(c.localNodeID),
		request,
	)
	if err != nil {
		return err
	}
	_, err = c.client.Write(ctx, data)
	return err
}

func (c *Cluster) RemoveOutgoingUnfinished(ctx context.Context, request *proto_session.RemoveOutgoingUnfinishedRequest) error {
	data, err := statemachine.EncodeRequest(
		proto_session.SessionRequestType_REMOVE_OUTGOING_UNFINISHED,
		request.GetClientID(),
		uint64(c.localNodeID),
		request,
	)
	if err != nil {
		return err
	}
	_, err = c.client.Write(ctx, data)
	return err
}

func (c *Cluster) UpsertIncomingUnfinished(ctx context.Context, request *proto_session.UpsertIncomingUnfinishedRequest) error {
	data, err := statemachine.EncodeRequest(
		proto_session.SessionRequestType_UPSERT_INCOMING_UNFINISHED,
		request.GetClientID(),
		uint64(c.localNodeID),
		request,
	)
	if err != nil {
		return err
	}
	_, err = c.client.Write(ctx, data)
	return err
}

func (c *Cluster) RemoveIncomingUnfinished(ctx context.Context, request *proto_session.RemoveIncomingUnfinishedRequest) error {
	data, err := statemachine.EncodeRequest(
		proto_session.SessionRequestType_REMOVE_INCOMING_UNFINISHED,
		request.GetClientID(),
		uint64(c.localNodeID),
		request,
	)
	if err != nil {
		return err
	}
	_, err = c.client.Write(ctx, data)
	return err
}

func (c *Cluster) CommitOutgoingProgress(ctx context.Context, request *proto_session.CommitOutgoingProgressRequest) error {
	data, err := statemachine.EncodeRequest(
		proto_session.SessionRequestType_COMMIT_OUTGOING_PROGRESS,
		request.GetClientID(),
		uint64(c.localNodeID),
		request,
	)
	if err != nil {
		return err
	}
	_, err = c.client.Write(ctx, data)
	return err
}

func (c *Cluster) DeleteSession(ctx context.Context, request *proto_session.DeleteSessionRequest) error {
	data, err := statemachine.EncodeRequest(
		proto_session.SessionRequestType_DELETE_SESSION,
		request.GetClientID(),
		uint64(c.localNodeID),
		request,
	)
	if err != nil {
		return err
	}
	_, err = c.client.Write(ctx, data)
	return err
}

// DeleteExpiredSessions 通过 Raft 写入删除到期 session center 权威状态，并返回对应 ClientID。
// 派生状态清理由 broker 后台尽力执行，不能反向阻塞 CONNECT。
func (c *Cluster) DeleteExpiredSessions(ctx context.Context, nowUnixNano int64) ([]string, error) {
	if nowUnixNano <= 0 {
		nowUnixNano = time.Now().UnixNano()
	}
	request := &proto_session.DeleteExpiredSessionsRequest{NowUnixNano: nowUnixNano}
	data, err := statemachine.EncodeRequest(
		proto_session.SessionRequestType_DELETE_EXPIRED_SESSIONS,
		"",
		uint64(c.localNodeID),
		request,
	)
	if err != nil {
		return nil, err
	}
	result, err := c.client.Write(ctx, data)
	if err != nil {
		return nil, err
	}
	response := &proto_session.DeleteExpiredSessionsResponse{}
	if err := proto.Unmarshal(result.Data, response); err != nil {
		return nil, err
	}
	return response.GetClientIDs(), nil
}

func (c *Cluster) GetSession(ctx context.Context, request *proto_session.ReadSessionRequest) (*proto_session.ReadSessionResponse, error) {
	result, err := c.client.Read(ctx, request)
	if err != nil {
		return nil, err
	}
	resp, ok := result.(*proto_session.ReadSessionResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", result)
	}
	return resp, nil
}

func (c *Cluster) GetSessionOwner(ctx context.Context, request *proto_session.ReadSessionOwnerRequest) (*proto_session.ReadSessionOwnerResponse, error) {
	result, err := c.client.Read(ctx, request)
	if err != nil {
		return nil, err
	}
	resp, ok := result.(*proto_session.ReadSessionOwnerResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", result)
	}
	return resp, nil
}

func (c *Cluster) GetSessionOwners(ctx context.Context, request *proto_session.ReadSessionOwnersRequest) (*proto_session.ReadSessionOwnersResponse, error) {
	result, err := c.client.Read(ctx, request)
	if err != nil {
		return nil, err
	}
	resp, ok := result.(*proto_session.ReadSessionOwnersResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", result)
	}
	return resp, nil
}
