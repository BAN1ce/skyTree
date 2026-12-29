package cmdruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	app2 "github.com/BAN1ce/skyTree/internal/app"
	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/logger"
)

type ShutdownController struct {
	cfg config.Shutdown
}

func NewShutdownController(cfg config.Shutdown) *ShutdownController {
	return &ShutdownController{cfg: config.ShutdownWithDefaults(cfg)}
}

func (c *ShutdownController) Wait(app *app2.App) {
	if app == nil {
		return
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)

	select {
	case sig := <-quit:
		logger.Logger.Info().Str("signal", sig.String()).Msg("received shutdown signal")
	case err := <-app.RunErrors():
		if err != nil {
			logger.Logger.Error().Err(err).Msg("application component exited unexpectedly")
		} else {
			logger.Logger.Info().Msg("application components stopped")
		}
	}
}

func (c *ShutdownController) Close(app *app2.App, cancel func()) error {
	if app == nil {
		return nil
	}

	ctx, cancelTimeout := context.WithTimeout(context.Background(), c.cfg.GraceTimeout)
	defer cancelTimeout()

	if cancel != nil {
		cancel()
	}

	if err := app.Close(ctx); err != nil {
		logger.Logger.Error().Err(err).Msg("app close error")
		return err
	}
	if ctx.Err() != nil {
		logger.Logger.Error().Msg("shutdown grace timeout exceeded")
		return fmt.Errorf("shutdown grace timeout exceeded: %w", ctx.Err())
	}

	logger.Logger.Info().Msg("exit successfully")
	return nil
}

func ExitWithError(format string, args ...any) {
	_, _ = fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

func ExitAfterShutdown(err error) {
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			logger.Logger.Error().Err(err).Msg("forced exit after shutdown timeout")
			os.Exit(1)
		}
		logger.Logger.Error().Err(err).Msg("shutdown failed")
		os.Exit(1)
	}
	os.Exit(0)
}
