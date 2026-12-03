// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package publicshares_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	link "github.com/cs3org/go-cs3apis/cs3/sharing/link/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/opencloud-eu/reva/v3/pkg/auth"
	"github.com/opencloud-eu/reva/v3/pkg/auth/manager/publicshares"
	"github.com/opencloud-eu/reva/v3/pkg/errtypes"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/todo/pool"
	cs3mocks "github.com/opencloud-eu/reva/v3/tests/cs3mocks/mocks"
)

func TestPublicshares(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Publicshares Suite")
}

const (
	password    = "s3cr3t"
	maxAttempts = 3
)

var counter int

// unique returns a name no other test uses: neither the gateway selectors nor
// the memory store are bound to a single test.
func unique(prefix string) string {
	counter++
	return fmt.Sprintf("%s-%d", prefix, counter)
}

func mockGateway(addr string) *cs3mocks.GatewayAPIClient {
	gatewayClient := &cs3mocks.GatewayAPIClient{}
	pool.RemoveSelector("GatewaySelector" + addr)
	pool.GetSelector[gateway.GatewayAPIClient](
		"GatewaySelector",
		addr,
		func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
			return gatewayClient
		},
	)
	return gatewayClient
}

func newManager(addr string, timeGap time.Duration, attempts int) auth.Manager {
	m, err := publicshares.New(map[string]any{
		"gateway_addr":             addr,
		"brute_force_time_gap":     timeGap,
		"brute_force_max_attempts": attempts,
		"store_type":               "memory",
		"store_database":           unique("database"),
		"store_table":              "brute-force-protection",
	}, nil)
	Expect(err).ToNot(HaveOccurred())
	return m
}

// asIncoming turns the metadata a client would send into the metadata a server receives.
func asIncoming(ctx context.Context) context.Context {
	md, _ := metadata.FromOutgoingContext(ctx)
	return metadata.NewIncomingContext(context.Background(), md)
}

