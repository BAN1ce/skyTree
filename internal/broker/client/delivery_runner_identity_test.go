package client

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/config"
	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/stretchr/testify/require"
)

type identityCursorStore struct {
	fakeCursorStore
	cursor chan store.DeliveryCursorReadRequest
	tasks  chan store.DeliveryReadRequest
}

func (s *identityCursorStore) ReadCursor(ctx context.Context, req store.DeliveryCursorReadRequest) (*store.DeliveryCursor, error) {
	select {
	case s.cursor <- req:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &store.DeliveryCursor{AckSeq: 7}, nil
}

func (s *identityCursorStore) ReadTasks(ctx context.Context, req store.DeliveryReadRequest) ([]*store.DeliveryTask, error) {
	n := s.readTasksCalls.Add(1)
	select {
	case s.tasks <- req:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if n == 2 {
		return nil, errors.New("retry wake read")
	}
	return nil, nil
}

// CONNECT 与 PUBLISH 都在持有客户端写锁时执行。读队列不能等这个锁。
func TestDeliveryRunnerIdentityDuringPublish(t *testing.T) {
	for _, phase := range []string{"connect", "wake"} {
		t.Run(phase, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			cs := &identityCursorStore{cursor: make(chan store.DeliveryCursorReadRequest, 1), tasks: make(chan store.DeliveryReadRequest, 4)}
			c := NewClient(a)
			c.ctx, c.cancel = context.WithCancelCause(t.Context())
			defer c.cancel(nil)
			c.ID = "tenant/device"
			c.setStateEpoch(42)
			c.component = &Component{deliveryCursorStore: cs}
			c.component.cfg.DeliveryConfig = config.DeliveryRunner{WakeMaxWait: time.Minute, WakeReadRetryMaxAttempts: 1, WakeReadRetryBackoffInitial: time.Millisecond}
			if phase == "connect" {
				c.mux.Lock()
				defer c.mux.Unlock()
			}
			c.StartClientDeliveryRunner()
			select {
			case r := <-cs.cursor:
				require.Equal(t, c.ID, r.ClientID)
				require.Equal(t, uint64(42), r.ExpectedStateEpoch)
			case <-time.After(time.Second):
				t.Fatal("cursor load blocked by client lock")
			}
			for i := 0; i < 3; i++ {
				if i == 1 {
					if phase == "wake" {
						c.mux.Lock()
						defer c.mux.Unlock()
					}
					c.WakeDeliveryRunner()
				}
				select {
				case r := <-cs.tasks:
					require.Equal(t, c.ID, r.ClientID)
					require.Equal(t, uint64(42), r.ExpectedStateEpoch)
					require.Equal(t, int64(7), r.AfterSeq)
				case <-time.After(time.Second):
					t.Fatalf("queue read %d blocked by client lock", i)
				}
			}
		})
	}
}
