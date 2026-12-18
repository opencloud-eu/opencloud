// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package publicshares_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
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
	microstore "go-micro.dev/v4/store"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/opencloud-eu/opencloud/reva/pkg/auth"
	"github.com/opencloud-eu/opencloud/reva/pkg/auth/manager/publicshares"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

func TestPublicshares(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Publicshares Suite")
}

const (
	password    = "s3cr3t"
	signature   = "validsignature"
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

// countingStore is a working store that counts its reads, and that fails
// every call once it is broken.
type countingStore struct {
	microstore.Store
	reads  atomic.Int32
	broken atomic.Bool
	// readOnly makes only the writes fail
	readOnly atomic.Bool
}

var errBroken = fmt.Errorf("store unavailable")

func (s *countingStore) Read(key string, opts ...microstore.ReadOption) ([]*microstore.Record, error) {
	s.reads.Add(1)
	if s.broken.Load() {
		return nil, errBroken
	}
	return s.Store.Read(key, opts...)
}

func (s *countingStore) Write(r *microstore.Record, opts ...microstore.WriteOption) error {
	if s.broken.Load() || s.readOnly.Load() {
		return errBroken
	}
	return s.Store.Write(r, opts...)
}

var _ = Describe("Authenticate", func() {
	var (
		ctx   context.Context
		gw    *cs3mocks.GatewayAPIClient
		m     auth.Manager
		token string
	)

	hasPassword := func(token string) any {
		return mock.MatchedBy(func(req *link.GetPublicShareByTokenRequest) bool {
			return req.GetToken() == token && req.GetAuthentication().GetPassword() == password
		})
	}
	hasSignature := func(token string) any {
		return mock.MatchedBy(func(req *link.GetPublicShareByTokenRequest) bool {
			return req.GetToken() == token && req.GetAuthentication().GetSignature().GetSignature() == signature
		})
	}
	anyPassword := func(token string) any {
		return mock.MatchedBy(func(req *link.GetPublicShareByTokenRequest) bool {
			return req.GetToken() == token && req.GetAuthentication().GetPassword() != ""
		})
	}
	hasToken := func(token string) any {
		return mock.MatchedBy(func(req *link.GetPublicShareByTokenRequest) bool {
			return req.GetToken() == token
		})
	}
	granted := func(token string) *link.GetPublicShareByTokenResponse {
		return &link.GetPublicShareByTokenResponse{
			Status: &rpc.Status{Code: rpc.Code_CODE_OK},
			Share: &link.PublicShare{
				Id:                &link.PublicShareId{OpaqueId: "share-" + token},
				Token:             token,
				Owner:             &userpb.UserId{OpaqueId: "space", Type: userpb.UserType_USER_TYPE_SPACE_OWNER},
				ResourceId:        &provider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "file"},
				Permissions:       &link.PublicSharePermissions{Permissions: &provider.ResourcePermissions{InitiateFileDownload: true}},
				PasswordProtected: true,
			},
		}
	}
	// the answer for a share without a password
	open := func(token string) *link.GetPublicShareByTokenResponse {
		res := granted(token)
		res.Share.PasswordProtected = false
		return res
	}
	denied := &link.GetPublicShareByTokenResponse{
		Status: &rpc.Status{Code: rpc.Code_CODE_PERMISSION_DENIED, Message: "wrong password"},
	}

	// a share that is protected with `password`; `signature` is a valid signature for it
	protectShare := func(token string) {
		gw.On("GetPublicShareByToken", mock.Anything, hasPassword(token)).Return(granted(token), nil)
		gw.On("GetPublicShareByToken", mock.Anything, hasSignature(token)).Return(granted(token), nil)
		gw.On("GetPublicShareByToken", mock.Anything, hasToken(token)).Return(denied, nil)
	}
	// a share without a password: whatever the request sends, nothing is checked
	openShare := func(token string) {
		gw.On("GetPublicShareByToken", mock.Anything, hasToken(token)).Return(open(token), nil)
	}

	// a share that is protected with `password`, and whose password checks
	// don't finish before release is called. checking is the number of
	// passwords that were handed to the share provider.
	protectSlowShare := func(token string) (checking *atomic.Int32, release func()) {
		checking = &atomic.Int32{}
		gate := make(chan struct{})
		release = sync.OnceFunc(func() { close(gate) })
		DeferCleanup(release)

		wait := func(args mock.Arguments) {
			if args.Get(1).(*link.GetPublicShareByTokenRequest).GetAuthentication().GetPassword() != "" {
				checking.Add(1)
				<-gate
			}
		}
		gw.On("GetPublicShareByToken", mock.Anything, hasPassword(token)).Run(wait).Return(granted(token), nil)
		gw.On("GetPublicShareByToken", mock.Anything, hasToken(token)).Run(wait).Return(denied, nil)
		return checking, release
	}

	// authenticateAsync authenticates in the background, and sends the error to results.
	authenticateAsync := func(results chan<- error, token, secret string) {
		go func() {
			_, _, err := m.Authenticate(ctx, token, secret)
			results <- err
		}()
	}
	// collect waits for n results, and counts them by their kind.
	collect := func(results <-chan error, n int) (succeeded, invalid, tooMany int) {
		GinkgoHelper()
		for range n {
			var err error
			Eventually(results).Should(Receive(&err))
			switch err.(type) {
			case nil:
				succeeded++
			case errtypes.InvalidCredentials:
				invalid++
			case errtypes.TooManyRequests:
				tooMany++
			default:
				Fail(fmt.Sprintf("unexpected error: %v", err))
			}
		}
		return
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

	It("blocks a blocked share for everyone, also with the right password or a valid signature", func() {
		expectSuccess(ctx, token, "password|"+password)
		expectSuccess(ctx, token, "signature|"+signature+"|2030-01-01T00:00:00Z")
		for i := 0; i <= maxAttempts; i++ {
			_, _, _ = m.Authenticate(ctx, token, "password|wrong")
		}

		expectTooManyRequests(ctx, token, "password|"+password)
		expectTooManyRequests(ctx, token, "password|")
		expectTooManyRequests(ctx, token, "signature|invalid|2030-01-01T00:00:00Z")
		expectTooManyRequests(ctx, token, "signature|"+signature+"|2030-01-01T00:00:00Z")
	})

	It("does not look a blocked share up for a request with a password", func() {
		for i := 0; i <= maxAttempts; i++ {
			_, _, _ = m.Authenticate(ctx, token, "password|wrong")
		}
		lookups := len(gw.Calls)

		expectTooManyRequests(ctx, token, "password|"+password)
		expectTooManyRequests(ctx, token, "password|wrong")
		Expect(gw.Calls).To(HaveLen(lookups))
	})

	It("makes a blocked share accessible without a password once its password was removed", func() {
		// for the auth manager, a password that was removed looks like this:
		// the wrong passwords were denied, and now the share is returned
		// without any check
		changed := unique("sharetoken")
		gw.On("GetPublicShareByToken", mock.Anything, anyPassword(changed)).Return(denied, nil)
		openShare(changed)
		for i := 0; i <= maxAttempts; i++ {
			_, _, _ = m.Authenticate(ctx, changed, "password|wrong")
		}
		expectTooManyRequests(ctx, changed, "password|wrong")

		expectSuccess(ctx, changed, "password|")
		expectSuccess(ctx, changed, "signature||")
	})

	Describe("with a store that can be watched", func() {
		var (
			attempts *countingStore
			free     string
		)

		BeforeEach(func() {
			addr := unique("publicshares-test-gateway")
			gw = mockGateway(addr)
			attempts = &countingStore{Store: microstore.NewMemoryStore()}
			m = publicshares.NewWithStore(addr, attempts, time.Hour, maxAttempts)
			protectShare(token)
			free = unique("sharetoken")
			openShare(free)
		})

		DescribeTable("does not use the store for a share without a password",
			func(secret string) {
				expectSuccess(ctx, free, secret)
				Expect(attempts.reads.Load()).To(BeZero())
			},
			Entry("no password", "password|"),
			Entry("an empty signature", "signature||"),
			Entry("no credentials at all", ""),
		)

		DescribeTable("keeps a share without a password accessible when the store fails",
			func(secret string) {
				attempts.broken.Store(true)
				expectSuccess(ctx, free, secret)
			},
			Entry("no password", "password|"),
			Entry("an empty signature", "signature||"),
			Entry("no credentials at all", ""),
		)

		// a known limit: whether a share has a password is only known after
		// the lookup, and the check of a password has to be reserved before it
		It("uses the store when a password is sent, also for a share without a password", func() {
			expectSuccess(ctx, free, "password|unneeded")
			Expect(attempts.reads.Load()).To(BeEquivalentTo(1))

			attempts.broken.Store(true)
			expectTooManyRequests(ctx, free, "password|unneeded")
		})

		It("does not use the store for a share that doesn't exist, without a password", func() {
			missing := unique("missing")
			gw.On("GetPublicShareByToken", mock.Anything, hasToken(missing)).Return(&link.GetPublicShareByTokenResponse{
				Status: &rpc.Status{Code: rpc.Code_CODE_NOT_FOUND, Message: "not found"},
			}, nil)

			_, _, err := m.Authenticate(ctx, missing, "password|")
			Expect(err).To(BeAssignableToTypeOf(errtypes.NotFound("")))
			Expect(attempts.reads.Load()).To(BeZero())
		})

		It("keeps the limit when the wrong passwords can't be stored", func() {
			attempts.readOnly.Store(true)

			// a wrong password that can't be counted in the store is answered like a blocked share
			for i := 0; i <= maxAttempts; i++ {
				expectTooManyRequests(ctx, token, "password|wrong")
			}
			lookups := len(gw.Calls)

			expectTooManyRequests(ctx, token, "password|"+password)
			Expect(gw.Calls).To(HaveLen(lookups), "the right password is not checked anymore")
			expectTooManyRequests(ctx, token, "password|")
		})

		It("accepts the right password while the wrong ones can't be stored, until the share is blocked", func() {
			attempts.readOnly.Store(true)

			for i := 0; i < maxAttempts; i++ {
				expectTooManyRequests(ctx, token, "password|wrong")
				expectSuccess(ctx, token, "password|"+password)
			}

			expectTooManyRequests(ctx, token, "password|wrong")
			expectTooManyRequests(ctx, token, "password|"+password)
		})

		DescribeTable("blocks a share with a password when the store fails",
			func(secret string) {
				attempts.broken.Store(true)
				expectTooManyRequests(ctx, token, secret)
			},
			Entry("the right password", "password|"+password),
			Entry("a wrong password", "password|wrong"),
			Entry("no password", "password|"),
			Entry("a valid signature", "signature|"+signature+"|2030-01-01T00:00:00Z"),
			Entry("an invalid signature", "signature|invalid|2030-01-01T00:00:00Z"),
		)
	})

	// the noop store accepts every write and keeps nothing: a failed attempt
	// is never found in it, so it is counted in memory, like one that
	// couldn't be written
	Describe("with a store that keeps nothing", func() {
		var addr string

		BeforeEach(func() {
			addr = unique("publicshares-test-gateway")
			gw = mockGateway(addr)
			m = publicshares.NewWithStore(addr, microstore.NewNoopStore(), time.Hour, maxAttempts)
			protectShare(token)
		})

		It("answers a wrong password like a blocked share, and accepts the right one until the share is blocked", func() {
			for i := 0; i < maxAttempts; i++ {
				expectTooManyRequests(ctx, token, "password|wrong")
				expectSuccess(ctx, token, "password|"+password)
			}
		})

		It("blocks the share once there were too many wrong passwords", func() {
			for i := 0; i <= maxAttempts; i++ {
				expectTooManyRequests(ctx, token, "password|wrong")
			}
			lookups := len(gw.Calls)

			expectTooManyRequests(ctx, token, "password|"+password)
			expectTooManyRequests(ctx, token, "password|wrong")
			Expect(gw.Calls).To(HaveLen(lookups), "the passwords are not checked anymore")
			expectTooManyRequests(ctx, token, "password|")
		})

		It("counts in every instance on its own, and not across a restart", func() {
			for i := 0; i <= maxAttempts; i++ {
				expectTooManyRequests(ctx, token, "password|wrong")
			}
			expectTooManyRequests(ctx, token, "password|"+password)

			// another instance, or this one after a restart
			m = publicshares.NewWithStore(addr, microstore.NewNoopStore(), time.Hour, maxAttempts)
			expectSuccess(ctx, token, "password|"+password)
		})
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

	// a caller can't ask for a wrong password not to be counted
	It("counts wrong passwords whatever metadata the request has", func() {
		marked := metadata.NewIncomingContext(ctx, metadata.Pairs("autoprop-bfp-skip", token))
		for i := 0; i < maxAttempts; i++ {
			expectInvalidCredentials(marked, token, "password|wrong")
		}
		expectTooManyRequests(marked, token, "password|wrong")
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

	Describe("with requests in parallel", func() {
		var (
			checking *atomic.Int32
			release  func()
			results  chan error
		)

		BeforeEach(func() {
			token = unique("sharetoken")
			checking, release = protectSlowShare(token)
			results = make(chan error, 100)
		})

		It("checks no more passwords than the limit allows", func() {
			const guesses = 20
			for range guesses {
				authenticateAsync(results, token, "password|wrong")
			}

			// the last allowed guess is the one that blocks the share
			Eventually(checking.Load).Should(BeEquivalentTo(maxAttempts + 1))
			Consistently(checking.Load, "200ms").Should(BeEquivalentTo(maxAttempts+1), "further guesses must wait")
			release()

			succeeded, invalid, tooMany := collect(results, guesses)
			Expect(succeeded).To(BeZero())
			Expect(invalid).To(Equal(maxAttempts))
			Expect(tooMany).To(Equal(guesses - maxAttempts))
			Expect(checking.Load()).To(BeEquivalentTo(maxAttempts+1), "the guesses that waited are rejected without a check")
		})

		It("does not check the right password while the guesses before it can still block the share", func() {
			for range maxAttempts + 1 {
				authenticateAsync(results, token, "password|wrong")
			}
			Eventually(checking.Load).Should(BeEquivalentTo(maxAttempts + 1))

			authenticateAsync(results, token, "password|"+password)
			Consistently(checking.Load, "200ms").Should(BeEquivalentTo(maxAttempts+1), "the right password must wait")
			release()

			succeeded, invalid, tooMany := collect(results, maxAttempts+2)
			Expect(succeeded).To(BeZero())
			Expect(invalid).To(Equal(maxAttempts))
			Expect(tooMany).To(Equal(2))
		})

		It("checks right passwords in parallel", func() {
			for range maxAttempts + 1 {
				authenticateAsync(results, token, "password|"+password)
			}

			Eventually(checking.Load).Should(BeEquivalentTo(maxAttempts+1), "they must not wait for each other")
			release()

			succeeded, _, _ := collect(results, maxAttempts+1)
			Expect(succeeded).To(Equal(maxAttempts + 1))
		})

		It("lets the waiting passwords through when the ones before them were right", func() {
			const requests = 3 * (maxAttempts + 1)
			for range requests {
				authenticateAsync(results, token, "password|"+password)
			}
			Eventually(checking.Load).Should(BeEquivalentTo(maxAttempts + 1))
			release()

			succeeded, _, _ := collect(results, requests)
			Expect(succeeded).To(Equal(requests))
		})

		It("does not make requests without a password wait", func() {
			for range maxAttempts + 1 {
				authenticateAsync(results, token, "password|wrong")
			}
			Eventually(checking.Load).Should(BeEquivalentTo(maxAttempts + 1))

			expectInvalidCredentials(ctx, token, "password|")
			expectInvalidCredentials(ctx, token, "signature|invalid|2030-01-01T00:00:00Z")
		})

		It("does not make other shares wait", func() {
			for range maxAttempts + 1 {
				authenticateAsync(results, token, "password|wrong")
			}
			Eventually(checking.Load).Should(BeEquivalentTo(maxAttempts + 1))

			other := unique("sharetoken")
			protectShare(other)
			expectSuccess(ctx, other, "password|"+password)
		})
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
