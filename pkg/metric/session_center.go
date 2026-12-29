package metric

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// SessionCenterRequestsTotal 按读写类型和结果统计 Session Center 请求总数。
	SessionCenterRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "skytree_mqtt_session_center_requests_total",
		Help: "Total number of session center requests.",
	}, []string{"operation", "result"})

	// SessionCenterRequestDurationSeconds 按读写类型和结果记录 Session Center 请求耗时。
	SessionCenterRequestDurationSeconds = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "skytree_mqtt_session_center_request_duration_seconds",
		Help:    "Duration of session center requests.",
		Buckets: defaultDurationBuckets,
	}, []string{"operation", "result"})
)

// RecordSessionCenterRequest 以低基数 operation/result 标签记录一次 Session Center 请求。
func RecordSessionCenterRequest(operation string, err error, duration time.Duration) {
	operation = normalizeSessionCenterOperation(operation)
	result := resultFromError(err)
	SessionCenterRequestsTotal.WithLabelValues(operation, result).Inc()
	SessionCenterRequestDurationSeconds.WithLabelValues(operation, result).Observe(durationSeconds(duration))
}

func normalizeSessionCenterOperation(operation string) string {
	switch operation {
	case "read", "write":
		return operation
	default:
		return unknownLabel
	}
}