var _ = Describe("Authenticate", func() {
	var (
		ctx   context.Context
		gw    *cs3mocks.GatewayAPIClient
		m     auth.Manager
		token string
	)

	// a share that is protected with `password`
	protectShare := func(token string) {
		gw.On("GetPublicShareByToken", mock.Anything, mock.MatchedBy(func(req *link.GetPublicShareByTokenRequest) bool {
			return req.GetToken() == token && req.GetAuthentication().GetPassword() == password
		})).Return(&link.GetPublicShareByTokenResponse{
			Status: &rpc.Status{Code: rpc.Code_CODE_OK},
			Share: &link.PublicShare{
				Id:          &link.PublicShareId{OpaqueId: "share-" + token},
				Token:       token,
				Owner:       &userpb.UserId{OpaqueId: "space", Type: userpb.UserType_USER_TYPE_SPACE_OWNER},
				ResourceId:  &provider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "file"},
				Permissions: &link.PublicSharePermissions{Permissions: &provider.ResourcePermissions{InitiateFileDownload: true}},
			},
		}, nil)
		gw.On("GetPublicShareByToken", mock.Anything, mock.MatchedBy(func(req *link.GetPublicShareByTokenRequest) bool {
			return req.GetToken() == token
		})).Return(&link.GetPublicShareByTokenResponse{
			Status: &rpc.Status{Code: rpc.Code_CODE_PERMISSION_DENIED, Message: "wrong password"},
		}, nil)
	}

	expectInvalidCredentials := func(ctx context.Context, token, secret string) {
		GinkgoHelper()
		_, _, err := m.Authenticate(ctx, token, secret)
		Expect(err).To(BeAssignableToTypeOf(errtypes.InvalidCredentials("")))
	}
	expectTooManyRequests := func(ctx context.Context, token, secret string) {
		GinkgoHelper()
		_, _, err := m.Authenticate(ctx, token, secret)
		Expect(err).To(BeAssignableToTypeOf(errtypes.TooManyRequests("")))
	}
	expectSuccess := func(ctx context.Context, token, secret string) {
		GinkgoHelper()
		u, scope, err := m.Authenticate(ctx, token, secret)
		Expect(err).ToNot(HaveOccurred())
		Expect(u).ToNot(BeNil())
		Expect(scope).ToNot(BeEmpty())
	}

	BeforeEach(func() {
		ctx = context.Background()
		addr := unique("publicshares-test-gateway")
		gw = mockGateway(addr)
		m = newManager(addr, time.Hour, maxAttempts)
		token = unique("sharetoken")
		protectShare(token)
	})

	It("rejects wrong passwords, and blocks the share once there were too many", func() {
		for i := 0; i < maxAttempts; i++ {
			expectInvalidCredentials(ctx, token, "password|wrong")
		}
		expectTooManyRequests(ctx, token, "password|wrong")
	})

	It("blocks a blocked share for everyone, also with the right password, and doesn't look it up", func() {
		expectSuccess(ctx, token, "password|"+password)
		for i := 0; i <= maxAttempts; i++ {
			_, _, _ = m.Authenticate(ctx, token, "password|wrong")
		}
		lookups := len(gw.Calls)

		expectTooManyRequests(ctx, token, "password|"+password)
		expectTooManyRequests(ctx, token, "password|")
		expectTooManyRequests(ctx, token, "signature|sig|2030-01-01T00:00:00Z")
		Expect(gw.Calls).To(HaveLen(lookups))
	})

	It("keeps other shares accessible", func() {
		other := unique("sharetoken")
		protectShare(other)
		for i := 0; i <= maxAttempts; i++ {
			_, _, _ = m.Authenticate(ctx, token, "password|wrong")
		}

		expectSuccess(ctx, other, "password|"+password)
	})

	It("does not forget the failed attempts after a successful one", func() {
		for i := 0; i < maxAttempts-1; i++ {
			expectInvalidCredentials(ctx, token, "password|wrong")
		}
		expectSuccess(ctx, token, "password|"+password)
		expectInvalidCredentials(ctx, token, "password|wrong")
		expectTooManyRequests(ctx, token, "password|wrong")
	})

	DescribeTable("does not count requests that are no password guess",
		func(secret string) {
			for i := 0; i < maxAttempts+2; i++ {
				expectInvalidCredentials(ctx, token, secret)
			}
			expectSuccess(ctx, token, "password|"+password)
		},
		Entry("no password", "password|"),
		Entry("an invalid signature", "signature|invalid|2030-01-01T00:00:00Z"),
		Entry("an empty signature", "signature||"),
		Entry("no credentials at all", ""),
	)

	It("does not count wrong passwords of a request that is marked to be skipped", func() {
		skip := asIncoming(publicshares.MarkSkipAttemptContext(ctx, token))
		for i := 0; i < maxAttempts+2; i++ {
			expectInvalidCredentials(skip, token, "password|wrong")
		}
		expectSuccess(ctx, token, "password|"+password)
	})

	It("counts wrong passwords when another share is marked to be skipped", func() {
		skip := asIncoming(publicshares.MarkSkipAttemptContext(ctx, "othertoken"))
		for i := 0; i < maxAttempts; i++ {
			expectInvalidCredentials(skip, token, "password|wrong")
		}
		expectTooManyRequests(skip, token, "password|wrong")
	})

	It("still blocks a blocked share for a request that is marked to be skipped", func() {
		for i := 0; i <= maxAttempts; i++ {
			_, _, _ = m.Authenticate(ctx, token, "password|wrong")
		}

		expectTooManyRequests(asIncoming(publicshares.MarkSkipAttemptContext(ctx, token)), token, "password|"+password)
	})

	It("does not count requests for a share that doesn't exist", func() {
		missing := unique("missing")
		gw.On("GetPublicShareByToken", mock.Anything, mock.MatchedBy(func(req *link.GetPublicShareByTokenRequest) bool {
			return req.GetToken() == missing
		})).Return(&link.GetPublicShareByTokenResponse{
			Status: &rpc.Status{Code: rpc.Code_CODE_NOT_FOUND, Message: "not found"},
		}, nil)

		for i := 0; i < maxAttempts+2; i++ {
			_, _, err := m.Authenticate(ctx, missing, "password|wrong")
			Expect(err).To(BeAssignableToTypeOf(errtypes.NotFound("")))
		}
	})

	DescribeTable("never blocks a share when the protection is disabled",
		func(timeGap time.Duration, attempts int) {
			addr := unique("publicshares-test-gateway")
			gw = mockGateway(addr)
			m = newManager(addr, timeGap, attempts)
			protectShare(token)

			for i := 0; i < 10; i++ {
				expectInvalidCredentials(ctx, token, "password|wrong")
			}
			expectSuccess(ctx, token, "password|"+password)
		},
		Entry("no time gap", time.Duration(0), 5),
		Entry("no attempts", time.Hour, 0),
	)

	It("works without any brute force configuration", func() {
		addr := unique("publicshares-test-gateway")
		gw = mockGateway(addr)
		var err error
		m, err = publicshares.New(map[string]any{"gateway_addr": addr}, nil)
		Expect(err).ToNot(HaveOccurred())
		protectShare(token)

		for i := 0; i < 10; i++ {
			expectInvalidCredentials(ctx, token, "password|wrong")
		}
		expectSuccess(ctx, token, "password|"+password)
	})
})
