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

package ace_test

import (
	"fmt"

	grouppb "github.com/cs3org/go-cs3apis/cs3/identity/group/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/ace"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"google.golang.org/protobuf/testing/protocmp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ACE", func() {

	var (
		userGrant  *provider.Grant
		groupGrant *provider.Grant
		guestGrant *provider.Grant
	)

	BeforeEach(func() {
		userGrant = &provider.Grant{
			Grantee: &provider.Grantee{
				Type: provider.GranteeType_GRANTEE_TYPE_USER,
				Id: &provider.Grantee_UserId{
					UserId: &userpb.UserId{
						OpaqueId: "foo",
						Type:     userpb.UserType_USER_TYPE_PRIMARY,
					},
				},
			},
			Permissions: &provider.ResourcePermissions{
				CreateContainer: true,
			},
			Creator: &userpb.UserId{
				OpaqueId: "baz",
			},
		}

		groupGrant = &provider.Grant{
			Grantee: &provider.Grantee{
				Type: provider.GranteeType_GRANTEE_TYPE_GROUP,
				Id: &provider.Grantee_GroupId{
					GroupId: &grouppb.GroupId{
						OpaqueId: "foo",
					},
				},
			},
			Permissions: &provider.ResourcePermissions{
				CreateContainer: true,
			},
			Creator: &userpb.UserId{},
		}

		guestGrant = &provider.Grant{
			Grantee: &provider.Grantee{
				Type: provider.GranteeType_GRANTEE_TYPE_USER,
				Id: &provider.Grantee_UserId{
					UserId: &userpb.UserId{
						OpaqueId: "GUEST@example.com",
						Type:     userpb.UserType_USER_TYPE_GUEST,
					},
				},
			},
			Permissions: &provider.ResourcePermissions{
				CreateContainer: true,
			},
			Creator: &userpb.UserId{},
		}
	})

	Describe("FromGrant", func() {
		It("creates an ACE from a user grant", func() {
			aceValue := ace.FromGrant(userGrant)
			Expect(aceValue.Principal()).To(Equal(ace.UserAcePrefix + "foo"))
		})

		It("creates an ACE from a group grant", func() {
			aceValue := ace.FromGrant(groupGrant)
			Expect(aceValue.Principal()).To(Equal(ace.GroupAcePrefix + "foo"))
		})

		It("creates an ACE from a guest grant", func() {
			userid := &userpb.UserId{
				OpaqueId: "GUEST@example.com",
				Type:     userpb.UserType_USER_TYPE_GUEST,
			}
			guestGrant.Grantee.Id = &provider.Grantee_UserId{
				UserId: userid,
			}
			aceValue := ace.FromGrant(guestGrant)
			Expect(aceValue.Principal()).To(Equal(ace.MailAcePrefix + utils.NewFSSafeUserID(userid).SafeFilename()))
		})
	})

	Describe("Grant", func() {
		It("returns a proper Grant", func() {
			ace := ace.FromGrant(userGrant)
			grant := ace.Grant()
			// do not check opaque values
			grant.Grantee.Opaque = nil
			Expect(grant).To(BeComparableTo(userGrant, protocmp.Transform()))
		})

		It("returns a proper guest Grant with lowercased OpaqueId", func() {
			ace := ace.FromGrant(guestGrant)
			grant := ace.Grant()
			Expect(grant.GetGrantee().GetUserId().GetOpaqueId()).To(Equal("guest@example.com"))
			Expect(grant.GetGrantee().GetUserId().GetType()).To(Equal(userpb.UserType_USER_TYPE_GUEST))
			Expect(grant.GetPermissions()).To(BeComparableTo(guestGrant.GetPermissions(), protocmp.Transform()))
		})

		It("returns a proper Grant for group ACE", func() {
			ace := ace.FromGrant(groupGrant)
			grant := ace.Grant()
			// do not check opaque values
			grant.Grantee.Opaque = nil
			Expect(grant).To(BeComparableTo(groupGrant, protocmp.Transform()))
		})

		It("returns a proper Grant for guest ACE", func() {
			guestGrant.Grantee.Id = &provider.Grantee_UserId{
				UserId: &userpb.UserId{
					OpaqueId: "guest@example.com",
					Type:     userpb.UserType_USER_TYPE_GUEST,
				},
			}
			ace := ace.FromGrant(guestGrant)
			grant := ace.Grant()
			// do not check opaque values
			grant.Grantee.Opaque = nil
			Expect(grant).To(BeComparableTo(guestGrant, protocmp.Transform()))
		})
	})

	Describe("marshalling", func() {
		It("works", func() {
			a := ace.FromGrant(userGrant)

			marshalled, principal := a.Marshal()
			unmarshalled, err := ace.Unmarshal(marshalled, principal)
			Expect(err).ToNot(HaveOccurred())

			Expect(unmarshalled).To(Equal(a))
		})
	})

	Describe("unmarshalling invalid values", func() {
		It("returns an error for an empty value", func() {
			e, err := ace.Unmarshal("u:einstein", []byte{})
			Expect(err).To(HaveOccurred())
			Expect(e).To(BeNil())
		})
		It("returns an error for an unknown encoding", func() {
			e, err := ace.Unmarshal("u:einstein", []byte{1})
			Expect(err).To(HaveOccurred())
			Expect(e).To(BeNil())
		})
		It("returns an error and does not panic for a malformed key value body", func() {
			var (
				e   *ace.ACE
				err error
			)
			Expect(func() {
				e, err = ace.Unmarshal("u:einstein", append([]byte{0}, []byte(`t=A:s=notanumber`)...))
			}).ToNot(Panic())
			Expect(err).To(HaveOccurred())
			Expect(e).To(BeNil())

			Expect(func() {
				e, err = ace.Unmarshal("u:einstein", append([]byte{0}, []byte(`t="A`)...))
			}).ToNot(Panic())
			Expect(err).To(HaveOccurred())
			Expect(e).To(BeNil())
		})
		DescribeTable("returns an error and does not panic for an invalid principal",
			func(principal string) {
				var (
					e   *ace.ACE
					err error
				)
				Expect(func() {
					e, err = ace.Unmarshal(principal, append([]byte{0}, []byte("t=A:f=:p=rw:c=:e=0\n")...))
				}).ToNot(Panic())
				Expect(err).To(HaveOccurred())
				Expect(e).To(BeNil())
			},
			Entry("empty", ""),
			Entry("type only", "u"),
			Entry("no separator", "ux"),
		)
		DescribeTable("returns an error and does not panic for a field without a value",
			func(body string) {
				var (
					e   *ace.ACE
					err error
				)
				Expect(func() {
					e, err = ace.Unmarshal("u:einstein", append([]byte{0}, []byte(body)...))
				}).ToNot(Panic())
				Expect(err).To(HaveOccurred())
				Expect(e).To(BeNil())
			},
			Entry("known key", "t:f=:p=rw\n"),
			Entry("unknown key", "t=A:x:p=rw\n"),
		)
		It("keeps the full value when the value contains an equals sign", func() {
			e, err := ace.Unmarshal("u:einstein", append([]byte{0}, []byte("t=A:f=:p=rw:c=a=b:e=0\n")...))
			Expect(err).ToNot(HaveOccurred())
			Expect(e.Grant().GetCreator().GetOpaqueId()).To(Equal("a=b"))
		})
		It("ignores empty fields", func() {
			e, err := ace.Unmarshal("u:einstein", append([]byte{0}, []byte("t=A::p=rw\n")...))
			Expect(err).ToNot(HaveOccurred())
			Expect(e.Grant().GetPermissions().GetInitiateFileUpload()).To(BeTrue())
		})
	})

	Describe("converting permissions", func() {
		It("converts t", func() {
			userGrant.Permissions.Stat = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.Stat = false
			Expect(newGrant.Permissions.Stat).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())

			userGrant.Permissions.GetPath = true
			newGrant = ace.FromGrant(userGrant).Grant()
			fmt.Println(newGrant.Permissions)
			userGrant.Permissions.GetPath = false
			Expect(newGrant.Permissions.GetPath).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())
		})

		It("converts r", func() {
			userGrant.Permissions.Stat = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.Stat = false
			Expect(newGrant.Permissions.Stat).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())

			userGrant.Permissions.ListContainer = true
			newGrant = ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.ListContainer = false
			Expect(newGrant.Permissions.ListContainer).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())

			userGrant.Permissions.InitiateFileDownload = true
			newGrant = ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.InitiateFileDownload = false
			Expect(newGrant.Permissions.InitiateFileDownload).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())

			userGrant.Permissions.GetPath = true
			newGrant = ace.FromGrant(userGrant).Grant()
			fmt.Println(newGrant.Permissions)
			userGrant.Permissions.GetPath = false
			Expect(newGrant.Permissions.GetPath).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())
		})

		It("converts w", func() {
			userGrant.Permissions.InitiateFileUpload = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.InitiateFileUpload = false
			Expect(newGrant.Permissions.InitiateFileUpload).To(BeTrue())
			Expect(newGrant.Permissions.Move).To(BeFalse())
			Expect(newGrant.Permissions.Delete).To(BeFalse())

			userGrant.Permissions.InitiateFileUpload = true
			userGrant.Permissions.InitiateFileDownload = true
			userGrant.Permissions.Delete = true
			newGrant = ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.InitiateFileUpload = false
			userGrant.Permissions.Delete = false
			Expect(newGrant.Permissions.InitiateFileUpload).To(BeTrue())
			Expect(newGrant.Permissions.Move).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeTrue())
		})

		It("converts a", func() {
			userGrant.Permissions.CreateContainer = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.CreateContainer = false
			Expect(newGrant.Permissions.CreateContainer).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())
		})

		It("converts x", func() {
			userGrant.Permissions.ListContainer = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.ListContainer = false
			Expect(newGrant.Permissions.ListContainer).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())
		})

		It("converts d", func() {
			userGrant.Permissions.Delete = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.Delete = false
			Expect(newGrant.Permissions.Delete).To(BeTrue())
			Expect(newGrant.Permissions.Move).To(BeFalse())
		})

		It("converts C", func() {
			userGrant.Permissions.RemoveGrant = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.RemoveGrant = false
			Expect(newGrant.Permissions.RemoveGrant).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())
		})

		It("converts c", func() {
			userGrant.Permissions.ListGrants = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.ListGrants = false
			Expect(newGrant.Permissions.ListGrants).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())
		})

		It("converts u", func() {
			userGrant.Permissions.ListRecycle = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.ListRecycle = false
			Expect(newGrant.Permissions.ListRecycle).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())
		})

		It("converts U", func() {
			userGrant.Permissions.RestoreRecycleItem = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.RestoreRecycleItem = false
			Expect(newGrant.Permissions.RestoreRecycleItem).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())
		})

		It("converts P", func() {
			userGrant.Permissions.PurgeRecycle = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.PurgeRecycle = false
			Expect(newGrant.Permissions.PurgeRecycle).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())
		})

		It("converts v", func() {
			userGrant.Permissions.ListFileVersions = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.ListFileVersions = false
			Expect(newGrant.Permissions.ListFileVersions).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())
		})

		It("converts V", func() {
			userGrant.Permissions.RestoreFileVersion = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.RestoreFileVersion = false
			Expect(newGrant.Permissions.RestoreFileVersion).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())
		})

		It("converts q", func() {
			userGrant.Permissions.GetQuota = true
			newGrant := ace.FromGrant(userGrant).Grant()
			userGrant.Permissions.GetQuota = false
			Expect(newGrant.Permissions.GetQuota).To(BeTrue())
			Expect(newGrant.Permissions.Delete).To(BeFalse())
		})
	})
})
