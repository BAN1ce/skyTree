package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/delivery"
	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/pkg/cluster/raft"
	"github.com/BAN1ce/skyTree/proto/proto_session"
)

const brokerSessionExpiryCleanupInterval = time.Minute
const brokerSessionExpiryCleanupTimeout = 10 * time.Second

// DeleteCorruptedSession removes a session that failed strict restore validation.
// It is intentionally internal to the broker core so operators can wire it to a
// trusted admin surface without exposing a broad deletion primitive by default.
func (b *Broker) DeleteCorruptedSession(ctx context.Context, clientID, reason string) error {
	if err := b.PurgeSession(ctx, clientID); err != nil {
		return err
	}
	logger.Logger.Warn().Str("client", clientID).Str("reason", reason).Msg("deleted corrupted session")
	return nil
}

// PurgeSession retires the current session epoch and its delivery state.
// The caller must prevent new connections until cleanup has completed.
func (b *Broker) PurgeSession(ctx context.Context, clientID string) error {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return fmt.Errorf("clientID is required")
	}
	if b == nil || b.state.sessionCenter == nil {
		return fmt.Errorf("session center is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := b.state.sessionCenter.DeleteSession(ctx, &proto_session.DeleteSessionRequest{ClientID: clientID}); err != nil {
		return err
	}
	return b.cleanupExpiredClientState(ctx, clientID)
}

// deleteExpiredSessionsJob 在 Session Raft leader 上周期删除过期 session 权威状态。
// 派生状态清理是最终一致的后台任务，失败不阻塞 CONNECT。
func (b *Broker) deleteExpiredSessionsJob() {
	ticker := time.NewTicker(brokerSessionExpiryCleanupInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if !b.isRaftGroupLeader(raft.ClusterIDSessionCenter) {
				continue
			}
			b.deleteExpiredSessionsOnce(b.runtime.ctx, time.Now())
		case <-b.runtime.ctx.Done():
			return
		}
	}
}

// wakeExpiredSessionCleanup 在本地 expiry timer 提交 job 后立即驱动一次 worker。
// 周期扫描仍是故障恢复兜底；即时执行缩短 Session Expiry Interval=0 的清理窗口，
// 避免客户端快速重连时无必要地撞到 Server Unavailable。
func (b *Broker) wakeExpiredSessionCleanup() {
	if b == nil || !b.isRaftGroupLeader(raft.ClusterIDSessionCenter) {
		return
	}
	b.deleteExpiredSessionsOnce(b.runtime.ctx, time.Now())
}

// deleteExpiredSessionsOnce 执行一轮过期 Session 清理。
//
// worker 先删除 session center 权威状态，再尽力清理 delivery 派生状态。清理失败只记录日志，
// 后续扫描可重试；CONNECT 依靠 StateEpoch/OwnerToken fencing 防串扰，不等待这里完成。
func (b *Broker) deleteExpiredSessionsOnce(parent context.Context, now time.Time) {
	if b == nil || b.state.sessionCenter == nil {
		return
	}
	expirer, ok := b.state.sessionCenter.(interface {
		DeleteExpiredSessions(context.Context, int64) ([]string, error)
	})
	if !ok {
		return
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, brokerSessionExpiryCleanupTimeout)
	defer cancel()

	clientIDs, err := expirer.DeleteExpiredSessions(ctx, now.UnixNano())
	if err != nil {
		logger.Logger.Warn().Err(err).Msg("failed to delete expired sessions")
		return
	}
	for _, clientID := range clientIDs {
		if clientID == "" {
			continue
		}
		// 派生状态清理已降级为最终一致：失败只记录并等待后续扫描/重连 fencing 处理，
		// 不再用 cleanup job 阻塞同 ClientID 或其它设备的 CONNECT。
		if err := b.cleanupExpiredClientState(ctx, clientID); err != nil {
			logger.Logger.Warn().Err(err).Str("client", clientID).Msg("expired session derived-state cleanup failed")
		}
	}
}

// cleanupExpiredClientState 尽力清理过期 Session 的 delivery 派生状态。
// 返回 errors.Join 聚合后的错误，仅用于日志和后续重试判断，不能阻塞 CONNECT。
func (b *Broker) cleanupExpiredClientState(ctx context.Context, clientID string) error {
	if clientID == "" {
		return fmt.Errorf("clientID is required")
	}
	var cleanupErrors []error
	if deleter, ok := b.delivery.cursorStore.(delivery.ClientStateDeleter); ok {
		if err := deleter.DeleteClientState(ctx, clientID); err != nil {
			logger.Logger.Warn().Err(err).Str("client", clientID).Msg("failed to delete delivery state for expired session")
			cleanupErrors = append(cleanupErrors, fmt.Errorf("delete delivery state: %w", err))
		}
	}
	return errors.Join(cleanupErrors...)
}
