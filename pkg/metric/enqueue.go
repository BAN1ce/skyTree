package metric

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// EnqueueStageSeconds includes failed attempts. Stages nest: do not add
// caller and callee durations. Labels are fixed call sites, never client IDs.
var EnqueueStageSeconds = promauto.NewHistogramVec(prometheus.HistogramOpts{
	Name:    "skytree_enqueue_stage_seconds",
	Help:    "Elapsed seconds per delivery stage, including failed attempts.",
	Buckets: []float64{.0001, .00025, .0005, .001, .002, .004, .008, .012, .016, .025, .04, .06, .08, .1, .15, .25, .5, 1, 2, 3, 4, 5, 10},
}, []string{"stage"})

func ObserveEnqueueStage(stage string, start time.Time) {
	EnqueueStageSeconds.WithLabelValues(stage).Observe(time.Since(start).Seconds())
}
