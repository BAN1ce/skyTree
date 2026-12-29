package config

import (
	"context"
	"fmt"
	"time"
)

// Shutdown configures graceful shutdown budgets for runtime components.
type Shutdown struct {
	GraceTimeout       time.Duration `yaml:"grace_timeout" env:"SERVER_SHUTDOWN_GRACE_TIMEOUT" env-default:"30s"`
	BrokerClientWait   time.Duration `yaml:"broker_client_wait" env-default:"20s"`
	BrokerListenerWait time.Duration `yaml:"broker_listener_wait" env-default:"10s"`
	GRPCStop           time.Duration `yaml:"grpc_stop" env-default:"8s"`
	HTTPStop           time.Duration `yaml:"http_stop" env-default:"5s"`
	WillDrain          time.Duration `yaml:"will_drain" env-default:"8s"`
	RemoveNode         time.Duration `yaml:"remove_node" env-default:"3s"`
}

func DefaultShutdownConfig() Shutdown {
	return Shutdown{
		GraceTimeout:       30 * time.Second,
		BrokerClientWait:   20 * time.Second,
		BrokerListenerWait: 10 * time.Second,
		GRPCStop:           8 * time.Second,
		HTTPStop:           5 * time.Second,
		WillDrain:          8 * time.Second,
		RemoveNode:         3 * time.Second,
	}
}

func ShutdownWithDefaults(s Shutdown) Shutdown {
	def := DefaultShutdownConfig()
	if s.GraceTimeout <= 0 {
		s.GraceTimeout = def.GraceTimeout
	}
	if s.BrokerClientWait <= 0 {
		s.BrokerClientWait = def.BrokerClientWait
	}
	if s.BrokerListenerWait <= 0 {
		s.BrokerListenerWait = def.BrokerListenerWait
	}
	if s.GRPCStop <= 0 {
		s.GRPCStop = def.GRPCStop
	}
	if s.HTTPStop <= 0 {
		s.HTTPStop = def.HTTPStop
	}
	if s.WillDrain <= 0 {
		s.WillDrain = def.WillDrain
	}
	if s.RemoveNode <= 0 {
		s.RemoveNode = def.RemoveNode
	}
	return s
}

func (s Shutdown) Validate() error {
	s = ShutdownWithDefaults(s)
	if s.GraceTimeout < 10*time.Second {
		return fmt.Errorf("server.shutdown.grace_timeout must be at least 10s")
	}
	for _, check := range []struct {
		name string
		d    time.Duration
	}{
		{"broker_client_wait", s.BrokerClientWait},
		{"broker_listener_wait", s.BrokerListenerWait},
		{"grpc_stop", s.GRPCStop},
		{"http_stop", s.HTTPStop},
		{"will_drain", s.WillDrain},
		{"remove_node", s.RemoveNode},
	} {
		if check.d <= 0 {
			return fmt.Errorf("server.shutdown.%s must be positive", check.name)
		}
		if check.d > s.GraceTimeout {
			return fmt.Errorf("server.shutdown.%s must not exceed grace_timeout", check.name)
		}
	}
	return nil
}

// Budget returns the lesser of fallback and the remaining time until ctx expires.
func Budget(ctx context.Context, fallback time.Duration) time.Duration {
	if fallback <= 0 {
		return 0
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return fallback
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return 0
	}
	if remaining < fallback {
		return remaining
	}
	return fallback
}
