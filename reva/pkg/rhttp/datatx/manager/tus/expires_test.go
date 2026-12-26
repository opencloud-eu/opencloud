// SPDX-License-Identifier: Apache-2.0

package tus

import (
	"context"
	"net/http/httptest"
	"testing"

	tusd "github.com/tus/tusd/v2/pkg/handler"

	"github.com/opencloud-eu/opencloud/reva/pkg/upload"
)

type expiryUpload struct {
	tusd.Upload
}

func (e *expiryUpload) GetInfo(ctx context.Context) (tusd.FileInfo, error) {
	return tusd.FileInfo{
		MetaData: tusd.MetaData{"expires": "1700000000"},
	}, nil
}

type expiryCoordinator struct {
	upload.Coordinator
}

func (e *expiryCoordinator) GetUpload(ctx context.Context, id string) (tusd.Upload, error) {
	return &expiryUpload{}, nil
}

func TestUploadExpires(t *testing.T) {
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest("HEAD", "/uploads/1", nil)
	setHeaders(&expiryCoordinator{}, false, recorder, req)
	expected := "Tue, 14 Nov 2023 22:13:20 GMT"
	if got := recorder.Header().Get("Upload-Expires"); got != expected {
		t.Errorf("Upload-Expires = %q, want %q", got, expected)
	}
}
