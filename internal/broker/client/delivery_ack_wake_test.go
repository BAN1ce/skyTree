package client

import (
	"context"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/config"
	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestAckDoesNotProbeEmptyQueue(t *testing.T) {
	c := NewClient(&bufferConn{})
	c.ID = "runner"
	c.setStateEpoch(1)
	c.ctx, c.cancel = context.WithCancelCause(t.Context())
	defer c.cancel(nil)
	reads := make(chan struct{}, 8)
	writes := make(chan int64, 8)
	cs := &fakeCursorStore{
		readTasksFn: func(context.Context, string, time.Time, uuid.UUID, int) ([]*store.DeliveryTask, error) {
			reads <- struct{}{}
			return nil, nil
		},
		advanceCursorFn: func(_ context.Context, c store.DeliveryCursor) error { writes <- c.AckSeq; return nil },
	}
	c.component.deliveryCursorStore = cs
	c.component.cfg.DeliveryConfig = config.DeliveryRunner{WakeMaxWait: time.Minute}
	c.StartClientDeliveryRunner()
	waitRead := func() {
		t.Helper()
		select {
		case <-reads:
		case <-time.After(time.Second):
			t.Fatal("lost delivery wake")
		}
	}
	waitRead()
	finish := func(seq int64) {
		require.NoError(t, c.finishDelivery(c.ctx, cs, seq, time.Now(), uuid.New(), "", uuid.Nil))
	}
	waitWrite := func(n int64) {
		t.Helper()
		select {
		case seq := <-writes:
			require.Equal(t, n, seq)
		case <-time.After(time.Second):
			t.Fatal("lost progress wake")
		}
	}
	finish(1)
	waitWrite(1)
	require.EqualValues(t, 1, cs.readTasksCalls.Load())
	finish(2)
	c.WakeDeliveryRunner()
	waitWrite(2)
	waitRead()
}

func TestProgressWaitPreservesTaskNotification(t *testing.T) {
	c := NewClient(&bufferConn{})
	c.ctx = t.Context()
	c.deliveryWakeCh = make(chan struct{}, 1)
	c.deliveryProgressCh = make(chan struct{}, 1)
	c.WakeDeliveryRunner()
	c.wakeDeliveryProgress()
	require.True(t, c.waitInflightTick(config.DeliveryRunner{InflightWaitTick: time.Second}))
	require.Equal(t, tasksReady, c.waitForDeliveryWake(time.Second))
	require.Equal(t, probeTimeout, c.waitForDeliveryWake(time.Millisecond))
}
