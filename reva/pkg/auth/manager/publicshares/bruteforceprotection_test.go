// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package publicshares

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/rs/zerolog"
	microstore "go-micro.dev/v4/store"

	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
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

// hookedStore is a working store whose calls can be counted, made to fail, or
// interleaved with what another instance does at the same time.
type hookedStore struct {
	microstore.Store
	reads, writes, deletes int

	// failRead and failWrite say whether the n-th read or write fails, counted from 1
	failRead  func(n int) bool
	failWrite func(n int) bool
	// loseWrites makes every write succeed without storing anything, as if
	// another instance overwrote it right away
	loseWrites bool
	// afterRead and afterWrite run after the n-th read has fetched its
	// result, and after the n-th write has stored its record
	afterRead  func(n int)
	afterWrite func(n int)
}

func (s *hookedStore) Read(key string, opts ...microstore.ReadOption) ([]*microstore.Record, error) {
	s.reads++
	if s.failRead != nil && s.failRead(s.reads) {
		return nil, errBroken
	}
	records, err := s.Store.Read(key, opts...)
	if s.afterRead != nil {
		s.afterRead(s.reads)
	}
	return records, err
}

func (s *hookedStore) Write(r *microstore.Record, opts ...microstore.WriteOption) error {
	s.writes++
	if s.failWrite != nil && s.failWrite(s.writes) {
		return errBroken
	}
	if s.loseWrites {
		return nil
	}
	err := s.Store.Write(r, opts...)
	if s.afterWrite != nil {
		s.afterWrite(s.writes)
	}
	return err
}

func (s *hookedStore) Delete(key string, opts ...microstore.DeleteOption) error {
	s.deletes++
	return s.Store.Delete(key, opts...)
}

// leakyStore is a store whose errors name the key, as the errors of real
// stores do. Its writes always fail, and its reads if failReads is set.
type leakyStore struct {
	microstore.Store
	failReads bool
}

func (s *leakyStore) Read(key string, opts ...microstore.ReadOption) ([]*microstore.Record, error) {
	if s.failReads {
		return nil, fmt.Errorf("failed to read the key '%s'", key)
	}
	return s.Store.Read(key, opts...)
}

func (s *leakyStore) Write(r *microstore.Record, _ ...microstore.WriteOption) error {
	return fmt.Errorf("failed to store data for the key '%s'", r.Key)
}

// stuckStore is a working store whose first read doesn't return before
// release is called, like a store that answers slowly.
type stuckStore struct {
	microstore.Store
	first   atomic.Bool
	reading chan struct{} // closed when the first read has started
	release func()
	gate    chan struct{}
}

func newStuckStore(s microstore.Store) *stuckStore {
	stuck := &stuckStore{Store: s, reading: make(chan struct{}), gate: make(chan struct{})}
	stuck.release = sync.OnceFunc(func() { close(stuck.gate) })
	return stuck
}

func (s *stuckStore) Read(key string, opts ...microstore.ReadOption) ([]*microstore.Record, error) {
	if s.first.CompareAndSwap(false, true) {
		close(s.reading)
		<-s.gate
	}
	return s.Store.Read(key, opts...)
}

// keyOf returns the key under which the attempts of a share are stored: a
// hash of the token, since the token itself gives access to the share.
func keyOf(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// readableFormsOf returns the token, and the common encodings that it could
// be read back from.
func readableFormsOf(token string) []string {
	raw := []byte(token)
	return []string{
		token,
		hex.EncodeToString(raw),
		base64.StdEncoding.EncodeToString(raw),
		base64.RawURLEncoding.EncodeToString(raw),
		base32.StdEncoding.EncodeToString(raw),
		base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw),
	}
}

// logged returns a context whose logger writes to the returned buffer.
func logged(ctx context.Context) (context.Context, *bytes.Buffer) {
	buf := &bytes.Buffer{}
	logger := zerolog.New(buf)
	return appctx.WithLogger(ctx, &logger), buf
}

// storedAttempts returns the ages of the attempts in the store, in minutes.
func storedAttempts(s microstore.Store, token string) []int {
	GinkgoHelper()
	records, err := s.Read(keyOf(token))
	if errors.Is(err, microstore.ErrNotFound) {
		return nil
	}
	Expect(err).ToNot(HaveOccurred())
	var list []*attemptData
	Expect(json.Unmarshal(records[0].Value, &list)).To(Succeed())
	ages := make([]int, 0, len(list))
	for _, a := range list {
		ages = append(ages, int(time.Since(time.Unix(a.Timestamp, 0)).Round(time.Minute).Minutes()))
	}
	return ages
}

