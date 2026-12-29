package logger

import (
	"io"
	stdlog "log"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/pkg"
	"github.com/rs/zerolog"
	"gopkg.in/natefinch/lumberjack.v2"
)

var Logger = newDefaultLogger()

// DefaultCtxHook 默认的上下文Hook
// 自动添加客户端ID和上下文ID到日志中
type DefaultCtxHook struct{}

// Run 实现zerolog.Hook接口
func (c *DefaultCtxHook) Run(e *zerolog.Event, level zerolog.Level, message string) {
	ctx := e.GetCtx()
	if ctx != nil {
		// 添加客户端ID
		clientID := pkg.GetClientID(ctx)
		if clientID != "" {
			e.Str("client_id", clientID)
		}

		// 添加上下文ID
		ctxID := pkg.GetContextID(ctx)
		if ctxID != "" {
			e.Str("context_id", ctxID)
		}
	}
}

func init() {
	zerolog.TimeFieldFormat = time.RFC3339Nano
}

// SkyLogger 对外保持同一个 zerolog 实例，重载只替换后台配置。
type SkyLogger struct {
	zerolog.Logger
	target logTarget
}

type logState struct {
	output io.Writer
	config config.Log
	hook   zerolog.Hook
}

type logTarget struct {
	current atomic.Pointer[logState]
}

func (t *logTarget) Write(p []byte) (int, error) {
	return t.current.Load().output.Write(p)
}

func (t *logTarget) Run(e *zerolog.Event, level zerolog.Level, message string) {
	if hook := t.current.Load().hook; hook != nil {
		hook.Run(e, level, message)
	}
}

func newDefaultLogger() *SkyLogger {
	l := &SkyLogger{}
	l.target.current.Store(&logState{output: io.Discard, config: defaultLogConfig()})
	l.Logger = zerolog.New(&l.target).With().Timestamp().Logger().Hook(&l.target)
	return l
}

func (l *SkyLogger) snapshot() *logState {
	if state := l.target.current.Load(); state != nil {
		return state
	}
	return &logState{output: io.Discard, config: defaultLogConfig()}
}

func defaultLogConfig() config.Log {
	return config.Log{
		Level:            "info",
		File:             "",
		MaxSize:          100,
		MaxAge:           30,
		MaxBackups:       10,
		Compress:         true,
		GinMode:          "release",
		GinConsoleOutput: false,
		StartupReport:    true,
	}
}

// LoadForTest 为测试环境加载日志系统
func LoadForTest() {
	LoadWithHook(nil, defaultLogConfig())
}

// Load 加载日志系统（使用默认hook）
func Load() {
	LoadWithHook(&DefaultCtxHook{}, defaultLogConfig())
}

// LoadWithHook 使用指定的hook加载日志系统
func LoadWithHook(hook zerolog.Hook, cfg config.Log) {
	if cfg.Level == "" {
		cfg = defaultLogConfig()
	}

	level, err := zerolog.ParseLevel(cfg.Level)
	if err != nil {
		defaultCfg := defaultLogConfig()
		level, _ = zerolog.ParseLevel(defaultCfg.Level)
		stdlog.Printf("logger: invalid level %q, fallback to %q: %v", cfg.Level, defaultCfg.Level, err)
		cfg.Level = defaultCfg.Level
	}

	// 设置全局日志级别
	zerolog.SetGlobalLevel(level)

	// 创建日志输出器
	consoleOutput := zerolog.ConsoleWriter{
		Out:        os.Stderr,
		TimeFormat: time.RFC3339Nano,
	}
	output := io.Writer(consoleOutput)
	if cfg.File != "" {
		// 确保日志目录存在
		logDir := filepath.Dir(cfg.File)
		if err := os.MkdirAll(logDir, 0755); err != nil {
			stdlog.Printf("logger: create log dir failed, fallback to console only: dir=%q err=%v", logDir, err)
		} else {
			// 创建文件轮转器
			fileRotator := &lumberjack.Logger{
				Filename:   cfg.File,
				MaxSize:    cfg.MaxSize, // MB
				MaxAge:     cfg.MaxAge,  // 天
				MaxBackups: cfg.MaxBackups,
				Compress:   cfg.Compress,
			}

			// 同时输出到文件和控制台
			output = io.MultiWriter(consoleOutput, fileRotator)
		}
	}

	Logger.target.current.Store(&logState{output: output, config: cfg, hook: hook})
}

// GetConfig 获取当前日志配置
func (l *SkyLogger) GetConfig() config.Log {
	return l.snapshot().config
}

// Reload 重新加载日志配置
func (l *SkyLogger) Reload() {
	state := l.snapshot()
	LoadWithHook(state.hook, state.config)
	// Ensure Dragonboat log level is synced after reload.
	SyncDragonboatLogLevelFromSkyLogger()
}

// ReloadWithHook 使用新的hook重新加载日志配置
func (l *SkyLogger) ReloadWithHook(hook zerolog.Hook) {
	LoadWithHook(hook, l.snapshot().config)
	// Ensure Dragonboat log level is synced after reload.
	SyncDragonboatLogLevelFromSkyLogger()
}

// SetLevel 动态设置日志级别
func (l *SkyLogger) SetLevel(level string) error {
	logLevel, err := zerolog.ParseLevel(level)
	if err != nil {
		return err
	}
	zerolog.SetGlobalLevel(logLevel)
	// Keep Dragonboat log level in sync with SkyTree's runtime updates.
	SyncDragonboatLogLevelFromSkyLogger()
	return nil
}

// GetHook 获取当前使用的hook
func (l *SkyLogger) GetHook() zerolog.Hook {
	return l.snapshot().hook
}
