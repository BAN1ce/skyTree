package main

import (
	"context"
	"os"

	"github.com/BAN1ce/skyTree/internal/cmdruntime"
	"github.com/BAN1ce/skyTree/internal/version"
)

// @title           SkyTree API
// @version         1.0

// @host      localhost:8080
// @BasePath  /api/v1

// @securityDefinitions.basic  BasicAuth
func main() {
	ctx, cancel := context.WithCancel(context.Background())
	options := cmdruntime.ParseStartupOptions()
	if options.ShowVersion {
		version.PrintVersionInfo()
		os.Exit(0)
	}
	reporter := cmdruntime.NewBufferedStartupReporter(os.Stdout)
	orchestrator := cmdruntime.NewStartupOrchestrator(reporter)
	result, err := orchestrator.Start(ctx, options)
	if err != nil {
		cmdruntime.ExitWithError("startup failed: %v", err)
	}

	shutdown := cmdruntime.NewShutdownController(result.Config.Server.Shutdown)
	shutdown.Wait(result.App)
	if err := shutdown.Close(result.App, cancel); err != nil {
		cmdruntime.ExitAfterShutdown(err)
	}
	os.Exit(0)
}
