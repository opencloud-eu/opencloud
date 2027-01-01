// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package sseconnections_test

import (
	"context"
	"time"

	nserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/pkg/sseconnections"
)

var _ = Describe("Count", func() {
	var (
		newConn func() *nats.Conn
		asking  *nats.Conn
	)

	BeforeEach(func() {
		srv, err := nserver.NewServer(&nserver.Options{DontListen: true, NoLog: true, NoSigs: true})
		Expect(err).ToNot(HaveOccurred())
		go srv.Start()
		Expect(srv.ReadyForConnections(5 * time.Second)).To(BeTrue())
		DeferCleanup(srv.Shutdown)

		// every replica and the asking side have their own connection, as in production
		newConn = func() *nats.Conn {
			nc, err := nats.Connect("", nats.InProcessServer(srv))
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(nc.Close)
			return nc
		}
		asking = newConn()
	})

	replica := func(count int) {
		nc := newConn()
		_, err := sseconnections.Respond(nc, func() int { return count })
		Expect(err).ToNot(HaveOccurred())
		Expect(nc.Flush()).To(Succeed())
	}

	answering := func(data string) {
		nc := newConn()
		_, err := nc.Subscribe(sseconnections.Subject, func(msg *nats.Msg) {
			_ = msg.Respond([]byte(data))
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(nc.Flush()).To(Succeed())
	}

	It("fails without any replica", func() {
		_, err := sseconnections.Count(context.Background(), asking, 50*time.Millisecond)
		Expect(err).To(HaveOccurred())
	})

	It("adds up the answers of all replicas", func() {
		replica(3)
		replica(5)
		replica(0)

		result, err := sseconnections.Count(context.Background(), asking, 200*time.Millisecond)
		Expect(err).ToNot(HaveOccurred())
		Expect(result).To(Equal(sseconnections.Result{Connections: 8, Replicas: 3}))
	})

	It("ignores implausible answers", func() {
		replica(3)
		replica(5)
		answering(`{"connections":-1}`)
		answering(`{"connections":100000000}`)
		answering(`not json`)

		result, err := sseconnections.Count(context.Background(), asking, 200*time.Millisecond)
		Expect(err).ToNot(HaveOccurred())
		Expect(result).To(Equal(sseconnections.Result{Connections: 8, Replicas: 2}))
	})
})
