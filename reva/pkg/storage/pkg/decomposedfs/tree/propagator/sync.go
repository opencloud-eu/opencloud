// Copyright 2018-2021 CERN
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// In applying this license, CERN does not waive the privileges and immunities
// granted to it by virtue of its status as an Intergovernmental Organization
// or submit itself to any jurisdiction.

package propagator

import (
	"context"
	"strconv"
	"time"

	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/rs/zerolog"
)

// SyncPropagator implements synchronous treetime & treesize propagation
type SyncPropagator struct {
	treeSizeAccounting bool
	treeTimeAccounting bool
	lookup             node.PathLookup
	metrics            metrics
}

// NewSyncPropagator returns a new AsyncPropagator instance
func NewSyncPropagator(treeSizeAccounting, treeTimeAccounting bool, lookup node.PathLookup) SyncPropagator {
	return SyncPropagator{
		treeSizeAccounting: treeSizeAccounting,
		treeTimeAccounting: treeTimeAccounting,
		lookup:             lookup,
		metrics:            newMetrics(lookup.InternalRoot()),
	}
}

// Propagate triggers a propagation
func (p SyncPropagator) Propagate(ctx context.Context, n *node.Node, sizeDiff int64) error {
	ctx, span := tracer.Start(ctx, "Propagate")
	defer span.End()
	sublog := appctx.GetLogger(ctx).With().
		Str("method", "sync.Propagate").
		Str("spaceid", n.SpaceID).
		Str("nodeid", n.ID).
		Int64("sizeDiff", sizeDiff).
		Logger()

	if !p.treeTimeAccounting && (!p.treeSizeAccounting || sizeDiff == 0) {
		// no propagation enabled
		sublog.Debug().Msg("propagation disabled or nothing to propagate")
		return nil
	}
	p.metrics.changes.Inc()

	// is propagation enabled for the parent node?
	root := n.SpaceRoot

	// use a sync time and don't rely on the mtime of the current node, as the stat might not change when a rename happened too quickly
	sTime := time.Now().UTC()

	// we loop until we reach the root
	var (
		err  error
		stop bool
	)

	for err == nil && !stop && n.ID != root.ID {
		n, stop, err = p.propagateItem(ctx, n, sTime, sizeDiff, sublog)
	}

	if err != nil {
		p.metrics.failures.Inc()
		sublog.Error().Err(err).Msg("error propagating")
		return err
	}
	return nil
}

func (p SyncPropagator) propagateItem(ctx context.Context, n *node.Node, sTime time.Time, sizeDiff int64, log zerolog.Logger) (*node.Node, bool, error) {
	log.Debug().Msg("propagating")

	attrs := node.Attributes{}

	// lock parent before reading treesize or tree time
	// we deliberately allow reading disabled spaces so that the metadata is always consistent (see https://github.com/opencloud-eu/reva/issues/747)
	n, unlock, err := node.LockAndReadNode(ctx, p.lookup, n.SpaceID, n.ParentID, "", true, n.SpaceRoot, false)
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = unlock() }()

	if !n.HasPropagation(ctx) {
		log.Debug().Str("attr", prefixes.PropagationAttr).Msg("propagation attribute not set or unreadable, not propagating")
		// if the attribute is not set treat it as false / none / no propagation
		return n, true, nil
	}

	log = log.With().Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Logger()

	if p.treeTimeAccounting {
		// update the parent tree time if it is older than the nodes mtime
		updateSyncTime := false

		var tmTime time.Time
		tmTime, err = n.GetTMTime(ctx)
		switch {
		case err != nil:
			// missing attribute, or invalid format, overwrite
			log.Debug().Err(err).
				Msg("could not read tmtime attribute, overwriting")
			updateSyncTime = true
		case tmTime.Before(sTime):
			log.Debug().
				Time("tmtime", tmTime).
				Time("stime", sTime).
				Msg("parent tmtime is older than node mtime, updating")
			updateSyncTime = true
		default:
			log.Debug().
				Time("tmtime", tmTime).
				Time("stime", sTime).
				Dur("delta", sTime.Sub(tmTime)).
				Msg("parent tmtime is younger than node mtime, not updating")
		}

		if updateSyncTime {
			// update the tree time of the parent node
			attrs.SetString(prefixes.TreeMTimeAttr, sTime.UTC().Format(time.RFC3339Nano))
		}

		attrs.SetString(prefixes.TmpEtagAttr, "")
	}

	// size accounting
	if p.treeSizeAccounting && sizeDiff != 0 {
		var (
			newSize  uint64
			treeSize uint64
		)

		// read treesize
		if n.ID == n.SpaceID {
			// Don't rely on node metadata for space root treesize. Space root nodes frequently get cached
			// and passed around and might not be up to date
			// Instead read all attributes directly from the backend and get the treesize from there.
			allAttrs, readErr := p.lookup.MetadataBackend().All(ctx, n)
			if readErr == nil {
				treeSize, readErr = node.Attributes(allAttrs).UInt64(prefixes.TreesizeAttr)
			}
			err = readErr
		} else {
			treeSize, err = n.GetTreeSize(ctx)
		}
		list := recalculation(ctx)
		switch {
		case list != nil:
			newSize, err = recalculateTreeSize(ctx, list, n)
			if err != nil {
				return n, true, err
			}
		case metadata.IsAttrUnset(err):
			// fallback to calculating the treesize
			log.Warn().Msg("treesize attribute unset, falling back to calculating the treesize")
			newSize, err = calculateTreeSize(ctx, p.lookup, n)
			if err != nil {
				return n, true, err
			}
		case err != nil:
			log.Error().Err(err).
				Msg("Faild to propagate treesize change. Error when reading the treesize attribute from parent")
			return n, true, err
		case sizeDiff > 0:
			newSize = treeSize + uint64(sizeDiff)
		case uint64(-sizeDiff) > treeSize:
			// The sizeDiff is larger than the current treesize. Which would result in
			// a negative new treesize. Something must have gone wrong with the accounting.
			// Reset the current treesize to 0.
			log.Error().Uint64("treeSize", treeSize).Int64("sizeDiff", sizeDiff).
				Msg("Error when updating treesize of parent node. Updated treesize < 0. Reestting to 0")
			newSize = 0
		default:
			newSize = treeSize - uint64(-sizeDiff)
		}

		// update the tree size of the node
		attrs.SetString(prefixes.TreesizeAttr, strconv.FormatUint(newSize, 10))
		log.Debug().Uint64("newSize", newSize).Msg("updated treesize of parent node")
	}

	if err = n.SetXattrsWithContext(ctx, attrs); err != nil {
		log.Error().Err(err).Msg("Failed to update extend attributes of parent node")
		return n, true, err
	}
	p.metrics.updates.Inc()

	return n, false, nil
}
