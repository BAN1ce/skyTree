package client

import (
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/internal/broker/delivery"
	"github.com/BAN1ce/skyTree/logger"
	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

func TestReadDeliveryTasksForRunner_PropagatesContextExit(t *testing.T) {
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	tests := []struct {
		name     string
		cancel   bool
		wantExit bool
	}{
		{
			name:     "recheck_ctx_cancelled",
			cancel:   true,
			wantExit: true,
		},
		{
			name:     "recheck_without_cancel",
			cancel:   false,
			wantExit: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c1, c2 := net.Pipe()
			t.Cleanup(func() {
				_ = c1.Close()
				_ = c2.Close()
			})

			var readCalls atomic.Int64
			cs := &fakeCursorStore{
				readTasksFn: func(ctx context.Context, clientID string, lastTS time.Time, lastTaskID uuid.UUID, limit int) ([]*store.DeliveryTask, error) {
					readCalls.Add(1)
					return nil, errors.New("read failed")
				},
			}

			cl := NewClient(c1)
			cl.ID = "test-client"
			cl.ctx, cl.cancel = context.WithCancelCause(context.Background())
			cl.deliveryWakeCh = make(chan struct{}, 1)
			cl.deliveryWakeCh <- struct{}{}

			runnerCfg := config.DeliveryRunner{
				WakeMaxWait:                 time.Minute,
				WakeReadRetryMaxAttempts:    5,
				WakeReadRetryBackoffInitial: 20 * time.Millisecond,
				WakeReadRetryBackoffMax:     20 * time.Millisecond,
			}

			done := make(chan struct {
				exit bool
			}, 1)
			go func() {
				if tt.cancel {
					go func() {
						time.Sleep(5 * time.Millisecond)
						cl.cancel(nil)
					}()
				}
				_, exit := cl.readDeliveryTasksForRunner(runnerQueue{storage: cs, clientID: cl.getID(), epoch: cl.getStateEpoch()}, runnerCfg, 200, time.Time{}, uuid.Nil)
				done <- struct{ exit bool }{exit: exit}
			}()

			select {
			case got := <-done:
				if got.exit != tt.wantExit {
					t.Fatalf("exit = %v, want %v", got.exit, tt.wantExit)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("readDeliveryTasksForRunner did not return in time")
			}
		})
	}
}

func TestRunClientDeliveryRunner_ExitsAfterContextCancel(t *testing.T) {
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	c1, c2 := net.Pipe()
	defer func() {
		_ = c1.Close()
		_ = c2.Close()
	}()

	cs := &fakeCursorStore{
		readTasksFn: func(ctx context.Context, clientID string, lastTS time.Time, lastTaskID uuid.UUID, limit int) ([]*store.DeliveryTask, error) {
			return nil, nil
		},
	}

	cl := NewClient(c1)
	cl.ID = "test-client"
	cl.ctx, cl.cancel = context.WithCancelCause(context.Background())
	cl.deliveryWakeCh = make(chan struct{}, 1)
	cl.component = &Component{
		deliveryCursorStore: delivery.CursorStore(cs),
	}

	exited := make(chan struct{})
	go func() {
		cl.runClientDeliveryRunner(cl.getID(), cl.getStateEpoch())
		close(exited)
	}()

	time.Sleep(20 * time.Millisecond)
	cl.cancel(nil)

	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("runClientDeliveryRunner did not exit after context cancel")
	}
}
