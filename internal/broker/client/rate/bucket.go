package rate

import (
	"context"

	"github.com/BAN1ce/skyTree/logger"
)

// Bucket tracks occupied slots. An empty channel leaves the entire window available.
type Bucket struct {
	ch  chan struct{}
	num int
}

// NewBucket creates a window of num slots. Non-positive sizes are unlimited.
func NewBucket(num int) *Bucket {
	b := &Bucket{num: num}
	if num > 0 {
		b.ch = make(chan struct{}, num)
	}
	return b
}

func (b *Bucket) GetToken(ctx context.Context) {
	if b.num <= 0 {
		return
	}
	select {
	case <-ctx.Done():
		logger.Logger.Debug().Msg("context done")
	case b.ch <- struct{}{}:
	}
}

func (b *Bucket) TryGetToken() bool {
	if b == nil {
		return false
	}
	if b.num <= 0 {
		return true
	}
	select {
	case b.ch <- struct{}{}:
		return true
	default:
		return false
	}
}

// PutToken releases one occupied slot.
func (b *Bucket) PutToken() {
	if b.num <= 0 {
		return
	}
	select {
	case <-b.ch:
	default:
		logger.Logger.Error().Int("capacity", b.num).Msg("cannot return token without an occupied slot")
	}
}

func (b *Bucket) RemainingToken() int {
	return cap(b.ch) - len(b.ch)
}

func (b *Bucket) Capacity() int {
	if b == nil {
		return 0
	}
	return b.num
}
