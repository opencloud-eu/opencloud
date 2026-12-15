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

package eventsmiddleware

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	group "github.com/cs3org/go-cs3apis/cs3/identity/group/v1beta1"
	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	collaboration "github.com/cs3org/go-cs3apis/cs3/sharing/collaboration/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testSpaceOwner and testExecutant are shared across tests.
var testSpaceOwner = &user.UserId{
	Idp:      "test-idp",
	OpaqueId: "space-owner-id",
	Type:     user.UserType_USER_TYPE_PRIMARY,
}

var testExecutant = &user.User{
	Id: &user.UserId{
		Idp:      "test-idp",
		OpaqueId: "executant-id",
		Type:     user.UserType_USER_TYPE_PRIMARY,
	},
}

var testRef = &provider.Reference{
	ResourceId: &provider.ResourceId{
		StorageId: "storage-1",
		SpaceId:   "space-1",
		OpaqueId:  "opaque-1",
	},
	Path: "./some/path",
}

func TestContainerCreated(t *testing.T) {
	req := &provider.CreateContainerRequest{Ref: testRef}
	resp := &provider.CreateContainerResponse{}

	ev := ContainerCreated(resp, req, testSpaceOwner, testExecutant)

	assert.Equal(t, testSpaceOwner, ev.SpaceOwner)
	assert.Equal(t, testRef, ev.Ref)
	assert.Equal(t, testExecutant.GetId(), ev.Executant)
}

func TestFileTouched(t *testing.T) {
	req := &provider.TouchFileRequest{Ref: testRef}
	resp := &provider.TouchFileResponse{}

	ev := FileTouched(resp, req, testSpaceOwner, testExecutant)

	assert.Equal(t, testSpaceOwner, ev.SpaceOwner)
	assert.Equal(t, testRef, ev.Ref)
	assert.Equal(t, testExecutant.GetId(), ev.Executant)
}

func TestFileLocked(t *testing.T) {
	req := &provider.SetLockRequest{Ref: testRef}
	resp := &provider.SetLockResponse{}

	ev := FileLocked(resp, req, testSpaceOwner, testExecutant)

	assert.Equal(t, testRef, ev.Ref)
	assert.Equal(t, testExecutant.GetId(), ev.Executant)
}

func TestFileUnlocked(t *testing.T) {
	req := &provider.UnlockRequest{Ref: testRef}
	resp := &provider.UnlockResponse{}

	ev := FileUnlocked(resp, req, testSpaceOwner, testExecutant)

	assert.Equal(t, testRef, ev.Ref)
	assert.Equal(t, testExecutant.GetId(), ev.Executant)
}

func TestItemRestored(t *testing.T) {
	oldRef := &provider.Reference{
		ResourceId: &provider.ResourceId{
			StorageId: "storage-1",
			SpaceId:   "space-1",
			OpaqueId:  "trash-key-1",
		},
		Path: "./trash/path",
	}
	req := &provider.RestoreRecycleItemRequest{
		Ref:        oldRef,
		RestoreRef: testRef,
		Key:        "trash-key-1",
	}
	resp := &provider.RestoreRecycleItemResponse{}

	ev := ItemRestored(resp, req, testSpaceOwner, testExecutant)

	assert.Equal(t, testSpaceOwner, ev.SpaceOwner)
	// When RestoreRef is set, Ref should be RestoreRef; OldReference should be req.Ref.
	assert.Equal(t, testRef, ev.Ref)
	assert.Equal(t, oldRef, ev.OldReference)
	assert.Equal(t, testExecutant.GetId(), ev.Executant)
}

func TestFileVersionRestored(t *testing.T) {
	req := &provider.RestoreFileVersionRequest{
		Ref: testRef,
		Key: "v1",
	}
	resp := &provider.RestoreFileVersionResponse{}

	ev := FileVersionRestored(resp, req, testSpaceOwner, testExecutant)

	assert.Equal(t, testSpaceOwner, ev.SpaceOwner)
	assert.Equal(t, testRef, ev.Ref)
	assert.Equal(t, testExecutant.GetId(), ev.Executant)
	assert.Equal(t, "v1", ev.Key)
}

