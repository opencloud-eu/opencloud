// Package metrics defines the metrics of the antivirus service.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// priority is the label with the lane of a scan.
const priority = "priority"

var (
	// Namespace defines the namespace for the defines metrics.
	Namespace = "opencloud"

	// Subsystem defines the subsystem for the defines metrics.
	Subsystem = "antivirus"

	scansQueued = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: Namespace,
		Subsystem: Subsystem,
		Name:      "scans_queued_total",
		Help:      "Number of scans queued, by priority",
	}, []string{priority})
	scansWaiting = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: Namespace,
		Subsystem: Subsystem,
		Name:      "scans_waiting",
		Help:      "Number of queued scans that no worker has started yet, by priority",
	}, []string{priority})
	scanWait = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: Namespace,
		Subsystem: Subsystem,
		Name:      "scan_wait_seconds",
		Help:      "Time a scan waited in the queue before a worker started it, by priority",
		Buckets:   []float64{0.1, 0.5, 1, 5, 10, 30, 60, 300, 900, 3600, 14400},
	}, []string{priority})
)

// Metrics defines the available metrics of this service.
type Metrics struct {
	ScansQueued  *prometheus.CounterVec
	ScansWaiting *prometheus.GaugeVec
	ScanWait     *prometheus.HistogramVec
}

// New initializes the available metrics.
func New() *Metrics {
	return &Metrics{
		ScansQueued:  scansQueued,
		ScansWaiting: scansWaiting,
		ScanWait:     scanWait,
	}
}
