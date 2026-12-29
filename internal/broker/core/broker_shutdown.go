package core

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/config"
	brokerclient "github.com/BAN1ce/skyTree/internal/broker/client"
	"github.com/BAN1ce/skyTree/internal/broker/systopic"
	"github.com/BAN1ce/skyTree/logger"
)

// IsShuttingDown reports whether the broker is in graceful shutdown.
func (b *Broker) IsShuttingDown() bool {
	if b == nil {
		return false
	}
	return b.runtime.shuttingDown.Load()
}

// Close 执行 Broker 的优雅关闭流程，先通知在线客户端，再停止后台组件并等待 client 退出。
func (b *Broker) Close(ctx context.Context) error {
	if b == nil {
		return nil
	}
	b.runtime.shuttingDown.Store(true)

	// MQTT5 §3.14.2.2.2：服务端关停时应当下发 DISCONNECT(0x8B) 通知所有在线客户端。
	b.broadcastServerShuttingDown()

	var err error
	if b.network.server != nil {
		err = b.network.server.Close(ctx)
	}
	if closeErr := b.closePublishRetry(); closeErr != nil {
		logger.Logger.Warn().Err(closeErr).Msg("failed to close publish retry worker")
	}
	if b.will.delayScanner != nil {
		b.will.delayScanner.Stop()
	}
	b.drainWillMessages(config.Budget(ctx, b.config.shutdown.WillDrain))

	if b.runtime.cancel != nil {
		b.runtime.cancel()
	}
	if executor, ok := b.delivery.publisher.(interface{ Stop() }); ok {
		executor.Stop()
	}
	b.removeNodeFromClusterState(ctx)
	if b.shared.manager != nil {
		b.shared.manager.Stop()
	}
	if b.state.retain != nil {
		b.state.retain.StopGC()
	}

	if waitErr := waitWaitGroup(ctx, &b.clients.wg, config.Budget(ctx, b.config.shutdown.BrokerClientWait)); waitErr != nil {
		logger.Logger.Warn().Err(waitErr).Msg("broker client handlers did not finish before shutdown deadline")
		err = errors.Join(err, waitErr)
	}
	if waitErr := waitWaitGroup(ctx, &b.clients.backgroundTaskWg, config.Budget(ctx, b.config.shutdown.BrokerClientWait)); waitErr != nil {
		logger.Logger.Warn().Err(waitErr).Msg("broker background tasks did not finish before shutdown deadline")
		err = errors.Join(err, waitErr)
	}
	return errors.Join(err, ctx.Err())
}

func waitWaitGroup(ctx context.Context, wg *sync.WaitGroup, budget time.Duration) error {
	if wg == nil {
		return nil
	}
	waitCtx := ctx
	var cancel context.CancelFunc
	if budget > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-waitCtx.Done():
		return waitCtx.Err()
	}
}

// removeNodeFromClusterState 在 Broker 关闭时从集群状态中移除本节点，失败只记录日志避免阻塞退出。
func (b *Broker) removeNodeFromClusterState(ctx context.Context) {
	if b == nil || b.cluster.nodeState == nil || b.cluster.nodeMeta == nil || b.cluster.nodeMeta.LocalNodeID == 0 {
		return
	}
	nodeID := b.cluster.nodeMeta.LocalNodeID
	removeCtx, cancel := context.WithTimeout(ctx, config.Budget(ctx, b.config.shutdown.RemoveNode))
	defer cancel()

	if err := b.cluster.nodeState.RemoveNode(removeCtx, nodeID); err != nil {
		if logger.Logger != nil {
			logger.Logger.Warn().Err(err).Uint64("node_id", nodeID).Msg("failed to remove node from cluster state")
		}
	}
}

// broadcastServerShuttingDown 向所有在线连接下发 DISCONNECT(0x8B Server Shutting Down)。
// 优雅关停已经显式发送 DISCONNECT，因此必须抑制遗嘱发布；出错只记日志，不阻塞关停流程。
func (b *Broker) broadcastServerShuttingDown() {
	if b == nil || b.clients.manager == nil {
		return
	}
	clients := b.clients.manager.Snapshot()
	// 单机关闭连接会等待会话落盘。限制并发，既避免串行等待所有磁盘写入，
	// 也避免在关停时为每台设备额外创建一个 goroutine。
	if b.config.cluster.Enable || len(clients) < 2 {
		b.closeShutdownClients(clients)
		return
	}
	const maxWorkers = 32
	var wg sync.WaitGroup
	chunk := (len(clients) + maxWorkers - 1) / maxWorkers
	for len(clients) > 0 {
		n := min(chunk, len(clients))
		wg.Add(1)
		go func(group []*brokerclient.Client) {
			defer wg.Done()
			b.closeShutdownClients(group)
		}(clients[:n])
		clients = clients[n:]
	}
	wg.Wait()
}

func (b *Broker) closeShutdownClients(clients []*brokerclient.Client) {
	for _, c := range clients {
		if c == nil {
			continue
		}
		disc := brokerclient.DisconnectForServerShuttingDown()
		if err := c.CloseWithDisconnectNoWill(disc); err != nil {
			logger.Logger.Warn().Err(err).Str("client", c.GetID()).Msg("failed to send server-shutdown disconnect")
		}
		b.clients.manager.DeleteClientWithReason(c, systopic.ReasonServerShutdown)
	}
}
