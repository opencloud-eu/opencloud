// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package storageprovider

import (
	"testing"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
)

func TestValidateIfMatch(t *testing.T) {
	existing := &provider.ResourceInfo{Etag: `"abc"`}
	tests := []struct {
		name    string
		ifMatch string
		info    *provider.ResourceInfo
		want    bool
	}{
		{"same etag", `"abc"`, existing, true},
		{"other etag", `"xyz"`, existing, false},
		{"etag on a missing file", `"abc"`, nil, false},
		// RFC 9110, section 13.1.1: * matches any current representation
		{"* on an existing file", "*", existing, true},
		{"* on a missing file", "*", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := validateIfMatch(tt.ifMatch, tt.info); got != tt.want {
				t.Errorf("validateIfMatch(%q, %v) = %v, want %v", tt.ifMatch, tt.info, got, tt.want)
			}
		})
	}
}
