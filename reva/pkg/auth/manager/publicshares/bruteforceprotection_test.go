// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package publicshares

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	microstore "go-micro.dev/v4/store"
	"google.golang.org/grpc/metadata"
)

// brokenStore fails every read and write, like a store that can't be reached.
type brokenStore struct {
	microstore.Store
	reads int
}

var errBroken = errors.New("store unavailable")

func (s *brokenStore) Read(string, ...microstore.ReadOption) ([]*microstore.Record, error) {
	s.reads++
	return nil, errBroken
}
func (s *brokenStore) Write(*microstore.Record, ...microstore.WriteOption) error { return errBroken }
func (s *brokenStore) Delete(string, ...microstore.DeleteOption) error           { return errBroken }

// seedAttempts stores failed attempts that happened the given durations ago, oldest first.
func seedAttempts(s microstore.Store, token string, ages ...time.Duration) {
	list := make([]*attemptData, 0, len(ages))
	for i, age := range ages {
		list = append(list, &attemptData{ID: i + 1, Timestamp: time.Now().Add(-age).Unix()})
	}
	value, err := json.Marshal(list)
	Expect(err).ToNot(HaveOccurred())
	Expect(s.Write(&microstore.Record{Key: token, Value: value})).To(Succeed())
}

// asIncoming turns the metadata a client would send into the metadata a server receives.
func asIncoming(ctx context.Context) context.Context {
	md, _ := metadata.FromOutgoingContext(ctx)
	return metadata.NewIncomingContext(context.Background(), md)
}

