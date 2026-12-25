// Copyright 2018-2023 CERN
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

package share

import (
	appprovider "github.com/cs3org/go-cs3apis/cs3/app/provider/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
)

// WebDAVPermissions turns the permission names of the OCM WebDAV protocol into the rights of a received share.
// It returns errtypes.NotSupported for rights that a share can't hold.
func WebDAVPermissions(names []string, folder bool) (*ocm.SharePermissions, error) {
	p := &provider.ResourcePermissions{}
	var write, create, update, del bool
	for _, name := range names {
		switch name {
		case "read":
			p.GetPath = true
			p.GetQuota = true
			p.InitiateFileDownload = true
			p.ListContainer = true
			p.ListRecycle = true
			p.Stat = true
		case "write":
			write = true
		case "create":
			create = true
		case "update":
			update = true
		case "delete":
			del = true
		case "share":
			// received shares can't be shared again
		default:
			return nil, errtypes.NotSupported("unknown OCM permission")
		}
	}
	write = write || (create && update && del)
	// Uploading to a folder both creates and overwrites files. A file has nothing to create in it.
	if !write && (del || (folder && create != update) || (!folder && create)) {
		return nil, errtypes.NotSupported("this set of OCM permissions")
	}
	p.InitiateFileUpload = write || update
	p.RestoreRecycleItem = write || (update && !folder)
	p.CreateContainer = folder && (write || create)
	p.Move = folder && write
	p.Delete = folder && write
	return &ocm.SharePermissions{Permissions: p}, nil
}

// NewWebDAVProtocol is an abstraction for creating a WebDAV protocol.
func NewWebDAVProtocol(uri, shareSecred string, perms *ocm.SharePermissions) *ocm.Protocol {
	return &ocm.Protocol{
		Term: &ocm.Protocol_WebdavOptions{
			WebdavOptions: &ocm.WebDAVProtocol{
				Uri:          uri,
				SharedSecret: shareSecred,
				Permissions:  perms,
			},
		},
	}
}

// NewWebappProtocol is an abstraction for creating a Webapp protocol.
func NewWebappProtocol(uriTemplate string, viewMode appprovider.ViewMode) *ocm.Protocol {
	return &ocm.Protocol{
		Term: &ocm.Protocol_WebappOptions{
			WebappOptions: &ocm.WebappProtocol{
				Uri:      uriTemplate,
				ViewMode: viewMode,
			},
		},
	}
}

// NewWebDavAccessMethod is an abstraction for creating a WebDAV access method.
func NewWebDavAccessMethod(perms *provider.ResourcePermissions) *ocm.AccessMethod {
	return &ocm.AccessMethod{
		Term: &ocm.AccessMethod_WebdavOptions{
			WebdavOptions: &ocm.WebDAVAccessMethod{
				Permissions: perms,
			},
		},
	}
}

// NewWebappAccessMethod is an abstraction for creating a Webapp access method.
func NewWebappAccessMethod(mode appprovider.ViewMode) *ocm.AccessMethod {
	return &ocm.AccessMethod{
		Term: &ocm.AccessMethod_WebappOptions{
			WebappOptions: &ocm.WebappAccessMethod{
				ViewMode: mode,
			},
		},
	}
}
