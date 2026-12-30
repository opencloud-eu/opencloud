// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package storageprovider

import (
	"context"
	"testing"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/upload"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

func TestStorageProvider(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Storage Provider Suite")
}

type uploadStorage struct{ storage.FS }

func (uploadStorage) GetMD(context.Context, *provider.Reference, []string, []string) (*provider.ResourceInfo, error) {
	return nil, errtypes.NotFound("new file")
}

type captureUpload struct {
	upload.Coordinator
	metadata map[string]string
}

func (c *captureUpload) InitiateUpload(_ context.Context, _ *provider.Reference, _ int64, metadata map[string]string) (map[string]string, error) {
	c.metadata = metadata
	return nil, nil
}

var _ = DescribeTable("InitiateFileUpload with a deferred size", func(ctx SpecContext, length string, deferred bool) {
	coord := &captureUpload{}
	s := &Service{conf: &config{}, Storage: uploadStorage{}, Coordinator: coord}
	req := &provider.InitiateFileUploadRequest{
		Ref:    &provider.Reference{Path: "/backup"},
		Opaque: utils.AppendPlainToOpaque(nil, "sizedeferred", "true"),
	}
	if length != "" {
		req.Opaque = utils.AppendPlainToOpaque(req.Opaque, "Upload-Length", length)
	}
	_, err := s.InitiateFileUpload(ctx, req)
	Expect(err).NotTo(HaveOccurred())
	Expect(coord.metadata).NotTo(BeNil())
	if deferred {
		Expect(coord.metadata).To(HaveKeyWithValue("sizedeferred", "true"))
	} else {
		Expect(coord.metadata).NotTo(HaveKey("sizedeferred"))
	}
},
	Entry("forwards a third-party copy without a length", "", true),
	Entry("forwards a streamed PUT", "-1", true),
	Entry("honours an explicit zero length", "0", false),
)
