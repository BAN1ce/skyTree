package scyllastore

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BAN1ce/skyTree/config"
)

func TestConditionalLimitIndependentOfPool(t *testing.T) {
	for _, tc := range []struct{ limit, connections, want int }{{0, 0, 1}, {0, 8, 8}, {16, 8, 16}, {16, 32, 16}, {32, 16, 32}} {
		got := conditionalWriteLimit(tc.limit, tc.connections)
		if got != tc.want {
			t.Fatalf("%+v got %d", tc, got)
		}
		s := &gocqlSession{conditional: make(chan struct{}, got)}
		for range tc.want {
			if err := s.acquire(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := s.acquire(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal("full limiter should cancel")
		}
		s.release()
		if err := s.acquire(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := NewDeliveryQueueStore(config.Cassandra{ConditionalWriteLimit: -1}); err == nil || err.Error() != "conditional_write_limit must be non-negative" {
		t.Fatalf("bad limit: %v", err)
	}
}

func TestCancelledConditionalWriteNeverTakesFreeSlot(t *testing.T) {
	s := &gocqlSession{conditional: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 64 {
		if err := s.acquire(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled request took a free permit: %v", err)
		}
	}
	if len(s.conditional) != 0 {
		t.Fatal("permit leaked")
	}
}

func TestConditionalQueueCancellationAndReuse(t *testing.T) {
	s := &gocqlSession{conditional: make(chan struct{}, 1)}
	require.NoError(t, s.acquire(t.Context()))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := s.runConditional(ctx, func() (bool, error) { return false, errors.New("unexpected write") })
		done <- err
	}()
	require.Eventually(t, func() bool { return testutil.ToFloat64(metric.ConditionalWaiting) == 1 }, time.Second, time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("stuck waiting for permit")
	}
	require.Equal(t, 0., testutil.ToFloat64(metric.ConditionalWaiting))
	require.Len(t, s.conditional, 1)
	s.release()
	for _, tc := range []struct {
		result  string
		applied bool
		err     error
	}{
		{"rejected", false, nil}, {"error", true, errors.New("close failed")}, {"applied", true, nil},
	} {
		counter := metric.ConditionalResults.WithLabelValues(tc.result)
		before := testutil.ToFloat64(counter)
		applied, err := s.runConditional(t.Context(), func() (bool, error) {
			require.Equal(t, 1., testutil.ToFloat64(metric.ConditionalActive))
			return tc.applied, tc.err
		})
		require.Equal(t, tc.applied, applied)
		require.ErrorIs(t, err, tc.err)
		require.Equal(t, before+1, testutil.ToFloat64(counter))
		require.Empty(t, s.conditional)
		require.Equal(t, 0., testutil.ToFloat64(metric.ConditionalActive))
	}
}

func TestConditionalBudgetUnderConcurrentLoad(t *testing.T) {
	for _, limit := range []int{7, 8, 9} {
		s := &gocqlSession{conditional: make(chan struct{}, conditionalWriteLimit(limit, 8))}
		barrier := make(chan struct{})
		var active, peak, completed atomic.Int32
		var wg sync.WaitGroup
		for range 64 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ok, err := s.runConditional(t.Context(), func() (bool, error) {
					n := active.Add(1)
					for old := peak.Load(); old < n && !peak.CompareAndSwap(old, n); old = peak.Load() {
					}
					<-barrier
					active.Add(-1)
					return true, nil
				})
				if ok && err == nil {
					completed.Add(1)
				}
			}()
		}
		reached := assert.Eventually(t, func() bool {
			return int(active.Load()) == limit && testutil.ToFloat64(metric.ConditionalWaiting) == float64(64-limit)
		}, 2*time.Second, time.Millisecond)
		close(barrier)
		wg.Wait()
		require.True(t, reached)
		require.Equal(t, int32(limit), peak.Load())
		require.Equal(t, int32(64), completed.Load())
		require.Empty(t, s.conditional)
	}
}
