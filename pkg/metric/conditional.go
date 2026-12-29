package metric

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Only the operation outcome is a label. Client IDs and partitions are unbounded.
var (
	ConditionalWaiting = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "skytree_scylla_conditional_waiting", Help: "Requests waiting for a conditional write permit.",
	})
	ConditionalActive = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "skytree_scylla_conditional_active", Help: "Conditional writes holding a permit.",
	})
	ConditionalWait = promauto.NewHistogram(prometheus.HistogramOpts{
		Name: "skytree_scylla_conditional_wait_seconds", Help: "Time until a conditional write permit is granted, excluding cancellations.", Buckets: defaultDurationBuckets,
	})
	ConditionalHold = promauto.NewHistogram(prometheus.HistogramOpts{
		Name: "skytree_scylla_conditional_hold_seconds", Help: "Time holding a permit through driver result close.", Buckets: defaultDurationBuckets,
	})
	ConditionalResults = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "skytree_scylla_conditional_results_total", Help: "Conditional writes by admission or driver result.",
	}, []string{"result"})
	AppendRetries = promauto.NewCounter(prometheus.CounterOpts{
		Name: "skytree_scylla_append_retries_total", Help: "Additional single-task enqueue attempts after ambiguous writes or rejected conditions.",
	})
)
