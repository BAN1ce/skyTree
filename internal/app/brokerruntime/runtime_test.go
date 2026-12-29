package brokerruntime

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/staterouter"
)

func TestBadgerPublishBackpressureHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	limit := 8 * runtime.GOMAXPROCS(0)
	entered := make(chan struct{}, limit)
	release := make(chan struct{})
	done := make(chan error, limit)
	route := limitBadgerPublishes(func(ctx context.Context, _ staterouter.RoutePublishRequest) error {
		entered <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	for range limit {
		go func() { done <- route(ctx, staterouter.RoutePublishRequest{}) }()
	}
	for range limit {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	wait, stop := context.WithCancel(ctx)
	stop()
	if err := route(wait, staterouter.RoutePublishRequest{}); !errors.Is(err, context.Canceled) || len(entered) > 0 {
		t.Fatalf("canceled request reached publish handler or returned wrong error: %v", err)
	}
	close(release)
	for range limit {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if err := route(ctx, staterouter.RoutePublishRequest{}); err != nil {
		t.Fatal(err)
	}
}
