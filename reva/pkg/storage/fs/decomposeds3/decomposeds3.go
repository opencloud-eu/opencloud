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

// Package decomposeds3 implements the "decomposeds3" storage driver: decomposedfs with
// a blobstore in an S3 bucket. It only creates the blobstore and hands over to
// decomposedfs.NewDefault, see pkg/storage/pkg/decomposedfs/README.md for how the
// decomposedfs based drivers are structured.
package decomposeds3

import (
	"fmt"

	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/decomposeds3/blobstore"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/registry"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs"
	"github.com/rs/zerolog"
)

func init() {
	registry.Register("decomposeds3", New)
}

// New returns an implementation to of the storage.FS interface that talk to
// a local filesystem.
func New(m map[string]interface{}, stream events.Stream, log *zerolog.Logger) (storage.FS, error) {
	o, err := parseConfig(m)
	if err != nil {
		return nil, err
	}

	if log == nil {
		log = &zerolog.Logger{}
	}
	decomposeds3Log := log.With().Str("driver", "decomposeds3").Logger()
	log = &decomposeds3Log

	if !o.S3ConfigComplete() {
		return nil, fmt.Errorf("S3 configuration incomplete")
	}

	defaultPutOptions := blobstore.Options{
		Prefix:                o.S3Prefix,
		DisableContentSha256:  o.DisableContentSha256,
		DisableMultipart:      o.DisableMultipart,
		SendContentMd5:        o.SendContentMd5,
		ConcurrentStreamParts: o.ConcurrentStreamParts,
		NumThreads:            o.NumThreads,
		PartSize:              o.PartSize,
	}

	bs, err := blobstore.New(o.S3Endpoint, o.S3Region, o.S3Bucket, o.S3AccessKey, o.S3SecretKey, defaultPutOptions)
	if err != nil {
		return nil, err
	}

	return decomposedfs.NewDefault(m, bs, stream, log)
}
