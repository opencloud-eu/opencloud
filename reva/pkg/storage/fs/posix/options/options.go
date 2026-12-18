// Copyright 2018-2024 CERN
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

package options

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
	dfslookup "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/lookup"
	decomposedoptions "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/options"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/tree/propagator"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/templates"
	"github.com/pkg/errors"
)

// ErrDeprecatedSpacePathTemplate is returned by ValidateSpacePathTemplates for
// a template that starts with an action. The template then matches every
// directory in the storage root, e.g. a lost+found or a .snapshot directory.
// This becomes an error with the next major release.
var ErrDeprecatedSpacePathTemplate = errors.New("space path templates that start with an action are deprecated, start them with a fixed directory")

type Options struct {
	decomposedoptions.Options

	UseSpaceGroups bool `mapstructure:"use_space_groups"`

	ScanDebounceDelay time.Duration `mapstructure:"scan_debounce_delay"`

	// Allows generating revisions from changes done to the local storage.
	// Note: This basically doubles the number of bytes stored on disk because
	// a copy of the current version of a file is kept available for generating
	// a revision when the file is changed.
	EnableFSRevisions bool `mapstructure:"enable_fs_revisions"`

	// Makes every restore of a version atomic: it writes the version to a new file that replaces
	// the file, so that readers never see a partially restored file. Where the ACL of the file
	// can't be kept on the new file, the restore aborts, and where the check at startup finds
	// that ACLs can't be copied from one file to another, the service refuses to start.
	// Without it, the restore of such a file writes into the file itself, as before, and the
	// check only logs a warning. The rollback of an upload restores a version too.
	RequireAtomicRestore bool `mapstructure:"require_atomic_restore"`

	ScanFS                   bool   `mapstructure:"scan_fs"`
	WatchFS                  bool   `mapstructure:"watch_fs"`
	WatchType                string `mapstructure:"watch_type"`
	WatchPath                string `mapstructure:"watch_path"`
	WatchRoot                string `mapstructure:"watch_root"` // base directory for the watch. events will be considered relative to this path
	WatchNotificationBrokers string `mapstructure:"watch_notification_brokers"`

	NatsWatcher NatsWatcherConfig `mapstructure:"natswatcher"`

	// InotifyWatcher specific options
	InotifyStatsFrequency time.Duration `mapstructure:"inotify_stats_frequency"`
}

// NatsWatcherConfig is the configuration needed for a NATS watcher event stream.
type NatsWatcherConfig struct {
	Endpoint             string        `mapstructure:"address"`
	Cluster              string        `mapstructure:"clusterID"`
	Stream               string        `mapstructure:"stream"`
	Durable              string        `mapstructure:"durable-name"`
	TLSInsecure          bool          `mapstructure:"tls-insecure"`
	TLSRootCACertificate string        `mapstructure:"tls-root-ca-cert"`
	EnableTLS            bool          `mapstructure:"enable-tls"`
	AuthUsername         string        `mapstructure:"username"`
	AuthPassword         string        `mapstructure:"password"`
	MaxAckPending        int           `mapstructure:"max-ack-pending"`
	AckWait              time.Duration `mapstructure:"ack-wait"`
}

// New returns a new Options instance for the given configuration
func New(m map[string]interface{}) (*Options, error) {
	// default to hybrid metadatabackend for posixfs
	if _, ok := m["metadata_backend"]; !ok {
		m["metadata_backend"] = "hybrid"
	}
	if _, ok := m["scan_debounce_delay"]; !ok {
		m["scan_debounce_delay"] = 10 * time.Millisecond
	}
	if _, ok := m["inotify_stats_frequency"]; !ok {
		m["inotify_stats_frequency"] = 5 * time.Minute
	}

	o := &Options{}
	if err := mapstructure.Decode(m, o); err != nil {
		err = errors.Wrap(err, "error decoding conf")
		return nil, err
	}

	do, err := decomposedoptions.New(m)
	if err != nil {
		return nil, err
	}
	o.Options = *do

	return o, nil
}

// the personal space path template is always rendered with the space type personal
var spaceTypeAction = regexp.MustCompile(`\{\{-?\s*\.SpaceType\s*-?\}\}`)

// SpacePathGlobs returns the personal and general space path templates as
// path segments of filepath.Match patterns, nil for an empty template. A
// segment with an action becomes *, except {{.SpaceType}} in the personal
// space path template.
func (o *Options) SpacePathGlobs() (personal, general []string) {
	glob := func(tpl string) []string {
		if tpl == "" {
			return nil
		}
		return strings.Split(strings.TrimPrefix(templates.Glob(tpl), "/"), "/")
	}
	return glob(spaceTypeAction.ReplaceAllString(o.PersonalSpacePathTemplate, "personal")), glob(o.GeneralSpacePathTemplate)
}

// ValidateSpacePathTemplates checks that the space path templates start with
// a fixed directory that is not used by the storage itself. It returns an
// error that wraps ErrDeprecatedSpacePathTemplate if a template starts with an
// action, the storage still works with it.
func (o *Options) ValidateSpacePathTemplates() error {
	reserved := map[string]bool{dfslookup.IndexesDir: true, propagator.ChangesDir: true, "..": true}
	// a space path may share a parent with the upload directory, but must not be in it
	var uploads []string
	if rel, err := filepath.Rel(o.Root, o.UploadDirectory); err == nil && rel != "." {
		uploads = strings.Split(filepath.ToSlash(rel), "/")
	}
	var deprecated error
	personal, general := o.SpacePathGlobs()
	for _, t := range []struct {
		tpl      string
		segments []string
	}{{o.PersonalSpacePathTemplate, personal}, {o.GeneralSpacePathTemplate, general}} {
		if t.segments == nil {
			continue
		}
		tpl, first := t.tpl, t.segments[0]
		switch {
		case first == "*":
			deprecated = fmt.Errorf("%w: %q", ErrDeprecatedSpacePathTemplate, tpl)
		case reserved[first]:
			return fmt.Errorf("space path template %q must not start with the storage directory %q", tpl, first)
		case uploads != nil && len(t.segments) > len(uploads) && slices.Equal(t.segments[:len(uploads)], uploads):
			return fmt.Errorf("space path template %q must not put spaces in the upload directory %q", tpl, o.UploadDirectory)
		}
	}
	return deprecated
}
