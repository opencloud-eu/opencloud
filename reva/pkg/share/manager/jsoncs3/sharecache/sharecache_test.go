// Copyright 2018-2022 CERN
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

package sharecache_test

import (
	"context"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/share/manager/jsoncs3/sharecache"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

var _ = Describe("Sharecache", func() {
	var (
		c       sharecache.Cache
		storage metadata.Storage

		userid = utils.NewFSSafeUserID(&userpb.UserId{
			OpaqueId: "userid",
		})
		shareID = "storageid$spaceid!share1"
		ctx     context.Context
		tmpdir  string
	)

	BeforeEach(func() {
		ctx = context.Background()

		var err error
		tmpdir, err = os.MkdirTemp("", "providercache-test")
		Expect(err).ToNot(HaveOccurred())

		err = os.MkdirAll(tmpdir, 0755)
		Expect(err).ToNot(HaveOccurred())

		storage, err = metadata.NewDiskStorage(tmpdir)
		Expect(err).ToNot(HaveOccurred())

		c = sharecache.New(storage, "users", "created.json", 0*time.Second)
		Expect(c).ToNot(BeNil()) //nolint:all
	})

	AfterEach(func() {
		if tmpdir != "" {
			os.RemoveAll(tmpdir)
		}
	})

	Describe("Persist", func() {
		Context("with an existing entry", func() {
			BeforeEach(func() {
				Expect(c.Add(ctx, userid, shareID)).To(Succeed())
			})

			It("updates the etag", func() {
				uc, _ := c.UserShares.Load(userid.SafeFilename())
				oldEtag := uc.Etag
				Expect(oldEtag).ToNot(BeEmpty())

				Expect(c.Persist(ctx, userid.SafeFilename())).To(Succeed())

				uc, _ = c.UserShares.Load(userid.SafeFilename())
				Expect(uc.Etag).ToNot(Equal(oldEtag))
			})
		})
	})

	Describe("Remove", func() {
		It("ignores a share of a space without an entry", func() {
			Expect(c.Add(ctx, userid, shareID)).To(Succeed())

			Expect(c.Remove(ctx, userid, "storageid:otherspaceid:share2")).To(Succeed())

			shares, err := c.List(ctx, userid)
			Expect(err).ToNot(HaveOccurred())
			Expect(shares).To(HaveLen(1))
		})
	})

	Describe("List", func() {
		Context("when no cache file exists yet", func() {
			It("creates the cache file on first call", func() {
				_, err := c.List(ctx, userid)
				Expect(err).ToNot(HaveOccurred())

				_, err = os.Stat(tmpdir + "/users/" + userid.SafeFilename() + "/created.json")
				Expect(err).ToNot(HaveOccurred())
			})

			It("sets an etag after the first call", func() {
				_, err := c.List(ctx, userid)
				Expect(err).ToNot(HaveOccurred())

				uc, ok := c.UserShares.Load(userid.SafeFilename())
				Expect(ok).To(BeTrue())
				Expect(uc.Etag).ToNot(BeEmpty())
			})

			It("returns empty shares", func() {
				shares, err := c.List(ctx, userid)
				Expect(err).ToNot(HaveOccurred())
				Expect(shares).To(BeEmpty())
			})

			It("does not upload again on second call", func() {
				_, err := c.List(ctx, userid)
				Expect(err).ToNot(HaveOccurred())

				uc, _ := c.UserShares.Load(userid.SafeFilename())
				etagAfterFirst := uc.Etag

				_, err = c.List(ctx, userid)
				Expect(err).ToNot(HaveOccurred())

				uc, _ = c.UserShares.Load(userid.SafeFilename())
				Expect(uc.Etag).To(Equal(etagAfterFirst))
			})
		})
	})
})