func TestItemMoved(t *testing.T) {
	spaceOwner := &user.UserId{OpaqueId: "owner-1"}
	executant := &user.User{Id: &user.UserId{OpaqueId: "user-1"}}
	newRef := &provider.Reference{
		ResourceId: &provider.ResourceId{StorageId: "storage-1", SpaceId: "space-1", OpaqueId: "node-1"},
		Path:       "./new-name.txt",
	}
	oldRef := &provider.Reference{
		ResourceId: &provider.ResourceId{StorageId: "storage-1", SpaceId: "space-1", OpaqueId: "node-1"},
		Path:       "./old-name.txt",
	}

	result := &storage.MoveResult{
		SpaceOwner:   spaceOwner,
		NewReference: newRef,
		OldReference: oldRef,
	}
	res := &provider.MoveResponse{Status: &rpc.Status{Code: rpc.Code_CODE_OK}}
	req := &provider.MoveRequest{Source: oldRef, Destination: newRef}

	ev := ItemMoved(res, req, result, executant)

	require.Equal(t, spaceOwner, ev.SpaceOwner)
	require.Equal(t, executant.GetId(), ev.Executant)
	require.Equal(t, newRef, ev.Ref)
	require.Equal(t, oldRef, ev.OldReference)
	require.NotNil(t, ev.Timestamp)
}

func TestResourcesUnshared(t *testing.T) {
	ids := make([]*provider.ResourceId, 2500)
	for i := range ids {
		ids[i] = &provider.ResourceId{StorageId: "storage-1", SpaceId: "space-1", OpaqueId: fmt.Sprintf("node-%d", i)}
	}

	evs := ResourcesUnshared(&storage.MoveResult{UnsharedIDs: ids}, testExecutant)

	require.Len(t, evs, 3)
	var got []*provider.ResourceId
	for i, ev := range evs {
		require.Equal(t, testExecutant.GetId(), ev.Executant)
		require.NotNil(t, ev.Timestamp)
		require.LessOrEqual(t, len(ev.IDs), 1000, "batch %d", i)
		got = append(got, ev.IDs...)
	}
	require.Equal(t, ids, got)
}

func TestResourcesUnsharedAtTheCommit(t *testing.T) {
	committed := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	ids := []*provider.ResourceId{{StorageId: "storage-1", SpaceId: "space-1", OpaqueId: "node-1"}}

	evs := ResourcesUnshared(&storage.MoveResult{UnsharedIDs: ids, UnsharedAt: committed}, testExecutant)

	require.Len(t, evs, 1)
	require.True(t, utils.TSToTime(evs[0].Timestamp).Equal(committed))
}

func TestResourcesUnsharedWithoutIDs(t *testing.T) {
	require.Empty(t, ResourcesUnshared(&storage.MoveResult{}, testExecutant))
}

