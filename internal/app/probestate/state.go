package probestate

import "sync/atomic"

// State tracks process-level readiness for Kubernetes health probes.
type State struct {
	started atomic.Bool
}

func (s *State) MarkStarted() {
	if s == nil {
		return
	}
	s.started.Store(true)
}

func (s *State) MarkStopped() {
	if s == nil {
		return
	}
	s.started.Store(false)
}

func (s *State) Started() bool {
	if s == nil {
		return false
	}
	return s.started.Load()
}
