package healthprobe

import (
	"net/http"
	"testing"
)

type stubClusterHealth struct {
	ready bool
}

func (s stubClusterHealth) IsReady() bool {
	return s.ready
}

func TestEvaluatorReadinessFailClosed(t *testing.T) {
	tests := []struct {
		name           string
		started        bool
		shuttingDown   bool
		clusterEnabled bool
		clusters       ClusterHealthChecker
		kind           Kind
		wantStatus     int
		wantReason     Reason
	}{
		{
			name:       "startup_not_started",
			kind:       KindStartup,
			wantStatus: http.StatusServiceUnavailable,
			wantReason: ReasonNotStarted,
		},
		{
			name:       "liveness_always_ok",
			kind:       KindLiveness,
			wantStatus: http.StatusOK,
		},
		{
			name:           "readiness_missing_checker",
			started:        true,
			clusterEnabled: true,
			kind:           KindReadiness,
			wantStatus:     http.StatusServiceUnavailable,
			wantReason:     ReasonHealthCheckerNil,
		},
		{
			name:           "readiness_not_ready",
			started:        true,
			clusterEnabled: true,
			clusters:       stubClusterHealth{ready: false},
			kind:           KindReadiness,
			wantStatus:     http.StatusServiceUnavailable,
			wantReason:     ReasonClusterUnhealthy,
		},
		{
			name:           "readiness_ok",
			started:        true,
			clusterEnabled: true,
			clusters:       stubClusterHealth{ready: true},
			kind:           KindReadiness,
			wantStatus:     http.StatusOK,
		},
		{
			name:           "health_uses_live_readiness",
			started:        true,
			clusterEnabled: true,
			clusters:       stubClusterHealth{ready: false},
			kind:           KindHealth,
			wantStatus:     http.StatusServiceUnavailable,
			wantReason:     ReasonClusterUnhealthy,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := NewEvaluator(
				func() bool { return tt.started },
				func() bool { return tt.shuttingDown },
				tt.clusterEnabled,
				tt.clusters,
			)
			got := e.Evaluate(tt.kind)
			if got.HTTPStatus != tt.wantStatus {
				t.Fatalf("HTTPStatus = %d, want %d", got.HTTPStatus, tt.wantStatus)
			}
			if tt.wantReason != "" && got.Reason != tt.wantReason {
				t.Fatalf("Reason = %q, want %q", got.Reason, tt.wantReason)
			}
		})
	}
}
