package options_test

import (
	"errors"
	"testing"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/options"
)

func TestValidatePersonalSpacePathTemplate(t *testing.T) {
	for _, tc := range []struct {
		personal   string
		deprecated bool
	}{
		{personal: "users/{{.User.Id.OpaqueId}}"},
		// the space type of a personal space is always personal
		{personal: "{{.SpaceType}}/{{.User.Username}}"},
		{personal: "{{ .SpaceType }}/{{.User.Username}}"},
		{personal: "{{.User.Username}}", deprecated: true},
	} {
		o, err := options.New(map[string]any{
			"root":                       "/storage",
			"personalspacepath_template": tc.personal,
			"generalspacepath_template":  "projects/{{.SpaceId}}",
		})
		if err != nil {
			t.Fatal(err)
		}
		err = o.ValidateSpacePathTemplates()
		if deprecated := errors.Is(err, options.ErrDeprecatedSpacePathTemplate); deprecated != tc.deprecated || (err != nil && !deprecated) {
			t.Errorf("%q: got %v, deprecated %v", tc.personal, err, tc.deprecated)
		}
	}
}

func TestValidateSpacePathTemplatesUploadDirectory(t *testing.T) {
	for general, valid := range map[string]bool{
		"data/projects/{{.SpaceId}}":  true,
		"data/uploads/{{.SpaceId}}":   false,
		"data/uploads/x/{{.SpaceId}}": false,
		"other/{{.SpaceId}}":          true,
	} {
		o, err := options.New(map[string]any{
			"root":                       "/storage",
			"upload_directory":           "/storage/data/uploads",
			"personalspacepath_template": "users/{{.User.Id.OpaqueId}}",
			"generalspacepath_template":  general,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := o.ValidateSpacePathTemplates(); (err == nil) != valid {
			t.Errorf("%q: got %v, valid %v", general, err, valid)
		}
	}
}

func TestValidateSpacePathTemplates(t *testing.T) {
	for _, tc := range []struct {
		general    string
		valid      bool
		deprecated bool
	}{
		{general: "", valid: true},
		{general: "projects/{{.SpaceId}}", valid: true},
		{general: "/projects/{{.SpaceId}}", valid: true},
		{general: "projects/{{.SpaceType}}/{{.SpaceName}}/{{.SpaceId}}", valid: true},
		{general: "projects/p{{ 0 }}/{{.SpaceId}}", valid: true},
		{general: "{{.SpaceId}}", deprecated: true},
		{general: "{{.SpaceType}}/{{.SpaceId}}", deprecated: true},
		// the fixed text keeps it from matching every directory
		{general: "p{{.SpaceType}}/{{.SpaceId}}", valid: true},
		{general: "indexes/{{.SpaceId}}"},
		{general: "changes/{{.SpaceId}}"},
		{general: "uploads/{{.SpaceId}}"},
		{general: "../{{.SpaceId}}"},
	} {
		o, err := options.New(map[string]any{
			"root":                       "/storage",
			"personalspacepath_template": "users/{{.User.Id.OpaqueId}}",
			"generalspacepath_template":  tc.general,
		})
		if err != nil {
			t.Fatal(err)
		}
		err = o.ValidateSpacePathTemplates()
		if deprecated := errors.Is(err, options.ErrDeprecatedSpacePathTemplate); deprecated != tc.deprecated {
			t.Errorf("%q: got %v, deprecated %v", tc.general, err, tc.deprecated)
		}
		if valid := err == nil; valid != tc.valid {
			t.Errorf("%q: got %v, valid %v", tc.general, err, tc.valid)
		}
	}
}
