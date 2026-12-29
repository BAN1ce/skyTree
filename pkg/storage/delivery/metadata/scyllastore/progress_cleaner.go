package scyllastore

import (
	"context"
	"sync"
	"time"
)

type progressKey struct {
	client string
	epoch  uint64
}

// 清理提示可合并。即使进程退出，持久化的 progress 仍决定重放起点。
// 后续更大的进度会覆盖此前未清理的整个前缀。
type progressCleaner struct {
	session cqlSession
	mu      sync.Mutex
	pending map[progressKey]int64
	cancel  context.CancelFunc
	done    chan struct{}
}

func startProgressCleaner(s cqlSession) *progressCleaner {
	ctx, cancel := context.WithCancel(context.Background())
	g := &progressCleaner{session: s, pending: make(map[progressKey]int64), cancel: cancel, done: make(chan struct{})}
	go g.run(ctx)
	return g
}
func (g *progressCleaner) stop() { g.cancel(); <-g.done }
func (g *progressCleaner) enqueue(k progressKey, seq int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.pending) < 65536 || g.pending[k] != 0 {
		g.pending[k] = max(seq, g.pending[k])
	}
}
func (g *progressCleaner) run(ctx context.Context) {
	defer close(g.done)
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			g.drain(ctx)
		}
	}
}
func (g *progressCleaner) drain(ctx context.Context) {
	g.mu.Lock()
	work := g.pending
	g.pending = make(map[progressKey]int64)
	g.mu.Unlock()
	for k, seq := range work {
		if ctx.Err() != nil {
			return
		}
		if err := g.prune(ctx, k, seq); err != nil {
			g.enqueue(k, seq)
		}
	}
}
func (g *progressCleaner) prune(ctx context.Context, k progressKey, seq int64) error {
	// 仅删除已获 QUORUM 成功的范围。最高进度本身永不删除，seen 仍沿用原去重期限。
	if err := g.session.Query("DELETE FROM delivery_queue WHERE client_id=? AND kind='task' AND epoch=? AND seq<=?", k.client, k.epoch, seq).WithContext(ctx).Exec(); err != nil {
		return err
	}
	if seq <= 1 {
		return nil
	}
	return g.session.Query("DELETE FROM delivery_queue WHERE client_id=? AND kind='progress' AND epoch=? AND seq<?", k.client, k.epoch, seq).WithContext(ctx).Exec()
}
