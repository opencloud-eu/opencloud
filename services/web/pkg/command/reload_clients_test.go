// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package command_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/services/web/pkg/command"
	"github.com/opencloud-eu/opencloud/services/web/pkg/config/defaults"
)

var _ = Describe("ReloadClients", func() {
	DescribeTable("rejects invalid flags before connecting to the event bus",
		func(args ...string) {
			cmd := command.ReloadClients(defaults.DefaultConfig())
			Expect(cmd.ParseFlags(args)).To(Succeed())
			Expect(cmd.RunE(cmd, nil)).To(HaveOccurred())
		},
		Entry("an unknown mode", "--mode=unknown"),
		Entry("--force without the mode page", "--mode=config", "--force"),
		Entry("a negative countdown", "--mode=page", "--countdown=-1s"),
		Entry("a countdown above one hour", "--mode=page", "--countdown=2h"),
		Entry("a spread above 24 hours", "--mode=page", "--spread=25h"),
	)
})
