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

package eventsmiddleware

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync/atomic"
	"time"

	ocmcore "github.com/cs3org/go-cs3apis/cs3/ocm/core/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	collaboration "github.com/cs3org/go-cs3apis/cs3/sharing/collaboration/v1beta1"
	link "github.com/cs3org/go-cs3apis/cs3/sharing/link/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/go-viper/mapstructure/v2"
	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/audit"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/events/stream"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"google.golang.org/grpc"
)

const (
	defaultPriority = 200
)

// inflightWaitTimeout is how long the closer waits for the running calls before it flushes the audit emitter.
// It is shorter than the 5s the server waits for an interceptor to close, so that the flush still gets its time.
var inflightWaitTimeout = 2 * time.Second

func init() {
	rgrpc.RegisterUnaryInterceptor("eventsmiddleware", NewUnary)
}

// NewUnary returns a new unary interceptor that emits events when needed
// no lint because of the switch statement that should be extendable
//
//nolint:gocritic
func NewUnary(m map[string]interface{}) (grpc.UnaryServerInterceptor, int, io.Closer, error) {
	publisher, err := publisherFromConfig(m)
	if err != nil {
		return nil, 0, nil, err
	}
	emitter, err := emitterFromConfig(m)
	if err != nil {
		return nil, 0, nil, err
	}
	linkAccesses := newLinkAccesses()
	_, auditOff := emitter.(audit.Discard)
	auditOn := !auditOff
	calls := &atomic.Int64{}

	interceptor := func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		if auditOn {
			calls.Add(1)
			defer calls.Add(-1)
		}

		// Register slots so the storage driver can pass data back up through
		// the immutable context chain; values are read here after the handler returns.
		ctx = storagespace.ContextRegisterSpaceOwnerSlot(ctx)
		ctx = storagespace.ContextRegisterMoveResultSlot(ctx)
		// Register a slot for typed Delete results
		ctx = storagespace.ContextRegisterDeleteResultSlot(ctx)

		// Register a slot for typed DeleteStorageSpace results
		ctx = storagespace.ContextRegisterDeleteStorageSpaceResultSlot(ctx)
		ctx = storagespace.ContextRegisterMetadataResultSlot(ctx)
		ctx = storagespace.ContextRegisterNodeGrantsSlot(ctx)

		// only with audit on, the drivers look up more for the slot
		itemSlot := &storagespace.ItemSlot{}
		if auditOn {
			ctx = storagespace.ContextRegisterItemSlot(ctx, itemSlot)
		}

		res, err := handler(ctx, req)
		if err != nil {
			return res, err
		}

		if auditOn {
			if aev, ok := auditEvent(req, res, itemSlot); ok && !autoAccepted(ctx, res) && firstLinkAccess(ctx, linkAccesses, aev) {
				if err := emitter.Emit(ctx, aev); err != nil {
					// the call is done already, failing it now would hide that it happened
					appctx.GetLogger(ctx).Error().Err(err).Str("event", aev.Definition.Name).Msg("audit event not emitted")
				}
			}
		}

		spaceOwnerID := storagespace.ContextGetSpaceOwner(ctx) // nil if not set by handler

		executant, _ := revactx.ContextGetUser(ctx)

		var ev interface{}
		switch v := res.(type) {
		case *provider.MoveResponse:
			if isSuccess(v) {
				if result := storagespace.ContextGetMoveResult(ctx); result != nil {
					ev = ItemMoved(v, req.(*provider.MoveRequest), result, executant)
				}
			}
		case *collaboration.CreateShareResponse:
			if isSuccess(v) {
				if utils.ExistsInOpaque(v.Opaque, "noevent") {
					break
				}
				if utils.ExistsInOpaque(v.Opaque, "spacegrant") {
					ev = SpaceShared(v, executant)
				} else {
					ev = ShareCreated(v, executant)
				}
			}
		case *collaboration.RemoveShareResponse:
			if isSuccess(v) {
				if utils.ExistsInOpaque(v.Opaque, "spacegrant") {
					ev = SpaceUnshared(v, req.(*collaboration.RemoveShareRequest), executant)
				} else {
					ev = ShareRemoved(v, req.(*collaboration.RemoveShareRequest), executant)
				}
			}
		case *collaboration.UpdateShareResponse:
			if isSuccess(v) {
				if utils.ExistsInOpaque(v.Opaque, "spacegrant") {
					ev = SpaceShareUpdated(v, executant)
				} else {
					ev = ShareUpdated(v, req.(*collaboration.UpdateShareRequest), executant)
				}
			}
		case *collaboration.UpdateReceivedShareResponse:
			if isSuccess(v) {
				ev = ReceivedShareUpdated(v, executant)
			}
		case *link.CreatePublicShareResponse:
			if isSuccess(v) {
				ev = LinkCreated(v, executant)
			}
		case *link.UpdatePublicShareResponse:
			if isSuccess(v) {
				ev = LinkUpdated(v, req.(*link.UpdatePublicShareRequest), executant)
			}
		case *link.RemovePublicShareResponse:
			if isSuccess(v) {
				ev = LinkRemoved(v, req.(*link.RemovePublicShareRequest), executant)
			}
		case *link.GetPublicShareByTokenResponse:
			if isSuccess(v) {
				ev = LinkAccessed(v, executant)
			} else {
				ev = LinkAccessFailed(v, req.(*link.GetPublicShareByTokenRequest), executant)
			}
		case *ocmcore.CreateOCMCoreShareResponse:
			if isSuccess(v) {
				ev = OCMCoreShareCreated(v, req.(*ocmcore.CreateOCMCoreShareRequest), executant)
			}
		case *provider.CreateContainerResponse:
			if isSuccess(v) {
				ev = ContainerCreated(v, req.(*provider.CreateContainerRequest), spaceOwnerID, executant)
			}
		case *provider.InitiateFileDownloadResponse:
			if isSuccess(v) {
				ev = FileDownloaded(v, req.(*provider.InitiateFileDownloadRequest), executant)
			}
		case *provider.DeleteResponse:
			if isSuccess(v) {
				e := ItemTrashed(v, req.(*provider.DeleteRequest), storagespace.ContextGetDeleteResult(ctx), executant)
				e.NodeGrants = nodeGrants(ctx, req.(*provider.DeleteRequest).GetRef().GetResourceId().GetStorageId())
				ev = e
			}
		case *provider.PurgeRecycleResponse:
			if isSuccess(v) {
				id := req.(*provider.PurgeRecycleRequest).GetRef().GetResourceId()
				if id != nil && id.OpaqueId == id.SpaceId && req.(*provider.PurgeRecycleRequest).Key == "" {
					// this is a purge of the whole trashbin, NOT the whole space
					e := TrashbinPurged(v, req.(*provider.PurgeRecycleRequest), executant)
					e.NodeGrants = nodeGrants(ctx, req.(*provider.PurgeRecycleRequest).GetRef().GetResourceId().GetStorageId())
					ev = e
				} else {
					e := ItemPurged(v, req.(*provider.PurgeRecycleRequest), executant)
					e.NodeGrants = nodeGrants(ctx, req.(*provider.PurgeRecycleRequest).GetRef().GetResourceId().GetStorageId())
					ev = e
				}
			}
		case *provider.RestoreRecycleItemResponse:
			if isSuccess(v) {
				e := ItemRestored(v, req.(*provider.RestoreRecycleItemRequest), spaceOwnerID, executant)
				e.NodeGrants = nodeGrants(ctx, req.(*provider.RestoreRecycleItemRequest).GetRef().GetResourceId().GetStorageId())
				ev = e
			}
		case *provider.RestoreFileVersionResponse:
			if isSuccess(v) {
				ev = FileVersionRestored(v, req.(*provider.RestoreFileVersionRequest), spaceOwnerID, executant)
			}
		case *provider.CreateStorageSpaceResponse:
			if isSuccess(v) && v.StorageSpace != nil { // TODO: Why are there CreateStorageSpaceResponses with nil StorageSpace?
				ev = SpaceCreated(v, executant)
			}
		case *provider.UpdateStorageSpaceResponse:
			if isSuccess(v) {
				r := req.(*provider.UpdateStorageSpaceRequest)
				switch {
				case utils.ExistsInOpaque(r.Opaque, "restore"):
					ev = SpaceEnabled(v, r, executant)
				case r.StorageSpace.Name != "":
					ev = SpaceRenamed(v, r, executant)
				default:
					ev = SpaceUpdated(v, r, executant)
				}
			}
		case *provider.DeleteStorageSpaceResponse:
			if isSuccess(v) {
				r := req.(*provider.DeleteStorageSpaceRequest)
				if utils.ExistsInOpaque(r.Opaque, "purge") {
					ev = SpaceDeleted(v, r, storagespace.ContextGetDeleteStorageSpaceResult(ctx), executant)
				} else {
					ev = SpaceDisabled(v, r, executant)
				}
			}
		case *provider.TouchFileResponse:
			if isSuccess(v) {
				ev = FileTouched(v, req.(*provider.TouchFileRequest), spaceOwnerID, executant)
			}
		case *provider.SetLockResponse:
			if isSuccess(v) {
				ev = FileLocked(v, req.(*provider.SetLockRequest), spaceOwnerID, executant)
			}
		case *provider.UnlockResponse:
			if isSuccess(v) {
				ev = FileUnlocked(v, req.(*provider.UnlockRequest), spaceOwnerID, executant)
			}
		case *provider.SetArbitraryMetadataResponse:
			if isSuccess(v) {
				r := req.(*provider.SetArbitraryMetadataRequest)
				result := storagespace.ContextGetMetadataResult(ctx)
				if result == nil {
					result = &storage.MetadataResult{ChangedKeys: slices.Collect(maps.Keys(r.GetArbitraryMetadata().GetMetadata()))}
				}
				if e, ok := ArbitraryMetadataChanged(r.GetRef(), result, spaceOwnerID, executant); ok {
					ev = e
				}
			}
		case *provider.UnsetArbitraryMetadataResponse:
			if isSuccess(v) {
				r := req.(*provider.UnsetArbitraryMetadataRequest)
				result := storagespace.ContextGetMetadataResult(ctx)
				if result == nil {
					result = &storage.MetadataResult{RemovedKeys: r.GetArbitraryMetadataKeys()}
				}
				if e, ok := ArbitraryMetadataChanged(r.GetRef(), result, spaceOwnerID, executant); ok {
					ev = e
				}
			}
		}

		if ev != nil {
			if err := events.Publish(ctx, publisher, ev); err != nil {
				appctx.GetLogger(ctx).Error().Err(err).Interface("event", ev).Msg("publishing event failed")
			}
		}

		return res, nil
	}
	var closer io.Closer
	if auditOn {
		closer = emitterCloser{Emitter: emitter, calls: calls}
	}
	return interceptor, defaultPriority, closer, nil
}

