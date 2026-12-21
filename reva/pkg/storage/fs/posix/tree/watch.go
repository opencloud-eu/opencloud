package tree

import (
	"context"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
)

var ErrUnsupportedWatcher = errtypes.NotSupported("watching the filesystem is not supported on this platform")

// NoopWatcher is a watcher that does nothing
type NoopWatcher struct{}

// Watch does nothing but call watching
func (*NoopWatcher) Watch(_ context.Context, _ string, watching func()) { watching() }
