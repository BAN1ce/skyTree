package metric

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// $SYS 客户端生命周期事件发布相关指标。
var (
	// SysEventsPublished 统计成功发布到 $SYS 的生命周期事件数量。
	SysEventsPublished = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "skytree_sys_events_published_total",
		Help: "Total number of client lifecycle events published to $SYS topics.",
	}, []string{"event", "node"})

	// SysEventsDropped 统计因队列满或发布失败被丢弃的事件数量。
	SysEventsDropped = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "skytree_sys_events_dropped_total",
		Help: "Total number of $SYS lifecycle events dropped (queue_full or publish_error).",
	}, []string{"event", "reason"})

	// SysEventPublishDuration 记录单次 $SYS 事件发布耗时。
	SysEventPublishDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "skytree_sys_event_publish_duration_seconds",
		Help:    "Duration of publishing a single $SYS lifecycle event.",
		Buckets: prometheus.DefBuckets,
	}, []string{"event"})
)

// RecordSysEventPublished 记录一次成功发布。
func RecordSysEventPublished(event, node string) {
	SysEventsPublished.WithLabelValues(event, node).Inc()
}

// RecordSysEventDropped 记录一次丢弃。reason 取值:queue_full | publish_error。
func RecordSysEventDropped(event, reason string) {
	SysEventsDropped.WithLabelValues(event, reason).Inc()
}