// emitterCloser flushes the audit emitter, so that the records still in its buffer are stored on shutdown.
// It first waits for the calls that are running, as they may still emit a record.
type emitterCloser struct {
	audit.Emitter
	calls *atomic.Int64
}

func (c emitterCloser) Close() error {
	// when the calls do not end in time, the flush still happens
	deadline := time.Now().Add(inflightWaitTimeout)
	for c.calls.Load() > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	audit.CloseEmitter(c.Emitter)
	return nil
}

// common interface to all responses
type su interface {
	GetStatus() *rpc.Status
}

func isSuccess(res su) bool {
	return res.GetStatus().Code == rpc.Code_CODE_OK
}

func publisherFromConfig(m map[string]interface{}) (events.Publisher, error) {
	typ := m["type"].(string)
	switch typ {
	default:
		return nil, fmt.Errorf("stream type '%s' not supported", typ)
	case "nats":
		var cfg stream.NatsConfig
		if err := mapstructure.Decode(m, &cfg); err != nil {
			return nil, err
		}
		name, _ := m["name"].(string)
		return stream.NatsFromConfig(name, false, cfg)
	}
}

func nodeGrants(ctx context.Context, storageID string) []events.NodeGrant {
	grants := storagespace.ContextGetNodeGrants(ctx)
	if len(grants) == 0 {
		return nil
	}
	evs := make([]events.NodeGrant, 0, len(grants))
	for _, g := range grants {
		item := &provider.ResourceId{StorageId: g.Item.GetStorageId(), SpaceId: g.Item.GetSpaceId(), OpaqueId: g.Item.GetOpaqueId()}
		if item.StorageId == "" {
			item.StorageId = storageID
		}
		evs = append(evs, events.NodeGrant{Item: item, Target: g.Target})
	}
	return evs
}
