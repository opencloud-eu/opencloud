// Package schemaextensions loads the schema extension definitions of an
// instance from its configuration files.
package schemaextensions

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/opencloud-eu/reva/v3/pkg/schemaextensions"
	"gopkg.in/yaml.v3"
)

type file struct {
	SchemaExtensions []schemaextensions.Definition `yaml:"schemaExtensions"`
}

// Load reads the definitions of all files. A location is a path or a glob
// pattern like '/web/apps/*/extensions.yaml': a pattern without matches is
// ignored, a path to a missing file is an error. Without a location the schema
// is empty.
func Load(locations []string) (*schemaextensions.Schema, error) {
	var definitions []schemaextensions.Definition
	for _, location := range locations {
		location = strings.TrimSpace(location)
		if location == "" {
			continue
		}
		paths := []string{location}
		if strings.ContainsAny(location, `*?[`) {
			matches, err := filepath.Glob(location)
			if err != nil {
				return nil, fmt.Errorf("schema extensions: pattern %q: %w", location, err)
			}
			paths = matches
		}
		for _, path := range paths {
			content, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("schema extensions: %w", err)
			}
			var f file
			dec := yaml.NewDecoder(bytes.NewReader(content))
			dec.KnownFields(true)
			if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
				return nil, fmt.Errorf("schema extensions: %s: %w", path, err)
			}
			definitions = append(definitions, f.SchemaExtensions...)
		}
	}
	schema, err := schemaextensions.NewSchema(definitions)
	if err != nil {
		return nil, fmt.Errorf("schema extensions: %w", err)
	}
	return schema, nil
}
