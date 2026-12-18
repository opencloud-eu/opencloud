// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package status_test

import (
	"context"
	"net/http"

	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
)

var _ = Describe("too many requests", func() {
	It("has a status constructor with CODE_RESOURCE_EXHAUSTED", func() {
		st := status.NewTooManyRequests(context.Background(), "slow down")

		Expect(st.Code).To(Equal(rpc.Code_CODE_RESOURCE_EXHAUSTED))
		Expect(st.Message).To(Equal("slow down"))
	})

	It("is the status of a TooManyRequests error, which answers 429 over HTTP", func() {
		st := status.NewStatusFromErrType(context.Background(), "auth", errtypes.TooManyRequests("slow down"))

		Expect(st.Code).To(Equal(rpc.Code_CODE_RESOURCE_EXHAUSTED))
		Expect(st.Message).To(ContainSubstring("slow down"))
		Expect(status.HTTPStatusFromCode(st.Code)).To(Equal(http.StatusTooManyRequests))
	})
})
