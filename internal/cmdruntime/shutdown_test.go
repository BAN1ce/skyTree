package cmdruntime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/internal/app/lifecycle"
	"github.com/BAN1ce/skyTree/logger"
	"github.com/rs/zerolog"
	"io"
)

type slowCloseComponent struct {
	name  string
	delay time.Duration
}

func (c slowCloseComponent) Start(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func (c slowCloseComponent) Close(ctx context.Context) error {
	select {
	case <-time.After(c.delay):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c slowCloseComponent) Name() string {
	return c.name
}

func TestRunnerCloseRespectsDeadline(t *testing.T) {
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	tests := []struct {
		name      string
		grace     time.Duration
		closeWait time.Duration
		wantErr   bool
	}{
		{name: "closes_within_grace", grace: 200 * time.Millisecond, closeWait: 20 * time.Millisecond, wantErr: false},
		{name: "exceeds_grace", grace: 50 * time.Millisecond, closeWait: 200 * time.Millisecond, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			runner := lifecycle.NewRunner(ctx, []lifecycle.ManagedComponent{
				{
					Component:    slowCloseComponent{name: "slow", delay: tt.closeWait},
					Critical:     true,
					StartMode:    lifecycle.StartModeBlocking,
					StartupGrace: 10 * time.Millisecond,
				},
			})
			if err := runner.Start(); err != nil {
				t.Fatalf("runner start failed: %v", err)
			}

			closeCtx, closeCancel := context.WithTimeout(context.Background(), tt.grace)
			err := runner.Close(closeCtx)
			closeCancel()

			if tt.wantErr {
				if err == nil {
					t.Fatal("expected close timeout error")
				}
				if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected close error: %v", err)
			}
		})
	}
}

func TestShutdownConfigValidate(t *testing.T) {
	cfg := config.DefaultShutdownConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default shutdown config invalid: %v", err)
	}
}