func TestShareRemoved(t *testing.T) {
	executant := &user.User{Id: &user.UserId{OpaqueId: "user-1"}}
	req := &collaboration.RemoveShareRequest{
		Ref: &collaboration.ShareReference{Spec: &collaboration.ShareReference_Id{Id: &collaboration.ShareId{OpaqueId: "share-1"}}},
	}

	t.Run("group share", func(t *testing.T) {
		groupID := &group.GroupId{OpaqueId: "group-1"}
		res := &collaboration.RemoveShareResponse{
			Status: &rpc.Status{Code: rpc.Code_CODE_OK},
			Opaque: utils.AppendJSONToOpaque(nil, "granteegroupid", groupID),
		}

		ev := ShareRemoved(res, req, executant)

		require.Nil(t, ev.GranteeUserID)
		require.Equal(t, groupID.GetOpaqueId(), ev.GranteeGroupID.GetOpaqueId())
	})

	t.Run("user share", func(t *testing.T) {
		userID := &user.UserId{OpaqueId: "user-2"}
		res := &collaboration.RemoveShareResponse{
			Status: &rpc.Status{Code: rpc.Code_CODE_OK},
			Opaque: utils.AppendJSONToOpaque(nil, "granteeuserid", userID),
		}

		ev := ShareRemoved(res, req, executant)

		require.Nil(t, ev.GranteeGroupID)
		require.Equal(t, userID.GetOpaqueId(), ev.GranteeUserID.GetOpaqueId())
	})
}
func TestItemTrashed(t *testing.T) {
	executant := &user.User{Id: &user.UserId{OpaqueId: "executant-id"}}
	spaceOwner := &user.UserId{OpaqueId: "space-owner-id"}

	reqRef := &provider.Reference{
		ResourceId: &provider.ResourceId{
			StorageId: "storage-1",
			SpaceId:   "space-1",
			OpaqueId:  "request-opaque-id",
		},
	}
	req := &provider.DeleteRequest{Ref: reqRef}
	res := &provider.DeleteResponse{}

	tests := []struct {
		name              string
		result            *storage.DeleteResult
		wantStorageId     string
		wantSpaceId       string
		wantOpaqueId      string
		wantSpaceOwnerNil bool
	}{
		{
			name: "decomposedfs flow: typed result has SpaceId/OpaqueId, StorageId is filled from request",
			result: &storage.DeleteResult{
				SpaceOwner: spaceOwner,
				ResourceId: &provider.ResourceId{
					SpaceId:  "space-from-result",
					OpaqueId: "opaque-from-result",
				},
			},
			wantStorageId: "storage-1",
			wantSpaceId:   "space-from-result",
			wantOpaqueId:  "opaque-from-result",
		},
		{
			name:              "non-decomposedfs flow: empty result falls back to req.Ref.ResourceId",
			result:            &storage.DeleteResult{},
			wantStorageId:     "storage-1",
			wantSpaceId:       "space-1",
			wantOpaqueId:      "request-opaque-id",
			wantSpaceOwnerNil: true,
		},
		{
			name:              "nil result falls back to req.Ref.ResourceId",
			result:            nil,
			wantStorageId:     "storage-1",
			wantSpaceId:       "space-1",
			wantOpaqueId:      "request-opaque-id",
			wantSpaceOwnerNil: true,
		},
		{
			name: "typed result with StorageId already set is preserved",
			result: &storage.DeleteResult{
				SpaceOwner: spaceOwner,
				ResourceId: &provider.ResourceId{
					StorageId: "storage-from-result",
					SpaceId:   "space-from-result",
					OpaqueId:  "opaque-from-result",
				},
			},
			wantStorageId: "storage-from-result",
			wantSpaceId:   "space-from-result",
			wantOpaqueId:  "opaque-from-result",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ev := ItemTrashed(res, req, tc.result, executant)

			if ev.ID == nil {
				t.Fatalf("event ID is nil, want non-nil")
			}
			if got := ev.ID.GetStorageId(); got != tc.wantStorageId {
				t.Errorf("StorageId: got %q, want %q", got, tc.wantStorageId)
			}
			if got := ev.ID.GetSpaceId(); got != tc.wantSpaceId {
				t.Errorf("SpaceId: got %q, want %q", got, tc.wantSpaceId)
			}
			if got := ev.ID.GetOpaqueId(); got != tc.wantOpaqueId {
				t.Errorf("OpaqueId: got %q, want %q", got, tc.wantOpaqueId)
			}

			if tc.wantSpaceOwnerNil {
				if ev.SpaceOwner != nil {
					t.Errorf("SpaceOwner: got %v, want nil", ev.SpaceOwner)
				}
			} else if ev.SpaceOwner == nil || ev.SpaceOwner.GetOpaqueId() != spaceOwner.GetOpaqueId() {
				t.Errorf("SpaceOwner: got %v, want %v", ev.SpaceOwner, spaceOwner)
			}

			if ev.Executant.GetOpaqueId() != executant.Id.OpaqueId {
				t.Errorf("Executant: got %v, want %v", ev.Executant, executant.Id)
			}
			if ev.Ref != reqRef {
				t.Errorf("Ref: got %v, want %v", ev.Ref, reqRef)
			}
			if ev.Timestamp == nil {
				t.Errorf("Timestamp: got nil, want non-nil")
			}
		})
	}
}

func TestItemTrashedFallsBackToResponseOpaqueID(t *testing.T) {
	executant := &user.User{Id: &user.UserId{OpaqueId: "executant-id"}}
	req := &provider.DeleteRequest{Ref: &provider.Reference{
		ResourceId: &provider.ResourceId{StorageId: "storage-1", SpaceId: "space-1", OpaqueId: "parent-id"},
		Path:       "./child",
	}}
	res := &provider.DeleteResponse{
		Status: &rpc.Status{Code: rpc.Code_CODE_OK},
		Opaque: utils.AppendPlainToOpaque(nil, "opaque_id", "child-id"),
	}

	ev := ItemTrashed(res, req, nil, executant)

	require.Equal(t, "storage-1", ev.ID.GetStorageId())
	require.Equal(t, "space-1", ev.ID.GetSpaceId())
	require.Equal(t, "child-id", ev.ID.GetOpaqueId())
}

