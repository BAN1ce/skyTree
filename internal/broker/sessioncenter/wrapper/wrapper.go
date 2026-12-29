package wrapper

import (
	"context"
	"fmt"
	"time"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/session"
	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/BAN1ce/skyTree/proto/proto_session"
)

const (
	operationRead  = "read"
	operationWrite = "write"
)

type expiredSessionDeleter interface {
	DeleteExpiredSessions(ctx context.Context, nowUnixNano int64) ([]string, error)
}

// SessionCenterWrapper 透明包装 session.Center，并记录读写请求指标而不改变状态机语义。
type SessionCenterWrapper struct {
	center session.Center
}

var _ session.Center = (*SessionCenterWrapper)(nil)
var _ session.StateTransitionCenter = (*SessionCenterWrapper)(nil)

// NewSessionCenterWrapper 创建记录指标的 Session Center 透明包装器。
func NewSessionCenterWrapper(center session.Center) *SessionCenterWrapper {
	return &SessionCenterWrapper{
		center: center,
	}
}

// AcquireSessionStateForConnect 转发原子 CONNECT 状态命令并记录写指标。
func (w *SessionCenterWrapper) AcquireSessionStateForConnect(
	ctx context.Context,
	request *proto_session.AcquireSessionStateForConnectRequest,
) (*proto_session.AcquireSessionStateForConnectResponse, error) {
	start := time.Now()
	center, ok := w.center.(session.StateTransitionCenter)
	if !ok {
		err := fmt.Errorf("session center %T does not support state transitions", w.center)
		metric.RecordSessionCenterRequest(operationWrite, err, time.Since(start))
		return nil, err
	}
	response, err := center.AcquireSessionStateForConnect(ctx, request)
	metric.RecordSessionCenterRequest(operationWrite, err, time.Since(start))
	return response, err
}

// SaveOfflineState 转发离线 session 状态保存并记录写指标。
func (w *SessionCenterWrapper) SaveOfflineState(ctx context.Context, request *proto_session.SaveOfflineStateRequest) error {
	start := time.Now()
	err := w.center.SaveOfflineState(ctx, request)
	metric.RecordSessionCenterRequest(operationWrite, err, time.Since(start))
	return err
}

// RemoveOutgoingUnfinished 转发出站未完成消息删除并记录写指标。
func (w *SessionCenterWrapper) RemoveOutgoingUnfinished(ctx context.Context, request *proto_session.RemoveOutgoingUnfinishedRequest) error {
	start := time.Now()
	err := w.center.RemoveOutgoingUnfinished(ctx, request)
	metric.RecordSessionCenterRequest(operationWrite, err, time.Since(start))
	return err
}

// UpsertIncomingUnfinished 转发入站未完成消息写入并记录写指标。
func (w *SessionCenterWrapper) UpsertIncomingUnfinished(ctx context.Context, request *proto_session.UpsertIncomingUnfinishedRequest) error {
	start := time.Now()
	err := w.center.UpsertIncomingUnfinished(ctx, request)
	metric.RecordSessionCenterRequest(operationWrite, err, time.Since(start))
	return err
}

// RemoveIncomingUnfinished 转发入站未完成消息删除并记录写指标。
func (w *SessionCenterWrapper) RemoveIncomingUnfinished(ctx context.Context, request *proto_session.RemoveIncomingUnfinishedRequest) error {
	start := time.Now()
	err := w.center.RemoveIncomingUnfinished(ctx, request)
	metric.RecordSessionCenterRequest(operationWrite, err, time.Since(start))
	return err
}

// CommitOutgoingProgress 转发在线出站进度提交并记录写指标。
func (w *SessionCenterWrapper) CommitOutgoingProgress(ctx context.Context, request *proto_session.CommitOutgoingProgressRequest) error {
	start := time.Now()
	err := w.center.CommitOutgoingProgress(ctx, request)
	metric.RecordSessionCenterRequest(operationWrite, err, time.Since(start))
	return err
}

// DeleteSession 转发 corrupted session 的 RETIRE 请求并记录写指标。
func (w *SessionCenterWrapper) DeleteSession(ctx context.Context, request *proto_session.DeleteSessionRequest) error {
	start := time.Now()
	err := w.center.DeleteSession(ctx, request)
	metric.RecordSessionCenterRequest(operationWrite, err, time.Since(start))
	return err
}

// GetSession 转发逻辑 session 读取并记录读指标。
func (w *SessionCenterWrapper) GetSession(ctx context.Context, request *proto_session.ReadSessionRequest) (*proto_session.ReadSessionResponse, error) {
	start := time.Now()
	resp, err := w.center.GetSession(ctx, request)
	metric.RecordSessionCenterRequest(operationRead, err, time.Since(start))
	return resp, err
}

// GetSessionOwner 转发单个 session owner 读取并记录读指标。
func (w *SessionCenterWrapper) GetSessionOwner(ctx context.Context, request *proto_session.ReadSessionOwnerRequest) (*proto_session.ReadSessionOwnerResponse, error) {
	start := time.Now()
	resp, err := w.center.GetSessionOwner(ctx, request)
	metric.RecordSessionCenterRequest(operationRead, err, time.Since(start))
	return resp, err
}

// GetSessionOwners 转发批量 session owner 读取并记录读指标。
func (w *SessionCenterWrapper) GetSessionOwners(ctx context.Context, request *proto_session.ReadSessionOwnersRequest) (*proto_session.ReadSessionOwnersResponse, error) {
	start := time.Now()
	resp, err := w.center.GetSessionOwners(ctx, request)
	metric.RecordSessionCenterRequest(operationRead, err, time.Since(start))
	return resp, err
}

// DeleteExpiredSessions 转发到期扫描接口并记录写指标。
// 底层实现返回已从 session center 权威状态中删除的 ClientID；派生状态清理是后台尽力行为。
func (w *SessionCenterWrapper) DeleteExpiredSessions(ctx context.Context, nowUnixNano int64) ([]string, error) {
	start := time.Now()
	deleter, ok := w.center.(expiredSessionDeleter)
	if !ok {
		err := fmt.Errorf("session center %T does not support expired session deletion", w.center)
		metric.RecordSessionCenterRequest(operationWrite, err, time.Since(start))
		return nil, err
	}
	clientIDs, err := deleter.DeleteExpiredSessions(ctx, nowUnixNano)
	metric.RecordSessionCenterRequest(operationWrite, err, time.Since(start))
	return clientIDs, err
}

// TracksTemporaryQoS2 只转发底层中心明确支持的临时会话能力。
func (w *SessionCenterWrapper) TracksTemporaryQoS2() bool {
	center, ok := w.center.(interface{ TracksTemporaryQoS2() bool })
	return ok && center.TracksTemporaryQoS2()
}
