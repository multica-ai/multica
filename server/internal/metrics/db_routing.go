package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type DBRoutingMetrics struct {
	readRoutes          *prometheus.CounterVec
	watermarkDecisions  *prometheus.CounterVec
	replicaLagMillisecs prometheus.Gauge
}

func NewDBRoutingMetrics() *DBRoutingMetrics {
	return &DBRoutingMetrics{
		readRoutes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "multica_db_read_routes_total",
			Help: "Routing decisions by business, role, and reason; a replica fallback records both the replica selection and primary retry.",
		}, []string{"business", "role", "reason"}),
		watermarkDecisions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "multica_db_read_watermark_total",
			Help: "Whether the replica held every write the client had seen, by business and decision; recorded in shadow and enforce mode.",
		}, []string{"business", "decision"}),
		replicaLagMillisecs: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "multica_db_replica_lag_milliseconds",
			Help: "Most recent replica lag sampled by this API process.",
		}),
	}
}

func (m *DBRoutingMetrics) Collectors() []prometheus.Collector {
	if m == nil {
		return nil
	}
	return []prometheus.Collector{m.readRoutes, m.watermarkDecisions, m.replicaLagMillisecs}
}

func (m *DBRoutingMetrics) RecordReadRoute(business, role, reason string) {
	if m == nil {
		return
	}
	m.readRoutes.WithLabelValues(business, role, reason).Inc()
}

func (m *DBRoutingMetrics) RecordWatermarkDecision(business, decision string) {
	if m == nil {
		return
	}
	m.watermarkDecisions.WithLabelValues(business, decision).Inc()
}

func (m *DBRoutingMetrics) SetReplicaLag(lag time.Duration) {
	if m == nil {
		return
	}
	m.replicaLagMillisecs.Set(float64(lag) / float64(time.Millisecond))
}
