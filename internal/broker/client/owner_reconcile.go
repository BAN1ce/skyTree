package client

import (
	"context"
	"math/rand/v2"
	"time"

	pb "github.com/BAN1ce/skyTree/proto/proto_session"
)

const (
	ownerInterval  = 30 * time.Second
	ownerBatchSize = 128
)

type ownerBatchReader interface {
	GetSessionOwners(context.Context, *pb.ReadSessionOwnersRequest) (*pb.ReadSessionOwnersResponse, error)
}

// beginConnect 只串行本机同名连接的会话取得和登记。等待 Raft 时不持有连接表锁。
// 返回的释放函数在登记结束或接入失败时调用，等待被取消时返回错误。
func (m *Manager) beginConnect(ctx context.Context, id string) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		m.mux.Lock()
		pending, busy := m.connecting[id]
		if !busy {
			if m.connecting == nil {
				m.connecting = make(map[string]chan struct{})
			}
			m.connecting[id] = nil // 仅并发同名登录需要等待通道。
			m.mux.Unlock()
			return func() {
				m.mux.Lock()
				if wait := m.connecting[id]; wait != nil {
					close(wait)
				}
				delete(m.connecting, id)
				m.mux.Unlock()
			}, nil
		}
		if pending == nil {
			pending = make(chan struct{})
			m.connecting[id] = pending
		}
		m.mux.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-pending:
		}
	}
}

// RunOwnerChecks 仅在集群模式运行。错开节点启动时间，慢批次不追赶、不重叠。
func (m *Manager) RunOwnerChecks(ctx context.Context, reader ownerBatchReader, node uint64) {
	if m == nil || reader == nil || node == 0 {
		return
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(rand.N(ownerInterval)):
	}
	for ctx.Err() == nil {
		m.ownerRound(ctx, reader, node, ownerInterval)
	}
}

func (m *Manager) ownerRound(ctx context.Context, reader ownerBatchReader, node uint64, interval time.Duration) {
	clients := m.Snapshot()
	batches := max(1, (len(clients)+ownerBatchSize-1)/ownerBatchSize)
	spacing := interval / time.Duration(batches)
	for range batches {
		if ctx.Err() != nil {
			return
		}
		n := min(len(clients), ownerBatchSize)
		timer := time.NewTimer(spacing)
		if n > 0 {
			m.checkOwners(ctx, reader, node, clients[:n])
			clear(clients[:n])
		}
		clients = clients[n:]
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

type ownerSample struct {
	client *Client
	token  string
}

func (m *Manager) checkOwners(ctx context.Context, reader ownerBatchReader, node uint64, clients []*Client) {
	samples := make(map[string]ownerSample, len(clients))
	ids := make([]string, 0, len(clients))
	for _, c := range clients {
		if c == nil || !c.connAckAccepted.Load() || !c.mux.TryRLock() {
			continue
		}
		id, token := c.getID(), c.getOwnerToken()
		c.mux.RUnlock()
		if id != "" && token != "" {
			samples[id] = ownerSample{c, token}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	resp, err := reader.GetSessionOwners(readCtx, &pb.ReadSessionOwnersRequest{ClientIDs: ids})
	if err != nil || readCtx.Err() != nil {
		return
	}
	for _, item := range resp.GetItems() {
		id := item.GetClientID()
		sample, ok := samples[id]
		if !ok || ctx.Err() != nil {
			continue
		}
		owner := item.GetOwner()
		// 缺项/无效响应不能用于踢线。明确不存在、已离线或归属改变才关闭。
		if item.GetExist() {
			if owner.GetClientID() != id || owner.GetOwnerToken() == "" || owner.GetNodeID() == 0 {
				continue
			}
			if owner.GetOnline() && owner.GetNodeID() == node && owner.GetOwnerToken() == sample.token {
				continue
			}
		} else if owner != nil {
			continue
		}
		m.closeStaleOwner(id, sample)
	}
}

func (m *Manager) closeStaleOwner(id string, s ownerSample) {
	c := s.client
	if !c.mux.TryLock() {
		return
	}
	current, _ := m.ReadClient(id)
	if current != c || c.getOwnerToken() != s.token || c.getID() != id {
		c.mux.Unlock()
		return
	}
	// 关闭的是原始连接对象。下线时 Manager 再次按对象身份删除。
	c.ownerRevoked.Store(true)
	_ = c.closeWithSessionTakenOverLocked()
	c.mux.Unlock()
	m.DeleteClientWithReason(c, lifecycleReasonTakeover)
}
