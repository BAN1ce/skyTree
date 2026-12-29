package client

import (
	"context"
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/delivery"
	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/google/uuid"
)

// scanSeq 仅表示发送循环扫到了哪里，ack 才是持久化完成位置。两者不能混用。
// 例如 41 等待 PUBACK、42 为已发送的 QoS0，必须等 41 完成后才能提交到 42。
// 收包和发送协程共享 done，提交失败时保留记录，下一轮按连续前缀重试。
type deliveryProgress struct {
	sync.Mutex
	flush  sync.Mutex // 仅串行化提交者，接收 ACK 不等待数据库。
	loaded bool
	ack    int64
	done   map[int64]deliveryCompletion
}
type deliveryCompletion struct {
	ts       time.Time
	taskID   uuid.UUID
	group    string
	sharedID uuid.UUID
}

func (c *Client) deliveryAlreadySent(seq int64) bool {
	p := &c.deliveryProgress
	p.Lock()
	_, done := p.done[seq]
	committed := seq <= p.ack
	p.Unlock()
	if committed || done {
		return true
	}
	s := c.outgoingInflight
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, e := range s.m {
		if e != nil && e.Seq == seq {
			return true
		}
	}
	return false
}

func (c *Client) finishDelivery(ctx context.Context, cs delivery.CursorStore, seq int64, ts time.Time, id uuid.UUID, group string, sharedID uuid.UUID) error {
	p := &c.deliveryProgress
	p.Lock()
	if seq > p.ack {
		if p.done == nil {
			p.done = make(map[int64]deliveryCompletion)
		}
		p.done[seq] = deliveryCompletion{ts, id, group, sharedID}
	}
	p.Unlock()
	// An active runner commits the contiguous prefix after draining its batch.
	// ACK processing must stay independent of a remote cursor transaction.
	if c.deliveryWakeCh != nil {
		c.wakeDeliveryProgress()
		return nil
	}
	return c.flushDeliveryProgress(ctx, cs)
}

func (c *Client) flushDeliveryProgress(ctx context.Context, cs delivery.CursorStore) error {
	p := &c.deliveryProgress
	p.flush.Lock()
	defer p.flush.Unlock()
	p.Lock()
	pending, loaded := len(p.done), p.loaded
	p.Unlock()
	if pending == 0 {
		return nil
	}
	id, epoch := c.getID(), c.getStateEpoch()
	if !loaded {
		cur, err := cs.ReadCursor(ctx, store.DeliveryCursorReadRequest{ClientID: id, ExpectedStateEpoch: epoch})
		if err != nil {
			return err
		}
		p.Lock()
		if cur != nil {
			p.ack = cur.AckSeq
			for seq := range p.done {
				if seq <= p.ack {
					delete(p.done, seq)
				}
			}
		}
		p.loaded = true
		p.Unlock()
	}
	p.Lock()
	end := p.ack
	for {
		if _, ok := p.done[end+1]; !ok {
			break
		}
		end++
	}
	if end == p.ack {
		p.Unlock()
		return nil
	}
	last := p.done[end]
	p.Unlock()

	if err := cs.AdvanceCursor(ctx, store.DeliveryCursor{ClientID: id, StateEpoch: epoch, UpdatedTS: time.Now(), LastTS: last.ts, LastTaskID: last.taskID, AckSeq: end}); err != nil {
		return err
	}
	p.Lock()
	defer p.Unlock()
	for p.ack < end {
		p.ack++
		e := p.done[p.ack]
		delete(p.done, p.ack)
		path := "normal"
		if e.group != "" {
			path = "shared"
		}
		metric.RecordDeliveryCursorLag(path, time.Since(e.ts))
		// The shared consumer completes its assignment once the queue accepts it.
	}
	return nil
}

// 进度与新任务分别合并，任一信号先被消费都不会覆盖另一类。
func (c *Client) wakeDeliveryProgress() {
	if c.deliveryProgressCh == nil {
		c.WakeDeliveryRunner()
		return
	}
	select {
	case c.deliveryProgressCh <- struct{}{}:
	default:
	}
}