// assertFinalMember checks a value-typed entry in the FinalMembers map without
// copying it directly (which vet flags due to embedded sync.Mutex in protobuf
// types). The entry is JSON round-tripped into a fresh pointer for inspection.
func assertFinalMember(t *testing.T, m map[string]provider.ResourcePermissions, key string, ok func(*provider.ResourcePermissions) bool) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal FinalMembers: %v", err)
	}
	out := map[string]*provider.ResourcePermissions{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal FinalMembers: %v", err)
	}
	got, exists := out[key]
	if !exists {
		t.Errorf("FinalMembers[%q]: missing", key)
		return
	}
	if !ok(got) {
		t.Errorf("FinalMembers[%q]: predicate failed: %+v", key, got)
	}
}

func TestSpaceDeleted(t *testing.T) {
	executant := &user.User{Id: &user.UserId{OpaqueId: "executant-id"}}
	spaceID := &provider.StorageSpaceId{OpaqueId: "space-id"}

	req := &provider.DeleteStorageSpaceRequest{Id: spaceID}
	res := &provider.DeleteStorageSpaceResponse{}

	finalMembers := map[string]provider.ResourcePermissions{
		"user-1":  {Stat: true, GetPath: true},
		"group-1": {Stat: true, AddGrant: true},
	}

	tests := []struct {
		name         string
		result       *storage.DeleteStorageSpaceResult
		wantName     string
		wantHasFinal bool
	}{
		{
			name: "typed result is propagated",
			result: &storage.DeleteStorageSpaceResult{
				SpaceName:    "Mission to Venus",
				FinalMembers: finalMembers,
			},
			wantName:     "Mission to Venus",
			wantHasFinal: true,
		},
		{
			name:     "empty result yields empty event fields",
			result:   &storage.DeleteStorageSpaceResult{},
			wantName: "",
		},
		{
			name:     "nil result yields empty event fields",
			result:   nil,
			wantName: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ev := SpaceDeleted(res, req, tc.result, executant)

			if ev.SpaceName != tc.wantName {
				t.Errorf("SpaceName: got %q, want %q", ev.SpaceName, tc.wantName)
			}
			if tc.wantHasFinal {
				if got, want := len(ev.FinalMembers), len(finalMembers); got != want {
					t.Fatalf("FinalMembers length: got %d, want %d", got, want)
				}
				assertFinalMember(t, ev.FinalMembers, "user-1", func(p *provider.ResourcePermissions) bool {
					return p.GetStat() && p.GetGetPath()
				})
				assertFinalMember(t, ev.FinalMembers, "group-1", func(p *provider.ResourcePermissions) bool {
					return p.GetStat() && p.GetAddGrant()
				})
			} else if ev.FinalMembers != nil {
				t.Errorf("FinalMembers: got non-nil, want nil")
			}
			if ev.ID == nil || ev.ID.GetOpaqueId() != spaceID.GetOpaqueId() {
				t.Errorf("ID: got %v, want %v", ev.ID, spaceID)
			}
			if ev.Executant == nil || ev.Executant.GetOpaqueId() != executant.Id.OpaqueId {
				t.Errorf("Executant: got %v, want %v", ev.Executant, executant.Id)
			}
		})
	}
}

func TestArbitraryMetadataChanged(t *testing.T) {
	spaceOwner := &user.UserId{OpaqueId: "owner-1"}
	executant := &user.User{Id: &user.UserId{OpaqueId: "user-1"}}
	ref := &provider.Reference{ResourceId: &provider.ResourceId{StorageId: "storage-1", SpaceId: "space-1", OpaqueId: "node-1"}}

	t.Run("emits the reported keys sorted", func(t *testing.T) {
		ev, ok := ArbitraryMetadataChanged(ref, &storage.MetadataResult{ChangedKeys: []string{"foo/b", "foo/a"}, RemovedKeys: []string{"bar/b", "bar/a"}}, spaceOwner, executant)
		require.True(t, ok)
		require.Equal(t, spaceOwner, ev.SpaceOwner)
		require.Equal(t, executant.GetId(), ev.Executant)
		require.Equal(t, ref, ev.Ref)
		require.Equal(t, []string{"foo/a", "foo/b"}, ev.ChangedKeys)
		require.Equal(t, []string{"bar/a", "bar/b"}, ev.RemovedKeys)
		require.NotNil(t, ev.Timestamp)
	})

	t.Run("emits nothing when no key changed", func(t *testing.T) {
		_, ok := ArbitraryMetadataChanged(ref, &storage.MetadataResult{}, spaceOwner, executant)
		require.False(t, ok)
	})
}
