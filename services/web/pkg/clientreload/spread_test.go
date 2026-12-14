// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package clientreload_test

import (
	"context"
	"errors"
	"math"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/web/pkg/clientreload"
)

var _ = Describe("SpreadPolicy", func() {
	counting := func(connections int, err error) func(context.Context) (int, error) {
		return func(context.Context) (int, error) { return connections, err }
	}

	policy := func() clientreload.SpreadPolicy {
		return clientreload.SpreadPolicy{
			ConfigSpread: 30 * time.Second,
			PageSpread:   time.Minute,
			ConfigRate:   300,
			PageRate:     50,
			MaxSpread:    30 * time.Minute,
			Logger:       log.NopLogger(),
		}
	}

	It("uses the fixed spread without the dynamic spread", func() {
		p := policy()
		p.CountConnections = counting(100000, nil)

		Expect(p.Spread(context.Background(), clientreload.ModeConfig)).To(Equal(clientreload.SpreadResult{Spread: 30 * time.Second, Connections: -1}))
		Expect(p.Spread(context.Background(), clientreload.ModePage).Spread).To(Equal(time.Minute))
		Expect(p.Spread(context.Background(), clientreload.ModeTheme).Spread).To(Equal(30 * time.Second))
	})

	DescribeTable("computes the spread from the open connections",
		func(mode clientreload.Mode, connections int, want time.Duration) {
			p := policy()
			p.Dynamic = true
			p.CountConnections = counting(connections, nil)

			result := p.Spread(context.Background(), mode)
			Expect(result.Spread).To(Equal(want))
			Expect(result.Connections).To(Equal(connections))
		},
		Entry("page, many clients", clientreload.ModePage, 10000, 200*time.Second),
		Entry("config, many clients", clientreload.ModeConfig, 10000, 34*time.Second),
		Entry("theme uses the config rate", clientreload.ModeTheme, 30000, 100*time.Second),
		Entry("the fixed spread is the minimum", clientreload.ModePage, 200, time.Minute),
		Entry("the maximum caps it", clientreload.ModePage, 1000000, 30*time.Minute),
	)

	It("falls back to the fixed spread when counting fails", func() {
		p := policy()
		p.Dynamic = true
		p.CountConnections = counting(0, errors.New("no sse replica answered"))

		Expect(p.Spread(context.Background(), clientreload.ModePage)).To(Equal(clientreload.SpreadResult{Spread: time.Minute, Connections: -1}))
	})

	It("keeps a fixed spread above the maximum", func() {
		p := policy()
		p.Dynamic = true
		p.PageSpread = time.Hour
		p.CountConnections = counting(10, nil)

		Expect(p.Spread(context.Background(), clientreload.ModePage).Spread).To(Equal(time.Hour))
	})

	It("uses 30 minutes as the maximum when none is configured", func() {
		p := policy()
		p.Dynamic = true
		p.MaxSpread = 0
		p.CountConnections = counting(1000000, nil)

		Expect(p.Spread(context.Background(), clientreload.ModePage).Spread).To(Equal(30 * time.Minute))
	})

	It("doesn't overflow with a huge connection count", func() {
		p := policy()
		p.Dynamic = true
		p.CountConnections = counting(math.MaxInt, nil)

		Expect(p.Spread(context.Background(), clientreload.ModeConfig).Spread).To(Equal(30 * time.Minute))
	})

	It("ignores a negative connection count", func() {
		p := policy()
		p.Dynamic = true
		p.CountConnections = counting(-5, nil)

		Expect(p.Spread(context.Background(), clientreload.ModePage).Spread).To(Equal(time.Minute))
	})

	It("caps the spread of an event at 24 hours", func() {
		p := policy()
		p.PageSpread = 48 * time.Hour

		Expect(p.Event(context.Background(), clientreload.ModePage).Spread).To(HaveValue(Equal(24 * 60 * 60)))
	})

	It("puts the spread into the event, but not for the announcement", func() {
		p := policy()
		Expect(p.Event(context.Background(), clientreload.ModePage).Spread).To(HaveValue(Equal(60)))
		Expect(p.Event(context.Background(), clientreload.ModeAnnouncement).Spread).To(BeNil())
	})
})
