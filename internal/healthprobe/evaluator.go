package healthprobe

import (
	"net/http"
)

// Reason describes why a probe is not ready without exposing internal errors.
type Reason string

const (
	ReasonNotStarted       Reason = "not_started"
	ReasonShuttingDown     Reason = "shutting_down"
	ReasonClusterUnhealthy Reason = "cluster_unhealthy"
	ReasonHealthCheckerNil Reason = "health_checker_unavailable"
)

// Kind identifies a Kubernetes-style health probe.
type Kind string

const (
	KindHealth    Kind = "health"
	KindLiveness  Kind = "liveness"
	KindReadiness Kind = "readiness"
	KindStartup   Kind = "startup"
)

// ClusterHealthChecker reports whether hosted clusters are ready to accept traffic.
type ClusterHealthChecker interface {
	IsReady() bool
}

// Evaluator evaluates HTTP health probe requests.
type Evaluator struct {
	started        func() bool
	shuttingDown   func() bool
	clusterEnabled bool
	clusters       ClusterHealthChecker
}

// NewEvaluator builds a probe evaluator from runtime callbacks.
func NewEvaluator(
	started func() bool,
	shuttingDown func() bool,
	clusterEnabled bool,
	clusters ClusterHealthChecker,
) *Evaluator {
	return &Evaluator{
		started:        started,
		shuttingDown:   shuttingDown,
		clusterEnabled: clusterEnabled,
		clusters:       clusters,
	}
}

// Result is the outcome of evaluating a probe.
type Result struct {
	HTTPStatus int
	Status     string
	Probe      Kind
	Reason     Reason
}

// Evaluate returns the probe result for the requested kind.
func (e *Evaluator) Evaluate(kind Kind) Result {
	switch kind {
	case KindStartup:
		return e.evaluateStartup()
	case KindLiveness:
		return e.evaluateLiveness()
	case KindHealth, KindReadiness:
		return e.evaluateReadiness(kind)
	default:
		return Result{
			HTTPStatus: http.StatusServiceUnavailable,
			Status:     "not_ready",
			Probe:      kind,
			Reason:     ReasonNotStarted,
		}
	}
}

func (e *Evaluator) evaluateStartup() Result {
	if e.started != nil && e.started() {
		return okResult(KindStartup)
	}
	return notReadyResult(KindStartup, ReasonNotStarted)
}

func (e *Evaluator) evaluateLiveness() Result {
	return okResult(KindLiveness)
}

func (e *Evaluator) evaluateReadiness(kind Kind) Result {
	if e.shuttingDown != nil && e.shuttingDown() {
		return notReadyResult(kind, ReasonShuttingDown)
	}
	if !e.clusterEnabled {
		return okResult(kind)
	}
	if e.clusters == nil {
		return notReadyResult(kind, ReasonHealthCheckerNil)
	}
	if !e.clusters.IsReady() {
		return notReadyResult(kind, ReasonClusterUnhealthy)
	}
	return okResult(kind)
}

func okResult(kind Kind) Result {
	return Result{
		HTTPStatus: http.StatusOK,
		Status:     "ok",
		Probe:      kind,
	}
}

func notReadyResult(kind Kind, reason Reason) Result {
	return Result{
		HTTPStatus: http.StatusServiceUnavailable,
		Status:     "not_ready",
		Probe:      kind,
		Reason:     reason,
	}
}
