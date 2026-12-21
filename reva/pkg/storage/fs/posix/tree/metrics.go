package tree

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// constants for AssimilationCounter labels
	_labelFile    = "file"
	_labelDir     = "dir"
	_labelAdded   = "added"
	_labelUpdated = "updated"
	_labelDeleted = "deleted"
	_labelMoved   = "moved"

	// AssimilationCounter is a Prometheus counter that tracks the number of files and directories assimilated by posixfs.
	AssimilationCounter = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "reva_assimilation_count",
		Help: "Number of files and directories assimilated by posixfs",
	},
		// type can be "file" or "dir"
		// action can be "added", "updated", "deleted", "moved"
		[]string{"type", "action"},
	)

	// AssimilationPendingTasks is a Prometheus gauge that tracks the number of active assimilation tasks.
	AssimilationPendingTasks = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "reva_assimilation_active_tasks",
		Help: "Number of active assimilation tasks in posixfs",
	})

	// inotifyWatchFailures counts how often the inotify watcher of posixfs could not watch a new directory while it
	// runs, e.g. because the limit of inotify watches is reached. Changes in such a directory are not picked up.
	inotifyWatchFailures = promauto.NewCounter(prometheus.CounterOpts{
		Name: "reva_inotify_watch_failures_total",
		Help: "Number of times the inotify watcher of posixfs could not watch a new directory, changes in it are not picked up",
	})
)
