package eventsmiddleware

import (
	"testing"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	types "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/reva/pkg/audit"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

func TestSpaceUpdateChanges(t *testing.T) {
	update := func(s *provider.StorageSpace) *audit.Change {
		s.Root = root
		ev, found := auditEvent(&provider.UpdateStorageSpaceRequest{StorageSpace: s}, &provider.UpdateStorageSpaceResponse{Status: ok}, &storagespace.ItemSlot{Name: "Audit Test"})
		require.True(t, found)
		assert.Equal(t, audit.SpaceUpdate, ev.Definition)
		assert.Equal(t, "Audit Test", ev.Target.Name, "the name before the update")
		return ev.Change
	}

	assert.Equal(t, &audit.Change{After: map[string]any{"name": "Renamed"}}, update(&provider.StorageSpace{Name: "Renamed"}))

	o := utils.AppendPlainToOpaque(nil, "description", "Team files")
	o = utils.AppendPlainToOpaque(o, "readme", "storage$space!readme-id")
	assert.Equal(t, &audit.Change{After: map[string]any{"description": "Team files", "readme": "storage$space!readme-id"}}, update(&provider.StorageSpace{Opaque: o}))

	assert.Equal(t, &audit.Change{After: map[string]any{"description": ""}}, update(&provider.StorageSpace{Opaque: utils.AppendPlainToOpaque(nil, "description", "")}), "a removed description")
	assert.Equal(t, &audit.Change{After: map[string]any{"content_type": "application/vnd.opencloud.vault"}}, update(&provider.StorageSpace{Opaque: utils.AppendPlainToOpaque(nil, "contentType", "application/vnd.opencloud.vault")}), "a space turned into an end-to-end encrypted one")
	assert.Equal(t, &audit.Change{After: map[string]any{"content_type": ""}}, update(&provider.StorageSpace{Opaque: utils.AppendPlainToOpaque(nil, "contentType", "")}), "a removed content type")
	assert.Nil(t, update(&provider.StorageSpace{}))
}

func TestSpaceCreateContentType(t *testing.T) {
	create := func(o *types.Opaque) audit.Event {
		req := &provider.CreateStorageSpaceRequest{Type: "project", Name: "HR", Opaque: o}
		res := &provider.CreateStorageSpaceResponse{Status: ok, StorageSpace: &provider.StorageSpace{Root: root}}
		ev, found := auditEvent(req, res, &storagespace.ItemSlot{})
		require.True(t, found)
		assert.Equal(t, audit.SpaceCreate, ev.Definition)
		assert.Equal(t, "HR", ev.Target.Name)
		return ev
	}

	ev := create(utils.AppendPlainToOpaque(nil, "contentType", "application/vnd.opencloud.vault"))
	assert.Equal(t, &audit.Change{After: map[string]any{"content_type": "application/vnd.opencloud.vault"}}, ev.Change, "an end-to-end encrypted space")

	ev = create(utils.AppendPlainToOpaque(nil, "contentType", "text/plain"))
	assert.Equal(t, &audit.Change{After: map[string]any{"content_type": "text/plain"}}, ev.Change, "any content type")

	o := utils.AppendPlainToOpaque(nil, "spaceid", "space")
	o = utils.AppendPlainToOpaque(o, "description", "Team files")
	o = utils.AppendPlainToOpaque(o, "spaceAlias", "project/hr")
	o = utils.AppendPlainToOpaque(o, "contentType", "application/vnd.opencloud.vault")
	assert.Equal(t, &audit.Change{After: map[string]any{"content_type": "application/vnd.opencloud.vault"}}, create(o).Change, "only the content type is recorded")

	assert.Nil(t, create(nil).Change, "a space without a content type")
	assert.Nil(t, create(utils.AppendPlainToOpaque(nil, "contentType", "")).Change, "an empty content type")
}

func TestSpaceEnableChanges(t *testing.T) {
	enable := func(s *provider.StorageSpace) audit.Event {
		s.Root = root
		req := &provider.UpdateStorageSpaceRequest{StorageSpace: s, Opaque: utils.AppendPlainToOpaque(nil, "restore", "true")}
		ev, found := auditEvent(req, &provider.UpdateStorageSpaceResponse{Status: ok}, &storagespace.ItemSlot{Name: "HR"})
		require.True(t, found)
		assert.Equal(t, audit.SpaceEnable, ev.Definition)
		return ev
	}

	assert.Nil(t, enable(&provider.StorageSpace{}).Change, "a plain restore")
	ev := enable(&provider.StorageSpace{Opaque: utils.AppendPlainToOpaque(nil, "contentType", "application/vnd.opencloud.vault")})
	assert.Equal(t, &audit.Change{After: map[string]any{"content_type": "application/vnd.opencloud.vault"}}, ev.Change, "a restore that also turns the space into an end-to-end encrypted one")
}

func TestSpaceDisableHasTheSpaceID(t *testing.T) {
	for _, purge := range []bool{false, true} {
		req := &provider.DeleteStorageSpaceRequest{Id: &provider.StorageSpaceId{OpaqueId: "storage$space!space"}}
		if purge {
			req.Opaque = utils.AppendPlainToOpaque(nil, "purge", "")
		}
		ev, found := auditEvent(req, &provider.DeleteStorageSpaceResponse{Status: ok}, &storagespace.ItemSlot{Name: "Team"})
		require.True(t, found)
		assert.Equal(t, "storage$space", ev.Target.SpaceID)
		assert.Equal(t, "Team", ev.Target.Name)
	}
}

func TestSpaceQuotaChange(t *testing.T) {
	update := func(s *provider.StorageSpace) audit.Event {
		s.Root = root
		ev, found := auditEvent(&provider.UpdateStorageSpaceRequest{StorageSpace: s}, &provider.UpdateStorageSpaceResponse{Status: ok}, &storagespace.ItemSlot{Name: "Finance"})
		require.True(t, found)
		return ev
	}

	ev := update(&provider.StorageSpace{Quota: &provider.Quota{QuotaMaxBytes: 10737418240}})
	assert.Equal(t, audit.SpaceQuotaChange, ev.Definition, "only the quota changed")
	assert.Equal(t, &audit.Change{After: map[string]any{"quota": uint64(10737418240)}}, ev.Change)

	ev = update(&provider.StorageSpace{Name: "Finance 2026", Quota: &provider.Quota{QuotaMaxBytes: 10737418240}})
	assert.Equal(t, audit.SpaceUpdate, ev.Definition, "a rename in the same PATCH is not lost")
	assert.Equal(t, &audit.Change{After: map[string]any{"name": "Finance 2026", "quota": uint64(10737418240)}}, ev.Change)
}
