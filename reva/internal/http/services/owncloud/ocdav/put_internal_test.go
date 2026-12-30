// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocdav

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"

	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

var _ = DescribeTable("streaming a WebDAV PUT", func(ctx SpecContext, proto int) {
	const data = "streamed backup"
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer GinkgoRecover()
		Expect(r.ContentLength).To(Equal(int64(-1)))
		b, err := io.ReadAll(r.Body)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).To(Equal(data))
		w.Header().Set("ETag", `"stored"`)
	}))
	defer target.Close()
	client := &mocks.GatewayAPIClient{}
	client.On("InitiateFileUpload", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
		opaque := args.Get(1).(*provider.InitiateFileUploadRequest).Opaque
		Expect(utils.ReadPlainFromOpaque(opaque, "sizedeferred")).To(Equal("true"))
		Expect(utils.ReadPlainFromOpaque(opaque, "Upload-Length")).To(Equal("-1"))
	}).Return(&gateway.InitiateFileUploadResponse{
		Status:    status.NewOK(ctx),
		Opaque:    utils.AppendPlainToOpaque(nil, "created", "true"),
		Protocols: []*gateway.FileUploadProtocol{{Protocol: "simple", UploadEndpoint: target.URL}},
	}, nil).Once()
	s := &svc{gatewaySelector: gatewayStub{client: client}, client: target.Client()}
	dav := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer GinkgoRecover()
		Expect(r.ProtoMajor).To(Equal(proto))
		Expect(r.Header).NotTo(HaveKey("Content-Length"))
		if proto == 1 {
			Expect(r.TransferEncoding).To(Equal([]string{"chunked"}))
		}
		s.handlePut(r.Context(), w, r, &provider.Reference{Path: "/backup"}, zerolog.Nop())
	}))
	dav.EnableHTTP2 = proto == 2
	dav.StartTLS()
	defer dav.Close()
	req, err := http.NewRequest(http.MethodPut, dav.URL, io.NopCloser(strings.NewReader(data)))
	Expect(err).NotTo(HaveOccurred())
	res, err := dav.Client().Do(req)
	Expect(err).NotTo(HaveOccurred())
	defer res.Body.Close()
	Expect(res.StatusCode).To(Equal(http.StatusCreated))
	Expect(res.Header.Get("ETag")).To(Equal(`"stored"`))
	client.AssertExpectations(GinkgoT())
}, Entry("with chunked HTTP/1.1", 1), Entry("without a length over HTTP/2", 2))

var _ = Describe("PUT length", func() {
	It("distinguishes a bodyless request from an explicit Upload-Length", func() {
		r := httptest.NewRequest(http.MethodPut, "/", nil)
		length, err := getContentLength(r)
		Expect(err).NotTo(HaveOccurred())
		Expect(length).To(BeZero())
		r.Header.Set("Upload-Length", "10")
		length, err = getContentLength(r)
		Expect(err).NotTo(HaveOccurred())
		Expect(length).To(Equal(int64(10)))
	})
	DescribeTable("rejects invalid Upload-Length", func(value string) {
		r := httptest.NewRequest(http.MethodPut, "/", nil)
		r.Header.Set("Upload-Length", value)
		_, err := getContentLength(r)
		Expect(err).To(HaveOccurred())
	}, Entry("negative", "-1"), Entry("non-numeric", "invalid"), Entry("empty", ""), Entry("overflow", "9223372036854775808"))
})
