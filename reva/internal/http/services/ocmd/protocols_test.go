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

package ocmd

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	providerv1beta1 "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typesv1beta1 "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/gdexlab/go-render/render"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"google.golang.org/protobuf/proto"
)

func TestUnmarshalProtocol(t *testing.T) {
	tests := []struct {
		raw      string
		expected Protocols
		err      string
	}{
		{
			raw:      "{}",
			expected: []Protocol{},
		},
		{
			raw:      `{"name":"foo","options":{ }}`,
			expected: []Protocol{},
		},
		{
			raw: `{"name":"foo","options":{"unsupported":"value"}}`,
			err: `protocol options not supported: {"unsupported":"value"}`,
		},
		{
			raw: `{"unsupported":{}}`,
			err: "protocol unsupported not recognised",
		},
		{
			raw: `{"name":"multi","options":{},"webdav":{"sharedSecret":"secret","permissions":["read","write"],"uri":"http://example.org"}}`,
			expected: []Protocol{
				&WebDAV{
					SharedSecret: "secret",
					Permissions:  []string{"read", "write"},
					URI:          "http://example.org",
				},
			},
		},
		{
			raw: `{"name":"multi","options":{},"webdav":{"sharedSecret":"secret","permissions":["read","write"],"url":"http://example.org"}}`,
			expected: []Protocol{
				&WebDAV{
					SharedSecret: "secret",
					Permissions:  []string{"read", "write"},
					URI:          "http://example.org",
				},
			},
		},
		{
			raw: `{"name":"multi","options":{},"webapp":{"uriTemplate":"http://example.org/{test}"}}`,
			expected: []Protocol{
				&Webapp{
					URITemplate: "http://example.org/{test}",
				},
			},
		},
	}

	for _, tt := range tests {
		var got Protocols
		err := json.Unmarshal([]byte(tt.raw), &got)
		if err != nil && err.Error() != tt.err {
			t.Fatalf("not expected error. got=%+v expected=%+v", err, tt.err)
		}

		if tt.err == "" {
			if !protocolsEqual(got, tt.expected) {
				t.Fatalf("result does not match with expected. got=%+v expected=%+v", render.AsCode(got), render.AsCode(tt.expected))
			}
		}
	}
}

func protocolsToMap(p Protocols) map[string]Protocol {
	m := make(map[string]Protocol)
	for _, prot := range p {
		switch prot.(type) {
		case *WebDAV:
			m["webdav"] = prot
		case *Webapp:
			m["webapp"] = prot
		}
	}
	return m
}

func protocolsEqual(p1, p2 Protocols) bool {
	return reflect.DeepEqual(protocolsToMap(p1), protocolsToMap(p2))
}

