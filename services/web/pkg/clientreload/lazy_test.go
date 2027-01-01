// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package clientreload_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/services/web/pkg/clientreload"
)

var _ = Describe("LazyPublisher", func() {
	It("fails until the stream is set, then publishes", func() {
		var p clientreload.LazyPublisher
		ev := clientreload.Event{Mode: clientreload.ModeConfig}

		Expect(p.Publish(context.Background(), ev)).To(MatchError(clientreload.ErrNotConnected))

		s := &fakeStream{}
		p.Set(clientreload.NewStreamPublisher(s))
		Expect(p.Publish(context.Background(), ev)).To(Succeed())
		Expect(s.published).To(HaveLen(1))
	})
})
