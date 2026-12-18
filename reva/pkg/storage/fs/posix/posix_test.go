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

package posix_test

import (
	"context"
	"os"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/idcache"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/options"
	posixhelpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/testhelpers"
	"github.com/opencloud-eu/opencloud/reva/tests/helpers"
	"github.com/rs/zerolog"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Posix", func() {
	var (
		o            *options.Options
		tmpRoot      string
		idCache      *idcache.IDCache
		historyCache *idcache.IDCache
	)

	BeforeEach(func() {
		var err error
		tmpRoot, err = helpers.TempDir("reva-unit-tests-*-root")
		Expect(err).ToNot(HaveOccurred())

		o, err = options.New(map[string]interface{}{
			"root":           tmpRoot,
			"share_folder":   "/Shares",
			"permissionssvc": "any",
			"idcache": map[string]interface{}{
				"cache_store": "nats-js-kv",
			},
		})
		Expect(err).ToNot(HaveOccurred())

		// wire in-process nats server for testing
		_, js, _, err := posixhelpers.NewInProcessNATSServer()
		Expect(err).ToNot(HaveOccurred())

		kv, err := js.CreateKeyValue(context.Background(), jetstream.KeyValueConfig{
			Bucket: "posix-id-cache",
		})
		Expect(err).ToNot(HaveOccurred())
		idCache, err = idcache.NewStoreIDCache(kv)
		Expect(err).ToNot(HaveOccurred())

		o.IDCache.Database += "_history" // Use a versioned bucket name to avoid conflicts with previous implementations

		historyKv, err := js.CreateKeyValue(context.Background(), jetstream.KeyValueConfig{
			Bucket: "posix-id-cache-history",
		})
		Expect(err).ToNot(HaveOccurred())
		historyCache, err = idcache.NewStoreIDCache(historyKv)
		Expect(err).ToNot(HaveOccurred())
	})

	AfterEach(func() {
		if tmpRoot != "" {
			os.RemoveAll(tmpRoot)
		}
	})

	Describe("New", func() {
		It("returns a new instance", func() {
			_, err := posix.New(o, nil, idCache, historyCache, &zerolog.Logger{})
			Expect(err).ToNot(HaveOccurred())
		})

		Context("with the xattrs metadata backend", func() {
			BeforeEach(func() {
				o.MetadataBackend = "xattrs"
			})

			It("rejects the configuration with an informative error", func() {
				_, err := posix.New(o, nil, idCache, historyCache, &zerolog.Logger{})
				Expect(err).To(HaveOccurred())
				Expect(err).To(MatchError(ContainSubstring("xattrs")))
				Expect(err).To(MatchError(ContainSubstring("hybrid")))
			})
		})

		// through both wrappers, so an upload skips the TouchFile
		It("creates a new file's node in PrepareUpload", func() {
			fs, err := posix.New(o, nil, idCache, historyCache, &zerolog.Logger{})
			Expect(err).ToNot(HaveOccurred())

			nc, ok := fs.(storage.NodeCreator)
			Expect(ok).To(BeTrue())
			Expect(nc.PrepareCreatesNode()).To(BeTrue())
		})
	})

	Describe("NewDefault", func() {
		It("fails right away when the id cache is not nats-js-kv", func() {
			_, err := posix.NewDefault(map[string]interface{}{
				"root": tmpRoot,
				"idcache": map[string]interface{}{
					"cache_store": "redis-sentinel",
					"cache_nodes": []string{"127.0.0.1:1/mymaster"},
				},
			}, nil, &zerolog.Logger{})
			Expect(err).To(MatchError(ContainSubstring("requires a nats-js-kv id cache")))
		})
	})
})