// seedAttempts stores failed attempts that happened the given durations ago, oldest first.
func seedAttempts(s microstore.Store, token string, ages ...time.Duration) {
	list := make([]*attemptData, 0, len(ages))
	for i, age := range ages {
		list = append(list, &attemptData{ID: strconv.Itoa(i + 1), Timestamp: time.Now().Add(-age).Unix()})
	}
	value, err := json.Marshal(list)
	Expect(err).ToNot(HaveOccurred())
	Expect(s.Write(&microstore.Record{Key: keyOf(token), Value: value})).To(Succeed())
}

// keepInMemory gives the share failed attempts that happened the given
// durations ago and were never stored, as if the store could not be written
// back then. Nothing uses the share afterwards.
func keepInMemory(bfp *BruteForceProtection, token string, ages ...time.Duration) {
	list := make([]*attemptData, 0, len(ages))
	for i, age := range ages {
		list = append(list, &attemptData{ID: token + strconv.Itoa(i+1), Timestamp: time.Now().Add(-age).Unix()})
	}

	bfp.mutex.Lock()
	defer bfp.mutex.Unlock()
	bfp.checks[keyOf(token)] = &passwordChecks{changed: make(chan struct{}), unstored: list}
}

// inMemory returns the state that is kept in memory for the share, or nil.
func inMemory(bfp *BruteForceProtection, token string) *passwordChecks {
	bfp.mutex.Lock()
	defer bfp.mutex.Unlock()
	return bfp.checks[keyOf(token)]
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
		})

		It("does not change the store when it only checks whether the share is accessible", func() {
			hooked := &hookedStore{Store: store}
			bfp := NewBruteForceProtection(hooked, time.Hour, 2)
			seedAttempts(store, token, 3*time.Hour, 2*time.Hour, 10*time.Minute)

			Expect(bfp.Verify(ctx, token)).To(BeTrue())

			Expect(hooked.writes).To(BeZero())
			Expect(hooked.deletes).To(BeZero())
		})

		It("does not drop an attempt that another instance registers during the check", func() {
			hooked := &hookedStore{Store: store}
			bfp := NewBruteForceProtection(hooked, time.Hour, 2)
			seedAttempts(store, token, 2*time.Hour, 20*time.Minute)
			hooked.afterRead = func(n int) {
				if n == 1 {
					seedAttempts(store, token, 2*time.Hour, 20*time.Minute, 0)
				}
			}

			Expect(bfp.Verify(ctx, token)).To(BeTrue())

			Expect(storedAttempts(store, token)).To(ContainElements(20, 0))
		})

		It("removes the outdated attempts when a new one is registered", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 5)
			seedAttempts(store, token, 3*time.Hour, 2*time.Hour, 20*time.Minute)

			_, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).ToNot(HaveOccurred())

			Expect(storedAttempts(store, token)).To(Equal([]int{20, 0}))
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

	Describe("reserving password checks", func() {
		It("lets as many checks run as can fail before the share is blocked", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 3)
			seedAttempts(store, token, time.Minute)

			for i := 0; i < 3; i++ {
				_, err := bfp.Reserve(ctx, token)
				Expect(err).ToNot(HaveOccurred())
			}

			short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()
			_, err := bfp.Reserve(short, token)
			Expect(err).To(MatchError(context.DeadlineExceeded))
		})

		It("lets a waiting check through once another one has finished", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 1)
			done, err := bfp.Reserve(ctx, token)
			Expect(err).ToNot(HaveOccurred())
			_, err = bfp.Reserve(ctx, token)
			Expect(err).ToNot(HaveOccurred())

			reserved := make(chan error)
			go func() {
				_, err := bfp.Reserve(ctx, token)
				reserved <- err
			}()
			Consistently(reserved, "100ms").ShouldNot(Receive())

			done()
			done() // calling it twice must not free a second check
			Eventually(reserved).Should(Receive(BeNil()))

			short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()
			_, err = bfp.Reserve(short, token)
			Expect(err).To(MatchError(context.DeadlineExceeded))
		})

		It("rejects a waiting check once the share is blocked", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 1)
			first, _ := bfp.Reserve(ctx, token)
			second, _ := bfp.Reserve(ctx, token)

			reserved := make(chan error)
			go func() {
				_, err := bfp.Reserve(ctx, token)
				reserved <- err
			}()
			Consistently(reserved, "100ms").ShouldNot(Receive())

			for _, done := range []func(){first, second} {
				_, err := bfp.AddAttemptAndCheckAllow(ctx, token)
				Expect(err).ToNot(HaveOccurred())
				done()
			}
			Eventually(reserved).Should(Receive(BeAssignableToTypeOf(errtypes.TooManyRequests(""))))
		})

		It("rejects the check for a blocked share", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 2)
			seedAttempts(store, token, 3*time.Minute, 2*time.Minute, time.Minute)

			_, err := bfp.Reserve(ctx, token)
			Expect(err).To(BeAssignableToTypeOf(errtypes.TooManyRequests("")))
		})

		It("keeps nothing in memory for a share without checks", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 1)
			cancelled, cancel := context.WithCancel(ctx)
			defer cancel()

			for i := 0; i < 50; i++ {
				share := token + strconv.Itoa(i)
				first, err := bfp.Reserve(ctx, share)
				Expect(err).ToNot(HaveOccurred())
				second, err := bfp.Reserve(ctx, share)
				Expect(err).ToNot(HaveOccurred())

				waiting := make(chan error)
				go func() {
					// most of them get their turn, the last one gives up
					third, err := bfp.Reserve(cancelled, share)
					if err == nil {
						third()
					}
					waiting <- err
				}()
				if i == 49 {
					Consistently(waiting, "50ms").ShouldNot(Receive())
					cancel()
				}
				first()
				second()
				Eventually(waiting).Should(Receive())
			}

			seedAttempts(store, token, 3*time.Minute, 2*time.Minute, time.Minute)
			_, _ = bfp.Reserve(ctx, token)

			bfp.mutex.Lock()
			defer bfp.mutex.Unlock()
			Expect(bfp.checks).To(BeEmpty())
		})
	})

	Describe("while a read from the store hangs", func() {
		const other = "othertoken"

		var (
			stuck *stuckStore
			bfp   *BruteForceProtection
		)

		BeforeEach(func() {
			stuck = newStuckStore(store)
			bfp = NewBruteForceProtection(stuck, time.Hour, 3)

			// the password check of a share that waits for the store
			ctx, bfp := ctx, bfp
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				if done, err := bfp.Reserve(ctx, token); err == nil {
					done()
				}
			}()
			Eventually(stuck.reading).Should(BeClosed())
			DeferCleanup(func() {
				stuck.release()
				Eventually(finished).Should(BeClosed())
			})
		})

		It("does not make the check whether a share is accessible wait", func() {
			ctx, bfp := ctx, bfp // the goroutines may outlive the test when it fails
			verified := make(chan bool, 2)
			go func() { verified <- bfp.Verify(ctx, other) }()
			go func() { verified <- bfp.Verify(ctx, token) }()

			Eventually(verified).Should(Receive(BeTrue()))
			Eventually(verified).Should(Receive(BeTrue()))
		})

		It("does not make the password checks of other shares wait", func() {
			ctx, bfp := ctx, bfp // the goroutine may outlive the test when it fails
			checked := make(chan error, 1)
			go func() {
				done, err := bfp.Reserve(ctx, other)
				if err != nil {
					checked <- err
					return
				}
				defer done()
				_, err = bfp.AddAttemptAndCheckAllow(ctx, other)
				checked <- err
			}()

			Eventually(checked).Should(Receive(BeNil()))
		})
	})

	Describe("keeping the token secret", func() {
		It("stores the attempts under a hash of the token", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 3)

			_, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).ToNot(HaveOccurred())

			keys, err := store.List()
			Expect(err).ToNot(HaveOccurred())
			Expect(keys).To(ConsistOf(keyOf(token)))
		})

		It("logs the key of the share instead of its token when the share gets blocked", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 1)
			ctx, log := logged(ctx)

			_, _ = bfp.AddAttemptAndCheckAllow(ctx, token)
			allowed, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).ToNot(HaveOccurred())
			Expect(allowed).To(BeFalse())

			Expect(log.String()).To(ContainSubstring("the public share is blocked"))
			Expect(log.String()).To(ContainSubstring(`"share_key":"` + keyOf(token) + `"`))
			Expect(log.String()).ToNot(ContainSubstring(token))
		})

		It("logs the key of the share instead of its token when the attempts can't be read", func() {
			bfp := NewBruteForceProtection(&leakyStore{Store: store, failReads: true}, time.Hour, 3)
			ctx, log := logged(ctx)

			Expect(bfp.Verify(ctx, token)).To(BeFalse())
			_, err := bfp.Reserve(ctx, token)
			Expect(err).To(HaveOccurred())
			_, err = bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).To(HaveOccurred())

			Expect(log.String()).To(ContainSubstring("could not read the failed attempts"))
			Expect(log.String()).To(ContainSubstring(`"share_key":"` + keyOf(token) + `"`))
			Expect(log.String()).ToNot(ContainSubstring(token))
		})

		It("logs the key of the share instead of its token when an attempt can't be stored", func() {
			bfp := NewBruteForceProtection(&leakyStore{Store: store}, time.Hour, 3)
			ctx, log := logged(ctx)

			_, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).To(HaveOccurred())

			Expect(log.String()).To(ContainSubstring("could not store a failed attempt"))
			Expect(log.String()).To(ContainSubstring(`"share_key":"` + keyOf(token) + `"`))
			Expect(log.String()).ToNot(ContainSubstring(token))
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
				for i := 0; i < 10; i++ {
					done, err := bfp.Reserve(ctx, token)
					Expect(err).ToNot(HaveOccurred())
					done()
				}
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
			_, err := bfp.Reserve(ctx, token)
			Expect(err).To(BeAssignableToTypeOf(errtypes.TooManyRequests("")))

			allowed, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).To(MatchError(errBroken))
			Expect(allowed).To(BeFalse())
		})

		It("blocks the share when the attempt can't be stored", func() {
			hooked := &hookedStore{Store: store, failWrite: func(int) bool { return true }}
			bfp := NewBruteForceProtection(hooked, time.Hour, 5)

			allowed, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).To(MatchError(errBroken))
			Expect(allowed).To(BeFalse())
			Expect(hooked.writes).To(Equal(1), "a failed write is not repeated")
		})

		It("blocks the share when the attempt was stored, but can't be read back", func() {
			hooked := &hookedStore{Store: store, failRead: func(n int) bool { return n == 2 }}
			bfp := NewBruteForceProtection(hooked, time.Hour, 5)

			allowed, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).To(MatchError(errBroken))
			Expect(allowed).To(BeFalse())
			Expect(storedAttempts(store, token)).To(HaveLen(1), "the attempt still counts")
		})

		It("stores the attempt again when another instance overwrote it", func() {
			hooked := &hookedStore{Store: store}
			bfp := NewBruteForceProtection(hooked, time.Hour, 5)
			hooked.afterWrite = func(n int) {
				if n == 1 {
					seedAttempts(store, token, time.Minute, time.Minute)
				}
			}

			allowed, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).ToNot(HaveOccurred())
			Expect(allowed).To(BeTrue())
			Expect(hooked.writes).To(Equal(2))
			Expect(storedAttempts(store, token)).To(Equal([]int{1, 1, 0}))
		})

		It("blocks the share when the attempt is overwritten again and again", func() {
			hooked := &hookedStore{Store: store, loseWrites: true}
			bfp := NewBruteForceProtection(hooked, time.Hour, 5)

			allowed, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).To(HaveOccurred())
			Expect(allowed).To(BeFalse())
			Expect(hooked.writes).To(Equal(maxWriteRetries))
		})

		It("counts the attempts that can't be stored, so that the limit holds", func() {
			hooked := &hookedStore{Store: store, failWrite: func(int) bool { return true }}
			bfp := NewBruteForceProtection(hooked, time.Hour, 2)

			for i := 0; i < 3; i++ {
				done, err := bfp.Reserve(ctx, token)
				Expect(err).ToNot(HaveOccurred(), "check %d is still within the limit", i+1)
				_, err = bfp.AddAttemptAndCheckAllow(ctx, token)
				Expect(err).To(MatchError(errBroken))
				done()
			}

			_, err := bfp.Reserve(ctx, token)
			Expect(err).To(BeAssignableToTypeOf(errtypes.TooManyRequests("")))
			Expect(bfp.Verify(ctx, token)).To(BeFalse())
			Expect(bfp.Verify(ctx, "othertoken")).To(BeTrue())
		})

		It("counts the attempts that can't be stored together with the stored ones", func() {
			hooked := &hookedStore{Store: store, failWrite: func(int) bool { return true }}
			bfp := NewBruteForceProtection(hooked, time.Hour, 2)
			seedAttempts(store, token, 2*time.Minute, time.Minute)

			Expect(bfp.Verify(ctx, token)).To(BeTrue())
			_, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).To(MatchError(errBroken))

			Expect(bfp.Verify(ctx, token)).To(BeFalse())
		})

		It("does not count an attempt twice that was stored, but couldn't be read back", func() {
			hooked := &hookedStore{Store: store, failRead: func(n int) bool { return n == 2 }}
			bfp := NewBruteForceProtection(hooked, time.Hour, 1)

			_, err := bfp.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).To(MatchError(errBroken))

			Expect(bfp.Verify(ctx, token)).To(BeTrue(), "one attempt is within the limit")
		})

		It("stores the attempts that couldn't be stored once the store works again", func() {
			failing := true
			hooked := &hookedStore{Store: store, failWrite: func(int) bool { return failing }}
			one := NewBruteForceProtection(hooked, time.Hour, 5)
			two := NewBruteForceProtection(store, time.Hour, 5)

			for i := 0; i < 2; i++ {
				_, err := one.AddAttemptAndCheckAllow(ctx, token)
				Expect(err).To(MatchError(errBroken))
			}
			Expect(storedAttempts(store, token)).To(BeEmpty())

			failing = false
			allowed, err := one.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).ToNot(HaveOccurred())
			Expect(allowed).To(BeTrue())

			Expect(storedAttempts(store, token)).To(HaveLen(3), "the other instances see them now")
			_, _ = two.AddAttemptAndCheckAllow(ctx, token)
			_, _ = two.AddAttemptAndCheckAllow(ctx, token)
			allowed, err = two.AddAttemptAndCheckAllow(ctx, token)
			Expect(err).ToNot(HaveOccurred())
			Expect(allowed).To(BeFalse())

			one.mutex.Lock()
			defer one.mutex.Unlock()
			Expect(one.checks).To(BeEmpty(), "nothing is kept in memory anymore")
		})

		It("forgets the attempts that couldn't be stored after the time gap", func() {
			hooked := &hookedStore{Store: store, failWrite: func(int) bool { return true }}
			bfp := NewBruteForceProtection(hooked, time.Second, 1)

			for i := 0; i < 2; i++ {
				_, err := bfp.AddAttemptAndCheckAllow(ctx, token)
				Expect(err).To(MatchError(errBroken))
			}
			Expect(bfp.Verify(ctx, token)).To(BeFalse())

			Eventually(func() bool { return bfp.Verify(ctx, token) }, "4s", "100ms").Should(BeTrue())

			bfp.mutex.Lock()
			defer bfp.mutex.Unlock()
			Expect(bfp.checks).To(BeEmpty())
		})

		It("counts the attempts in memory when the store keeps nothing", func() {
			bfp := NewBruteForceProtection(microstore.NewNoopStore(), time.Hour, 2)
			ctx, logs := logged(ctx)

			for i := 0; i < 3; i++ {
				done, err := bfp.Reserve(ctx, token)
				Expect(err).ToNot(HaveOccurred(), "check %d is still within the limit", i+1)
				allowed, err := bfp.AddAttemptAndCheckAllow(ctx, token)
				Expect(err).To(HaveOccurred())
				Expect(allowed).To(BeFalse())
				done()
				Expect(inMemory(bfp, token).unstored).To(HaveLen(i + 1))
			}
			Expect(logs.String()).To(ContainSubstring("could not store a failed attempt for a public share"))
			Expect(logs.String()).ToNot(ContainSubstring("the public share is blocked"), "the warning is only logged for a stored attempt")
			Expect(logs.String()).To(ContainSubstring(`"share_key":"` + keyOf(token) + `"`))
			for _, readable := range readableFormsOf(token) {
				Expect(logs.String()).ToNot(ContainSubstring(readable))
			}

			_, err := bfp.Reserve(ctx, token)
			Expect(err).To(BeAssignableToTypeOf(errtypes.TooManyRequests("")))
			Expect(bfp.Verify(ctx, token)).To(BeFalse())
			Expect(bfp.Verify(ctx, "othertoken")).To(BeTrue())
		})

		It("forgets the attempts after the time gap when the store keeps nothing", func() {
			bfp := NewBruteForceProtection(microstore.NewNoopStore(), time.Second, 1)

			for i := 0; i < 2; i++ {
				_, err := bfp.AddAttemptAndCheckAllow(ctx, token)
				Expect(err).To(HaveOccurred())
			}
			Expect(bfp.Verify(ctx, token)).To(BeFalse())

			Eventually(func() bool { return bfp.Verify(ctx, token) }, "4s", "100ms").Should(BeTrue())

			bfp.mutex.Lock()
			defer bfp.mutex.Unlock()
			Expect(bfp.checks).To(BeEmpty())
		})

		It("blocks the share when the stored data can't be read", func() {
			bfp := NewBruteForceProtection(store, time.Hour, 5)
			Expect(store.Write(&microstore.Record{Key: keyOf(token), Value: []byte("not json")})).To(Succeed())

			Expect(bfp.Verify(ctx, token)).To(BeFalse())
		})
	})

	Describe("while the store can't be written", func() {
		const (
			unused = "unusedtoken"
			other  = "othertoken"
		)

		var hooked *hookedStore

		BeforeEach(func() {
			hooked = &hookedStore{Store: store, failWrite: func(int) bool { return true }}
		})

		It("drops the outdated attempts of a share that is not used again", func() {
			bfp := NewBruteForceProtection(hooked, time.Second, 5)

			_, err := bfp.AddAttemptAndCheckAllow(ctx, unused)
			Expect(err).To(MatchError(errBroken))
			Expect(inMemory(bfp, unused)).ToNot(BeNil())

			// only another share gets requests from now on
			Eventually(func() *passwordChecks {
				_, _ = bfp.AddAttemptAndCheckAllow(ctx, other)
				return inMemory(bfp, unused)
			}, "5s", "250ms").Should(BeNil())
		})

		It("keeps counting the recent attempts when it drops the outdated ones", func() {
			bfp := NewBruteForceProtection(hooked, time.Hour, 1)
			keepInMemory(bfp, unused, 3*time.Hour, 2*time.Hour)
			keepInMemory(bfp, token, time.Minute, time.Minute)

			_, err := bfp.AddAttemptAndCheckAllow(ctx, other)
			Expect(err).To(MatchError(errBroken))

			Expect(inMemory(bfp, unused)).To(BeNil())
			Expect(inMemory(bfp, token).unstored).To(HaveLen(2))
			Expect(bfp.Verify(ctx, token)).To(BeFalse(), "the share is still blocked")
			Expect(inMemory(bfp, other).unstored).To(HaveLen(1))
		})

		It("keeps the state of a share whose password is being checked", func() {
			bfp := NewBruteForceProtection(hooked, time.Hour, 1)
			first, err := bfp.Reserve(ctx, token)
			Expect(err).ToNot(HaveOccurred())
			defer first()
			second, err := bfp.Reserve(ctx, token)
			Expect(err).ToNot(HaveOccurred())
			defer second()
			checking := inMemory(bfp, token)
			keepInMemory(bfp, unused, 2*time.Hour)

			_, err = bfp.AddAttemptAndCheckAllow(ctx, other)
			Expect(err).To(MatchError(errBroken))

			Expect(inMemory(bfp, unused)).To(BeNil())
			Expect(inMemory(bfp, token)).To(BeIdenticalTo(checking))
			// a third check still has to wait for the two that are running
			waiting, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			defer cancel()
			_, err = bfp.Reserve(waiting, token)
			Expect(err).To(MatchError(context.DeadlineExceeded))
		})

		It("does not go through all shares again within the time gap", func() {
			bfp := NewBruteForceProtection(hooked, time.Hour, 5)
			keepInMemory(bfp, unused, 2*time.Hour)
			_, err := bfp.AddAttemptAndCheckAllow(ctx, other)
			Expect(err).To(MatchError(errBroken))
			Expect(inMemory(bfp, unused)).To(BeNil())

			keepInMemory(bfp, unused, 2*time.Hour)
			_, err = bfp.AddAttemptAndCheckAllow(ctx, other)
			Expect(err).To(MatchError(errBroken))

			Expect(inMemory(bfp, unused)).ToNot(BeNil())
		})
	})
})
