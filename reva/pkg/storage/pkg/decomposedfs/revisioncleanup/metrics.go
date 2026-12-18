// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package revisioncleanup

import (
	"context"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
)

// Prometheus metrics of the revision cleanup, e.g. for Grafana dashboards.
//
// They are registered once per process, at package level: a process can create several
// storage drivers, and with them several Services (e.g. the storageprovider and the
// dataprovider each create their own driver), and registering a metric twice panics.
// The gauges describing the queue and the workers are therefore the sum over all Services of
// the process: each Service adds its share when it starts and removes it when it shuts down.
// As a sum can hide one queue being full while another one is empty, QueueFull counts every
// request that found its queue full, which is the most direct sign that the number of workers
// or the queue size is too small.
var (
	// RevisionsDeleted counts the revisions deleted by the cleanup, by the type of their space,
	// see spaceTypeLabel.
	RevisionsDeleted = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "reva_revision_cleanup_revisions_deleted_total",
		Help: "Number of old file revisions deleted by the revision cleanup, by space type (personal, project or other)",
	}, []string{spaceTypeLabelName})

	// BytesDeleted counts the size of the revisions deleted by the cleanup, by the type of their
	// space, see spaceTypeLabel.
	BytesDeleted = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "reva_revision_cleanup_bytes_deleted_total",
		Help: "Total size in bytes of the old file revisions deleted by the revision cleanup, by space type (personal, project or other)",
	}, []string{spaceTypeLabelName})

	// PurgeFailures counts the revisions that could not be deleted, by the type of their space,
	// see spaceTypeLabel. They are retried by the next cleanup of their node, i.e. when the
	// node gets its next revision.
	PurgeFailures = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "reva_revision_cleanup_purge_failures_total",
		Help: "Number of old file revisions the revision cleanup failed to delete, completely or only their blob, by space type (personal, project or other)",
	}, []string{spaceTypeLabelName})

	// QueueFull counts the cleanup requests that found the queue full, by outcome: "blocked"
	// (the caller waited for room, queue full policy "block") or "dropped" (the cleanup was
	// skipped until the node's next revision, queue full policy "drop"). A caller that waited
	// in vain until the timeout of "block" counts as both: blocked when it starts to wait, and
	// dropped when it gives up.
	QueueFull = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "reva_revision_cleanup_queue_full_total",
		Help: "Number of revision cleanup requests that found the queue full, by outcome (blocked or dropped)",
	}, []string{"outcome"})

	// QueueLength is the number of nodes waiting for a background cleanup, including the
	// ones whose callers wait for room in a full queue. A node waits at most once (requests
	// are de-duplicated per node), how many of its revisions get deleted is only known once a
	// worker processes it.
	QueueLength = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "reva_revision_cleanup_queue_length",
		Help: "Number of files waiting for a background revision cleanup, summed over all queues of the process",
	})

	// QueueCapacity is the size of the background cleanup queues.
	QueueCapacity = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "reva_revision_cleanup_queue_capacity",
		Help: "Number of files that can wait for a background revision cleanup, summed over all queues of the process",
	})

	// Workers is the number of background cleanup workers, 0 when the cleanup runs synchronously.
	Workers = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "reva_revision_cleanup_workers",
		Help: "Number of background revision cleanup workers, summed over all queues of the process",
	})

	// Running is the number of nodes being cleaned up by background workers right now.
	Running = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "reva_revision_cleanup_running",
		Help: "Number of files whose revisions are being cleaned up by background workers right now",
	})

	// Enabled is 1 if a revision cleanup strategy is configured, 0 otherwise.
	Enabled = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "reva_revision_cleanup_enabled",
		Help: "Whether the revision cleanup is enabled (1) or not (0)",
	})
)

// labels of QueueFull
const (
	queueFullBlocked = "blocked"
	queueFullDropped = "dropped"
)

const (
	// the label of the counters of deleted revisions, see spaceTypeLabel
	spaceTypeLabelName = "space_type"
	// the value of that label for the spaces of any other type than personal and project
	spaceTypeOther = "other"
)

// spaceTypeLabel returns the value of the space_type label for the revisions of n: the type of
// its space if that is personal or project, otherwise "other", also when the type can't be
// read. So the counters have at most three series each, whatever types of spaces there are.
func spaceTypeLabel(ctx context.Context, n *node.Node) string {
	if n.SpaceRoot == nil {
		return spaceTypeOther
	}
	// It is called once per cleanup of a file, and reads nothing from disk then: the space root
	// of a node read with node.ReadNode has all its attributes cached already, as ReadNode reads
	// its name.
	switch typ, err := n.SpaceRoot.XattrString(ctx, prefixes.SpaceTypeAttr); {
	case err != nil:
		return spaceTypeOther
	case typ == storagespace.TypePersonal, typ == storagespace.TypeProject:
		return typ
	}
	return spaceTypeOther
}

// serviceMetrics are the metrics a Service updates about itself: its configuration, its queue
// and its workers.
type serviceMetrics struct {
	enabled, workers, queueCapacity, queueLength, running prometheus.Gauge
	queueFull                                             *prometheus.CounterVec
}

// driverMetrics are the exported metrics, updated by the Services of the storage drivers.
var driverMetrics = serviceMetrics{
	enabled:       Enabled,
	workers:       Workers,
	queueCapacity: QueueCapacity,
	queueLength:   QueueLength,
	running:       Running,
	queueFull:     QueueFull,
}

// unregisteredMetrics returns metrics that are not registered, for the Service of an on-demand
// Run: the exported ones describe the cleanup of the storage driver, which a run of its own,
// with its own queue and workers, must not distort, should it ever run in the same process.
// The deletions of a run are counted all the same (RevisionsDeleted, BytesDeleted and
// PurgeFailures), as the Cleaner counts them.
func unregisteredMetrics() *serviceMetrics {
	gauge := func() prometheus.Gauge { return prometheus.NewGauge(prometheus.GaugeOpts{Name: "unregistered"}) }
	return &serviceMetrics{
		enabled:       gauge(),
		workers:       gauge(),
		queueCapacity: gauge(),
		queueLength:   gauge(),
		running:       gauge(),
		queueFull:     prometheus.NewCounterVec(prometheus.CounterOpts{Name: "unregistered"}, []string{"outcome"}),
	}
}
