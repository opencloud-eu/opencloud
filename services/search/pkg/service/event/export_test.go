package event

import (
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/events/raw"
)

// NakWithDelay exposes nakWithDelay to the tests
func (s Service) NakWithDelay(e *raw.Event, id *provider.StorageSpaceId, delay time.Duration) error {
	return s.nakWithDelay(e, id, delay)
}