var _ = Describe("BruteForceProtection", func() {
	const token = "sharetoken"

	var (
		ctx   context.Context
		store microstore.Store
	)

	BeforeEach(func() {
		ctx = context.Background()
		store = microstore.NewMemoryStore()
	})

	Describe("counting failed attempts", func() {
		It("allows access until the maximum number of attempts is exceeded", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 3)

			Expect(bfp.Verify(ctx, token)).To(BeTrue())
			for i := 1; i <= 3; i++ {
				allowed, err := bfp.AddAttemptAndCheckAllow(ctx, token)
				Expect(err).ToNot(HaveOccurred())
				Expect(allowed).To(BeTrue(), "attempt %d is still within the limit", i)
				Expect(bfp.Verify(ctx, token)).To(BeTrue())
			}

			allowed, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).ToNot(HaveOccurred())
			Expect(allowed).To(BeFalse())
			Expect(bfp.Verify(ctx, token)).To(BeFalse())
		})

		It("counts every share on its own", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 1)

			_, _ = bfp.AddAttemptAndCheckAllow(ctx, token)
			allowed, _ := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(allowed).To(BeFalse())

			Expect(bfp.Verify(ctx, "othertoken")).To(BeTrue())
			allowed, err := bfp.AddAttemptAndCheckAllow(ctx, "othertoken")
			Expect(err).ToNot(HaveOccurred())
			Expect(allowed).To(BeTrue())
		})

		It("counts the attempts of all instances that share a store", func() {
			one := NewBruteForceProtection(store, time.Hour, 2)
			two := NewBruteForceProtection(store, time.Hour, 2)

			_, _ = one.AddAttemptAndCheckAllow(ctx, token)
			_, _ = two.AddAttemptAndCheckAllow(ctx, token)
			allowed, err := one.AddAttemptAndCheckAllow(ctx, token)

			Expect(err).ToNot(HaveOccurred())
			Expect(allowed).To(BeFalse())
			Expect(two.Verify(ctx, token)).To(BeFalse())
		})

		It("does not lose attempts that are registered in parallel", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 20)

			var wg sync.WaitGroup
			for i := 0; i < 20; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					defer GinkgoRecover()
					_, err := bfp.AddAttemptAndCheckAllow(ctx, token)
					Expect(err).ToNot(HaveOccurred())
				}()
			}
			wg.Wait()

			Expect(bfp.Verify(ctx, token)).To(BeTrue())
			allowed, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).ToNot(HaveOccurred())
			Expect(allowed).To(BeFalse())
		})
	})

	Describe("forgetting old attempts", func() {
		It("unblocks the share once the attempts are older than the time gap", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 2)
			seedAttempts(store, token, 3*time.Hour, 2*time.Hour, 61*time.Minute)

			Expect(bfp.Verify(ctx, token)).To(BeTrue())

			_, err := store.Read(token)
			Expect(err).To(MatchError(microstore.ErrNotFound), "nothing is kept for a share without recent attempts")
		})

		It("keeps the share blocked while enough attempts are within the time gap", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 2)
			seedAttempts(store, token, 2*time.Hour, 50*time.Minute, 10*time.Minute, time.Minute)

			Expect(bfp.Verify(ctx, token)).To(BeFalse())
		})

		It("only counts the attempts within the time gap when a new one is added", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 2)
			seedAttempts(store, token, 3*time.Hour, 2*time.Hour, 10*time.Minute)

			allowed, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).ToNot(HaveOccurred())
			Expect(allowed).To(BeTrue(), "one old attempt within the gap plus the new one")

			allowed, err = bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).ToNot(HaveOccurred())
			Expect(allowed).To(BeFalse())
		})
	})

	Describe("when it is disabled", func() {
		DescribeTable("never blocks and never touches the store",
			func(timeGap time.Duration, maxAttempts int) {
				broken := &brokenStore{}
				bfp := NewBruteForceProtection(broken, timeGap, maxAttempts)

				for i := 0; i < 10; i++ {
					allowed, err := bfp.AddAttemptAndCheckAllow(ctx, token)
					Expect(err).ToNot(HaveOccurred())
					Expect(allowed).To(BeTrue())
				}
				Expect(bfp.Verify(ctx, token)).To(BeTrue())
				Expect(broken.reads).To(BeZero())
			},
			Entry("no time gap", time.Duration(0), 5),
			Entry("no attempts", time.Hour, 0),
			Entry("both zero", time.Duration(0), 0),
			Entry("negative values", -time.Hour, -1),
		)
	})

	Describe("when the store fails", func() {
		It("blocks the share", func() {
			bfp := NewBruteForceProtection(&brokenStore{}, time.Hour, 5)

			Expect(bfp.Verify(ctx, token)).To(BeFalse())

			allowed, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).To(MatchError(errBroken))
			Expect(allowed).To(BeFalse())
		})

		It("blocks the share when the stored data can't be read", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 5)
			Expect(store.Write(&microstore.Record{Key: token, Value: []byte("not json")})).To(Succeed())

			Expect(bfp.Verify(ctx, token)).To(BeFalse())
		})
	})

	Describe("skipping attempts", func() {
		It("is not requested by default", func() {
			Expect(CheckSkipAttempt(ctx, token)).To(BeFalse())
			Expect(CheckSkipAttempt(metadata.NewIncomingContext(ctx, metadata.Pairs("other", token)), token)).To(BeFalse())
		})

		It("is requested for the marked share only", func() {
			incoming := asIncoming(MarkSkipAttemptContext(ctx, token))

			Expect(CheckSkipAttempt(incoming, token)).To(BeTrue())
			Expect(CheckSkipAttempt(incoming, "othertoken")).To(BeFalse())
			Expect(CheckSkipAttempt(incoming, "")).To(BeFalse())
		})

		It("can be requested for several shares", func() {
			incoming := asIncoming(MarkSkipAttemptContext(MarkSkipAttemptContext(ctx, token), "othertoken"))

			Expect(CheckSkipAttempt(incoming, token)).To(BeTrue())
			Expect(CheckSkipAttempt(incoming, "othertoken")).To(BeTrue())
		})

		It("uses a metadata key that the gRPC servers pass on", func() {
			md, _ := metadata.FromOutgoingContext(MarkSkipAttemptContext(ctx, token))

			Expect(md).To(HaveLen(1))
			for key := range md {
				Expect(key).To(HavePrefix("autoprop-"))
			}
		})
	})
})
