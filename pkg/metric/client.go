package metric

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	ClientOnline = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "skytree_mqtt_clients_online",
		Help: "Current number of online MQTT clients.",
	})

	ClientConnectEvent = promauto.NewCounter(prometheus.CounterOpts{
		Name: "skytree_mqtt_client_connect_total",
		Help: "Total number of MQTT client connect attempts.",
	})

	ClientConnectSuccessEvent = promauto.NewCounter(prometheus.CounterOpts{
		Name: "skytree_mqtt_client_connect_success_total",
		Help: "Total number of successful MQTT client connects.",
	})

	ClientConnectFailedEvent = promauto.NewCounter(prometheus.CounterOpts{
		Name: "skytree_mqtt_client_connect_failures_total",
		Help: "Total number of failed MQTT client connects.",
	})

	ClientDisconnectRequestEvent = promauto.NewCounter(prometheus.CounterOpts{
		Name: "skytree_mqtt_client_disconnect_total",
		Help: "Total number of MQTT client disconnects.",
	})

	MQTTConnectionsActive = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "skytree_mqtt_connections_active",
		Help: "Current number of admitted MQTT transport connections, including connections still establishing.",
	})

	MQTTConnectionRejectionsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "skytree_mqtt_connection_rejections_total",
		Help: "Total number of rejected MQTT transport connections by reason.",
	}, []string{"reason"})

	MQTTConnectionEstablishmentTimeoutsTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "skytree_mqtt_connection_establishment_timeouts_total",
		Help: "Total number of MQTT connections closed because establishment timed out.",
	})
)

func RecordMQTTConnectionRejected(reason string) {
	if reason != "limit" {
		reason = unknownLabel
	}
	MQTTConnectionRejectionsTotal.WithLabelValues(reason).Inc()
}
