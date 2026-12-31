package claimsmapper

import (
	"testing"

	"github.com/opencloud-eu/opencloud/reva/pkg/conversions"
	"github.com/stretchr/testify/require"
)

func TestMapClaims(t *testing.T) {
	type innercase struct {
		input           string
		expectedNoMatch bool
		expectedSpaceID string
		expectedRole    string
	}
	var testCases = []struct {
		regexp  string
		mapping []string
		cases   []innercase
	}{
		{
			regexp: "some-string:moreinfo:([a-zA-Z0-9-]+):and-the-role-is-(.*)",
			cases: []innercase{
				{
					input:           "some-string:moreinfo:here-is-my-uuid:and-the-role-is-spaceviewer",
					expectedSpaceID: "here-is-my-uuid",
					expectedRole:    "spaceviewer",
				},
				{
					input:           "some-string:moreinfo:here-is-my-uuid:and-the-role-is-denied",
					expectedNoMatch: true,
				},
				{
					input:           "some-otherthing:moreinfo:here-is-my-uuid:and-the-role-is-not-here",
					expectedNoMatch: true,
				},
			},
		},
		{
			regexp:  "spaceid=([a-zA-Z0-9-]+),roleid=(.*)",
			mapping: []string{"overseer:manager", "worker:spaceeditor", "ghoul:spaceviewer"},
			cases: []innercase{
				{
					input:           "spaceid=vault36,roleid=overseer",
					expectedSpaceID: "vault36",
					expectedRole:    "manager",
				},
				{
					input:           "spaceid=vault36,roleid=worker",
					expectedSpaceID: "vault36",
					expectedRole:    "spaceeditor",
				},
				{
					input:           "spaceid=vault36,roleid=ghoul",
					expectedSpaceID: "vault36",
					expectedRole:    "spaceviewer",
				},
				{
					input:           "spaceid=vault36,roleid=radroach",
					expectedNoMatch: true,
				},
				{
					input:           "differentid=vault36,roleid=overseer",
					expectedNoMatch: true,
				},
			},
		},
	}

	for _, tc := range testCases {
		cm, err := NewClaimsMapper(tc.regexp, tc.mapping)
		require.NoError(t, err)
		for _, c := range tc.cases {
			match, spaceID, role := cm.Exec(c.input)
			require.Equal(t, !c.expectedNoMatch, match, c.input)
			require.Equal(t, c.expectedSpaceID, spaceID, c.input)
			require.Equal(t, c.expectedRole, role, c.input)
		}

	}
}

func TestNewClaimsMapperRoles(t *testing.T) {
	for role, want := range map[string]bool{
		conversions.RoleSpaceViewer:                               true,
		conversions.RoleSpaceViewerWithVersions:                   true,
		conversions.RoleSpaceEditor:                               true,
		conversions.RoleSpaceEditorWithoutVersions:                true,
		conversions.RoleSpaceEditorWithoutTrashbin:                true,
		conversions.RoleSpaceEditorWithoutVersionsWithoutTrashbin: true,
		conversions.RoleManager:                                   true,
		conversions.RoleDenied:                                    false,
		conversions.RoleViewer:                                    false,
		conversions.RoleEditor:                                    false,
		conversions.RoleUploader:                                  false,
		conversions.RoleCoowner:                                   false,
		"reader":                                                  false,
	} {
		t.Run(role, func(t *testing.T) {
			_, err := NewClaimsMapper("^(.+):(.+)$", []string{"claimrole:" + role})
			if want {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "'"+role+"'")
			}
		})
	}
}
