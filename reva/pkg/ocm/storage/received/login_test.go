// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocm_test

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
)

// Nextcloud takes the secret of a share only as the user name of Basic.
func TestSecretLogin(t *testing.T) {
	file := filepath.Join(t.TempDir(), "upload")
	require.NoError(t, os.WriteFile(file, []byte("content"), 0o600))
	ref := &provider.Reference{Path: "/share-1/new.txt"}
	stat := func(ctx context.Context, fs storage.FS) error { _, err := fs.GetMD(ctx, ref, nil, nil); return err }
	del := func(ctx context.Context, fs storage.FS) error { _, err := fs.Delete(ctx, ref); return err }
	upload := func(ctx context.Context, fs storage.FS) error {
		body := io.NopCloser(strings.NewReader("content"))
		return fs.CommitUpload(ctx, ref, "session", storage.UploadSource{Path: file, Body: body, Length: 7})
	}
	for name, tc := range map[string]struct {
		op    func(context.Context, storage.FS) error
		takes string
		want  []string // the requests of op and of a stat after it
	}{
		"bearer":          {stat, "Bearer", []string{"PROPFIND Bearer", "PROPFIND Bearer"}},
		"basic":           {stat, "Basic", []string{"PROPFIND Bearer", "PROPFIND Basic", "PROPFIND Basic"}},
		"without a body":  {del, "Basic", []string{"DELETE Bearer", "DELETE Basic", "PROPFIND Basic"}},
		"upload":          {upload, "Basic", []string{"PUT Bearer", "PUT Basic content", "PROPFIND Basic"}},
		"nothing is kept": {stat, "", []string{"PROPFIND Bearer", "PROPFIND Basic", "PROPFIND Bearer", "PROPFIND Basic"}},
	} {
		t.Run(name, func(t *testing.T) {
			var seen []string
			fs, ctx := mountShare(t, provider.ResourceType_RESOURCE_TYPE_CONTAINER, func(w http.ResponseWriter, r *http.Request) {
				login, _, _ := strings.Cut(r.Header.Get("Authorization"), " ")
				request := r.Method + " " + login
				user, _, _ := r.BasicAuth()
				switch {
				case login != tc.takes || login == "Basic" && user != "secret":
					w.WriteHeader(http.StatusUnauthorized)
				case r.Method == "PROPFIND":
					w.WriteHeader(http.StatusMultiStatus)
					_, _ = io.WriteString(w, propfindResponse("d", ""))
				default:
					body, _ := io.ReadAll(r.Body)
					request = strings.TrimSpace(request + " " + string(body))
					w.WriteHeader(http.StatusNoContent)
				}
				seen = append(seen, request)
			})

			err := tc.op(ctx, fs)
			statErr := stat(ctx, fs)

			require.Equal(t, tc.want, seen)
			if tc.takes != "" {
				require.NoError(t, err)
				require.NoError(t, statErr)
			}
		})
	}
}