func TestMarshalProtocol(t *testing.T) {
	tests := []struct {
		in       Protocols
		expected map[string]any
		err      string
	}{
		{
			in:  []Protocol{},
			err: "no protocol defined",
		},
		{
			in: []Protocol{
				&WebDAV{
					SharedSecret: "secret",
					Permissions:  []string{"read"},
					URI:          "http://example.org",
				},
			},
			expected: map[string]any{
				"name":    "multi",
				"options": map[string]any{},
				"webdav": map[string]any{
					"sharedSecret": "secret",
					"permissions":  []any{"read"},
					"uri":          "http://example.org",
				},
			},
		},
		{
			in: []Protocol{
				&Webapp{
					URITemplate: "http://example.org",
					ViewMode:    "read",
				},
			},
			expected: map[string]any{
				"name":    "multi",
				"options": map[string]any{},
				"webapp": map[string]any{
					"uriTemplate": "http://example.org",
					"viewMode":    "read",
				},
			},
		},
		{
			in: []Protocol{
				&WebDAV{
					SharedSecret: "secret",
					Permissions:  []string{"read"},
					URI:          "http://example.org",
				},
				&Webapp{
					URITemplate: "http://example.org",
					ViewMode:    "read",
				},
			},
			expected: map[string]any{
				"name":    "multi",
				"options": map[string]any{},
				"webdav": map[string]any{
					"sharedSecret": "secret",
					"permissions":  []any{"read"},
					"uri":          "http://example.org",
				},
				"webapp": map[string]any{
					"uriTemplate": "http://example.org",
					"viewMode":    "read",
				},
			},
		},
	}

	for _, tt := range tests {
		d, err := json.Marshal(tt.in)
		if tt.err != "" {
			var marshalErr *json.MarshalerError
			if !errors.As(err, &marshalErr) || marshalErr.Err.Error() != tt.err {
				t.Fatalf("expected marshaling error %q, got %v", tt.err, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("not expected error %+v with input %+v", err, tt.in)
		}

		var got map[string]any
		if err := json.Unmarshal(d, &got); err != nil {
			t.Fatalf("not expected error %+v with input %+v", err, tt.in)
		}
		if !reflect.DeepEqual(tt.expected, got) {
			t.Fatalf("result does not match with expected. got=%+v expected=%+v", render.AsCode(got), render.AsCode(tt.expected))
		}
	}
}

func TestWebDAVToOCMProtocol(t *testing.T) {
	tests := []struct {
		name         string
		resourceType string
		permissions  []string
		expected     *providerv1beta1.ResourcePermissions
	}{
		{
			name:         "read on a file",
			resourceType: "file",
			permissions:  []string{"read"},
			expected: &providerv1beta1.ResourcePermissions{
				GetPath: true, GetQuota: true, InitiateFileDownload: true, ListContainer: true, ListRecycle: true, Stat: true,
			},
		},
		{
			name:         "write on a file",
			resourceType: "file",
			permissions:  []string{"read", "write", "share"},
			expected: &providerv1beta1.ResourcePermissions{
				GetPath: true, GetQuota: true, InitiateFileDownload: true, ListContainer: true, ListRecycle: true, Stat: true,
				InitiateFileUpload: true, RestoreRecycleItem: true,
			},
		},
		{
			name:         "write on a folder",
			resourceType: "folder",
			permissions:  []string{"read", "write", "share"},
			expected: &providerv1beta1.ResourcePermissions{
				GetPath: true, GetQuota: true, InitiateFileDownload: true, ListContainer: true, ListRecycle: true, Stat: true,
				InitiateFileUpload: true, RestoreRecycleItem: true,
				CreateContainer: true, Delete: true, Move: true,
			},
		},
		{
			name:        "write without a resource type",
			permissions: []string{"write"},
			expected: &providerv1beta1.ResourcePermissions{
				InitiateFileUpload: true, RestoreRecycleItem: true,
			},
		},
		{
			name:         "update on a file",
			resourceType: "file",
			permissions:  []string{"read", "update"},
			expected: &providerv1beta1.ResourcePermissions{
				GetPath: true, GetQuota: true, InitiateFileDownload: true, ListContainer: true, ListRecycle: true, Stat: true,
				InitiateFileUpload: true, RestoreRecycleItem: true,
			},
		},
		{
			name:         "update on a folder, which has no such right",
			resourceType: "folder",
			permissions:  []string{"read", "update"},
			expected: &providerv1beta1.ResourcePermissions{
				GetPath: true, GetQuota: true, InitiateFileDownload: true, ListContainer: true, ListRecycle: true, Stat: true,
			},
		},
		{
			name:         "create and update on a folder",
			resourceType: "folder",
			permissions:  []string{"read", "create", "update"},
			expected: &providerv1beta1.ResourcePermissions{
				GetPath: true, GetQuota: true, InitiateFileDownload: true, ListContainer: true, ListRecycle: true, Stat: true,
				InitiateFileUpload: true, CreateContainer: true,
			},
		},
		{
			name:         "create, update and delete on a folder",
			resourceType: "folder",
			permissions:  []string{"read", "create", "update", "delete"},
			expected: &providerv1beta1.ResourcePermissions{
				GetPath: true, GetQuota: true, InitiateFileDownload: true, ListContainer: true, ListRecycle: true, Stat: true,
				InitiateFileUpload: true, RestoreRecycleItem: true,
				CreateContainer: true, Delete: true, Move: true,
			},
		},
		{
			name:         "a name that isn't a permission",
			resourceType: "folder",
			permissions:  []string{"{http://open-cloud-mesh.org/ns}share-permissions", "read"},
			expected: &providerv1beta1.ResourcePermissions{
				GetPath: true, GetQuota: true, InitiateFileDownload: true, ListContainer: true, ListRecycle: true, Stat: true,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var o *typesv1beta1.Opaque
			if tt.resourceType != "" {
				o = utils.AppendPlainToOpaque(nil, "resourceType", tt.resourceType)
			}
			w := &WebDAV{SharedSecret: "secret", URI: "http://example.org", Permissions: tt.permissions}
			p := w.ToOCMProtocol(o)
			got := p.GetWebdavOptions().GetPermissions().GetPermissions()
			if !proto.Equal(got, tt.expected) {
				t.Fatalf("permissions do not match. got=%+v expected=%+v", got, tt.expected)
			}
			if p.GetWebdavOptions().GetPermissions().GetReshare() {
				t.Fatal("reshare must not be granted")
			}
		})
	}
}
