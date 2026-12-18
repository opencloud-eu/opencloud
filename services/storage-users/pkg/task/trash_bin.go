package task

import (
	"errors"
	"fmt"
	"time"

	apiGateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	apiRpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	apiProvider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

// PurgeTrashBin can be used to purge space trash-bin's,
// the provided executantID must have space access.
// removeBefore specifies how long an item must be in the trash-bin to be deleted,
// items that stay there for a shorter time are ignored and kept in place.
// Items the storage cannot purge are skipped, and up to ten of their errors are returned together at the end.
func PurgeTrashBin(serviceAccountID string, deleteBefore time.Time, spaceType SpaceType, gatewaySelector pool.Selectable[apiGateway.GatewayAPIClient], serviceAccountSecret string) error {
	gatewayClient, err := gatewaySelector.Next()
	if err != nil {
		return err
	}

	ctx, err := utils.GetServiceUserContext(serviceAccountID, gatewayClient, serviceAccountSecret)
	if err != nil {
		return err
	}

	gatewayClient, err = gatewaySelector.Next()
	if err != nil {
		return err
	}
	listStorageSpacesResponse, err := gatewayClient.ListStorageSpaces(ctx, &apiProvider.ListStorageSpacesRequest{
		Filters: []*apiProvider.ListStorageSpacesRequest_Filter{
			{
				Type: apiProvider.ListStorageSpacesRequest_Filter_TYPE_SPACE_TYPE,
				Term: &apiProvider.ListStorageSpacesRequest_Filter_SpaceType{
					SpaceType: string(spaceType),
				},
			},
		},
	})
	if err != nil {
		return err
	}

	var errs purgeErrors
	for _, storageSpace := range listStorageSpacesResponse.StorageSpaces {
		if typ := storageSpace.GetSpaceType(); typ != "personal" && typ != "project" {
			// ignore spaces that are neither personal nor project
			continue
		}
		storageSpaceReference := &apiProvider.Reference{
			ResourceId: storageSpace.GetRoot(),
		}

		gatewayClient, err = gatewaySelector.Next()
		if err != nil {
			return errs.join(err)
		}
		listRecycleResponse, err := gatewayClient.ListRecycle(ctx, &apiProvider.ListRecycleRequest{Ref: storageSpaceReference})
		if err != nil {
			return errs.join(err)
		}

		for _, recycleItem := range listRecycleResponse.GetRecycleItems() {
			doDelete := utils.TSToUnixNano(recycleItem.DeletionTime) < utils.TSToUnixNano(utils.TimeToTS(deleteBefore))
			if !doDelete {
				continue
			}

			gatewayClient, err = gatewaySelector.Next()
			if err != nil {
				return errs.join(err)
			}
			purgeRecycleResponse, err := gatewayClient.PurgeRecycle(ctx, &apiProvider.PurgeRecycleRequest{
				Ref: storageSpaceReference,
				Key: recycleItem.Key,
			})
			if err != nil {
				return errs.join(err)
			}
			if purgeRecycleResponse.GetStatus().GetCode() != apiRpc.Code_CODE_OK {
				err := errtypes.NewErrtypeFromStatus(purgeRecycleResponse.GetStatus())
				errs.add(fmt.Errorf("recycle item %s in space %s: %w", recycleItem.GetKey(), storageSpace.GetId().GetOpaqueId(), err))
			}
		}
	}

	return errs.join()
}

const maxReportedPurgeErrors = 10

// purgeErrors keeps the first errors of a run, so a storage provider that is down and fails
// every item does not end up as a log line of several megabytes.
type purgeErrors struct {
	errs    []error
	dropped int
}

func (p *purgeErrors) add(err error) {
	if len(p.errs) < maxReportedPurgeErrors {
		p.errs = append(p.errs, err)
		return
	}
	p.dropped++
}

func (p *purgeErrors) join(errs ...error) error {
	all := p.errs
	if p.dropped > 0 {
		all = append(all, fmt.Errorf("and %d more", p.dropped))
	}
	return errors.Join(append(all, errs...)...)
}
