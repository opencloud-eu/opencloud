// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package events_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/reva/pkg/events"
)

// BroadcastSSE can be registered with a consumer like every other event.
var _ events.Unmarshaller = events.BroadcastSSE{}

var _ = Describe("BroadcastSSE", func() {
	It("keeps the type and the message through marshalling", func() {
		sent := events.BroadcastSSE{Type: "client-reload", Message: []byte(`{"mode":"page"}`)}
		data, err := json.Marshal(sent)
		Expect(err).ToNot(HaveOccurred())

		received, err := events.BroadcastSSE{}.Unmarshal(data)
		Expect(err).ToNot(HaveOccurred())
		Expect(received).To(Equal(sent))
	})

	It("fails for malformed JSON", func() {
		_, err := events.BroadcastSSE{}.Unmarshal([]byte("not json"))
		Expect(err).To(HaveOccurred())
	})
})
