package event_test

import (
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	sprovider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/pkg/content"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
	"github.com/opencloud-eu/opencloud/services/search/pkg/service/event"
)

var _ = Describe("SpaceDebouncer", func() {
	var (
		debouncer *event.SpaceDebouncer

		callCount atomic.Int32

		spaceid = &sprovider.StorageSpaceId{
			OpaqueId: "spaceid",
		}
	)

	BeforeEach(func() {
		callCount = atomic.Int32{}
		debouncer = event.NewSpaceDebouncer(50*time.Millisecond, 10*time.Second, 50*time.Millisecond, func(id *sprovider.StorageSpaceId, _ bool) error {
			if id.OpaqueId == "spaceid" {
				callCount.Add(1)
			}
			return nil
		}, log.NewLogger())
	})

	It("debounces", func() {
		debouncer.Debounce(spaceid, nil, nil, false)
		debouncer.Debounce(spaceid, nil, nil, false)
		debouncer.Debounce(spaceid, nil, nil, false)
		Eventually(func() int {
			return int(callCount.Load())
		}, "200ms").Should(Equal(1))
	})

	It("works multiple times", func() {
		debouncer.Debounce(spaceid, nil, nil, false)
		debouncer.Debounce(spaceid, nil, nil, false)
		debouncer.Debounce(spaceid, nil, nil, false)
		time.Sleep(100 * time.Millisecond)

		debouncer.Debounce(spaceid, nil, nil, false)
		debouncer.Debounce(spaceid, nil, nil, false)

		Eventually(func() int {
			return int(callCount.Load())
		}, "200ms").Should(Equal(2))
	})

	It("doesn't trigger twice simultaneously", func() {
		// runs block until released, so the first one is still in progress for
		// as long as the test needs it, however slow the machine is
		release := make(chan struct{})
		debouncer = event.NewSpaceDebouncer(50*time.Millisecond, 5*time.Second, 50*time.Millisecond, func(id *sprovider.StorageSpaceId, _ bool) error {
			if id.OpaqueId == "spaceid" {
				callCount.Add(1)
			}
			<-release
			return nil
		}, log.NewLogger())
		debouncer.Debounce(spaceid, nil, nil, false)
		Eventually(func() int {
			return int(callCount.Load())
		}, "2000ms").Should(Equal(1))

		debouncer.Debounce(spaceid, nil, nil, false)
		// shouldn't trigger as the other run is still in progress
		Consistently(func() int {
			return int(callCount.Load())
		}, "200ms").Should(Equal(1))

		close(release)
		Eventually(func() int {
			return int(callCount.Load())
		}, "2000ms").Should(Equal(2))
	})

	It("fires at the timeout even when continuously debounced", func() {
		debouncer = event.NewSpaceDebouncer(100*time.Millisecond, 250*time.Millisecond, 50*time.Millisecond, func(id *sprovider.StorageSpaceId, _ bool) error {
			if id.OpaqueId == "spaceid" {
				callCount.Add(1)
			}
			return nil
		}, log.NewLogger())

		// Reset the debounce timer every 50ms (shorter than the 100ms debounce
		// duration) but stop before the 250ms timeout fires. Continuing past the
		// timeout would race with the work function's cleanup of pending state:
		// a Debounce call arriving right after the timeout fires would find
		// pending empty and schedule a second workItem, breaking the assertion
		// below that the work function is invoked exactly once.
		debouncer.Debounce(spaceid, nil, nil, false)
		for i := 0; i < 4 && callCount.Load() == 0; i++ {
			time.Sleep(50 * time.Millisecond)
			if callCount.Load() == 0 {
				debouncer.Debounce(spaceid, nil, nil, false)
			}
		}

		// The debounce timer (100ms) was reset roughly every 50ms and should
		// not have fired. The timeout timer (250ms) should fire regardless.
		Eventually(func() int {
			return int(callCount.Load())
		}, "300ms").Should(Equal(1))

		// And it should not fire again
		Consistently(func() int {
			return int(callCount.Load())
		}, "300ms").Should(Equal(1))
	})

	It("runs once when the debounce timer and the timeout are due together", func() {
		debouncer = event.NewSpaceDebouncer(20*time.Millisecond, 20*time.Millisecond, 50*time.Millisecond, func(id *sprovider.StorageSpaceId, _ bool) error {
			if id.OpaqueId == "spaceid" {
				callCount.Add(1)
			}
			return nil
		}, log.NewLogger())

		for i := 0; i < 10; i++ {
			callCount.Store(0)
			debouncer.Debounce(spaceid, nil, nil, false)
			time.Sleep(60 * time.Millisecond)
			Expect(int(callCount.Load())).To(Equal(1), "iteration %d", i)
		}
	})

	It("doesn't run the timeout function if the work function has been called", func() {
		debouncer = event.NewSpaceDebouncer(100*time.Millisecond, 250*time.Millisecond, 50*time.Millisecond, func(id *sprovider.StorageSpaceId, _ bool) error {
			if id.OpaqueId == "spaceid" {
				callCount.Add(1)
			}
			return nil
		}, log.NewLogger())

		// Initial call to start the timers
		debouncer.Debounce(spaceid, nil, nil, false)

		// Wait for the debounce timer to fire
		Eventually(func() int {
			return int(callCount.Load())
		}, "200ms").Should(Equal(1))

		// The timeout function should not be called
		time.Sleep(300 * time.Millisecond)
		Expect(int(callCount.Load())).To(Equal(1))
	})

	It("calls the ack function when the debounce fires", func() {
		var ackCalled atomic.Bool
		ackFunc := func() error {
			ackCalled.Store(true)
			return nil
		}

		debouncer.Debounce(spaceid, ackFunc, nil, false)

		Eventually(func() int {
			return int(callCount.Load())
		}, "200ms").Should(Equal(1))
		Eventually(func() bool {
			return ackCalled.Load()
		}, "200ms").Should(BeTrue())
	})

	It("calls the ack function immediately for subsequent calls", func() {
		var firstAckCalled atomic.Bool
		firstAckFunc := func() error {
			firstAckCalled.Store(true)
			return nil
		}

		var secondAckCalled atomic.Bool
		secondAckFunc := func() error {
			secondAckCalled.Store(true)
			return nil
		}

		// First call, sets up the trigger
		debouncer.Debounce(spaceid, firstAckFunc, nil, false)
		Expect(firstAckCalled.Load()).To(BeFalse())
		Expect(secondAckCalled.Load()).To(BeFalse())

		// Second call, should call its ack immediately
		debouncer.Debounce(spaceid, secondAckFunc, nil, false)
		Eventually(func() bool {
			return secondAckCalled.Load()
		}, "50ms").Should(BeTrue())
		// The first ack is not yet called.
		Expect(firstAckCalled.Load()).To(BeFalse())

		// After the debounce period, the trigger fires, calling the main function and the first ack.
		Eventually(func() int {
			return int(callCount.Load())
		}, "200ms").Should(Equal(1))
		Eventually(func() bool {
			return firstAckCalled.Load()
		}, "200ms").Should(BeTrue())
	})

	Describe("nack", func() {
		var (
			ackCalled  atomic.Bool
			nackCalled atomic.Bool
			nackDelay  atomic.Int64
			ackFunc    = func() error {
				ackCalled.Store(true)
				return nil
			}
			nackFunc = func(delay time.Duration) error {
				nackDelay.Store(int64(delay))
				nackCalled.Store(true)
				return nil
			}
		)

		BeforeEach(func() {
			ackCalled = atomic.Bool{}
			nackCalled = atomic.Bool{}
			nackDelay = atomic.Int64{}
		})

		DescribeTable("acks or nacks the event depending on the result of the run",
			func(result error, expectNack bool) {
				debouncer = event.NewSpaceDebouncer(50*time.Millisecond, 10*time.Second, 30*time.Millisecond, func(_ *sprovider.StorageSpaceId, _ bool) error {
					callCount.Add(1)
					return result
				}, log.NewLogger())

				debouncer.Debounce(spaceid, ackFunc, nackFunc, false)

				Eventually(func() int {
					return int(callCount.Load())
				}, "200ms").Should(Equal(1))
				Eventually(func() bool {
					return ackCalled.Load() || nackCalled.Load()
				}, "200ms").Should(BeTrue())
				Expect(nackCalled.Load()).To(Equal(expectNack))
				Expect(ackCalled.Load()).To(Equal(!expectNack))
				if expectNack {
					Expect(time.Duration(nackDelay.Load())).To(Equal(30 * time.Millisecond))
				}
			},
			Entry("acks when the run succeeds", nil, false),
			Entry("acks when the run fails with another error", errors.New("boom"), false),
			Entry("acks when the run fails because the file is unreachable", fmt.Errorf("%w: connection refused", content.ErrUnreachable), false),
			Entry("nacks when the run fails because tika is unreachable", fmt.Errorf("%w: connection refused", search.ErrTikaUnreachable), true),
		)

		It("acks, not nacks, an event that is coalesced into a pending run", func() {
			debouncer = event.NewSpaceDebouncer(50*time.Millisecond, 10*time.Second, 50*time.Millisecond, func(_ *sprovider.StorageSpaceId, _ bool) error {
				callCount.Add(1)
				return search.ErrTikaUnreachable
			}, log.NewLogger())

			var secondAckCalled, secondNackCalled atomic.Bool
			debouncer.Debounce(spaceid, nil, nil, false)
			debouncer.Debounce(
				spaceid,
				func() error {
					secondAckCalled.Store(true)
					return nil
				},
				func(time.Duration) error {
					secondNackCalled.Store(true)
					return nil
				},
				false,
			)

			Eventually(func() bool {
				return secondAckCalled.Load()
			}, "50ms").Should(BeTrue())
			Eventually(func() int {
				return int(callCount.Load())
			}, "200ms").Should(Equal(1))
			Expect(secondNackCalled.Load()).To(BeFalse())
		})
	})

	Describe("force", func() {
		var forced atomic.Bool

		BeforeEach(func() {
			forced = atomic.Bool{}
			debouncer = event.NewSpaceDebouncer(50*time.Millisecond, 10*time.Second, 50*time.Millisecond, func(id *sprovider.StorageSpaceId, force bool) error {
				if id.OpaqueId == "spaceid" {
					forced.Store(force)
					callCount.Add(1)
				}
				return nil
			}, log.NewLogger())
		})

		It("is not forced by default", func() {
			debouncer.Debounce(spaceid, nil, nil, false)
			Eventually(func() int {
				return int(callCount.Load())
			}, "200ms").Should(Equal(1))
			Expect(forced.Load()).To(BeFalse())
		})

		It("passes the force flag", func() {
			debouncer.Debounce(spaceid, nil, nil, true)
			Eventually(func() int {
				return int(callCount.Load())
			}, "200ms").Should(Equal(1))
			Expect(forced.Load()).To(BeTrue())
		})

		It("keeps a pending run forced when debounced again without force", func() {
			debouncer.Debounce(spaceid, nil, nil, true)
			debouncer.Debounce(spaceid, nil, nil, false)
			Eventually(func() int {
				return int(callCount.Load())
			}, "200ms").Should(Equal(1))
			Expect(forced.Load()).To(BeTrue())
		})

		It("upgrades a pending run to forced", func() {
			debouncer.Debounce(spaceid, nil, nil, false)
			debouncer.Debounce(spaceid, nil, nil, true)
			Eventually(func() int {
				return int(callCount.Load())
			}, "200ms").Should(Equal(1))
			Expect(forced.Load()).To(BeTrue())
		})
	})
})
