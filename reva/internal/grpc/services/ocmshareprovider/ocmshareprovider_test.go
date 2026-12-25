// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmshareprovider

import (
	"context"
	"errors"
	"testing"
	"time"

	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typesv1beta1 "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	nserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/events/stream"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share/repository/registry"
)

type failingRepository struct {
	share.Repository
	called chan struct{}
}

func (r *failingRepository) DeleteSharesOf(context.Context, []*provider.ResourceId, *typesv1beta1.Timestamp) ([]*ocm.Share, error) {
	r.called <- struct{}{}
	return nil, errors.New("unavailable")
}

func TestAnEventThatFailedStaysInTheStream(t *testing.T) {
	srv, err := nserver.NewServer(&nserver.Options{Port: -1, JetStream: true, StoreDir: t.TempDir(), NoLog: true, NoSigs: true})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(5*time.Second))
	t.Cleanup(srv.Shutdown)

	repo := &failingRepository{called: make(chan struct{}, 10)}
	registry.Register("failing", func(map[string]interface{}) (share.Repository, error) { return repo, nil })
	_, err = New(map[string]interface{}{
		"driver":          "failing",
		"gatewaysvc":      "localhost:1",
		"provider_domain": "localhost",
		"webdav_endpoint": "https://localhost",
		"events":          map[string]interface{}{"natsaddress": srv.ClientURL(), "natsclusterid": "test"},
	}, nil, nil)
	require.NoError(t, err)

	es, err := stream.NatsFromConfig("test", false, stream.NatsConfig{Endpoint: srv.ClientURL(), Cluster: "test"})
	require.NoError(t, err)
	require.NoError(t, events.Publish(context.Background(), es, events.ResourcesUnshared{IDs: []*provider.ResourceId{{OpaqueId: "moved"}}}))
	select {
	case <-repo.called:
	case <-time.After(10 * time.Second):
		t.Fatal("the event was not handled")
	}

	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	require.NoError(t, err)
	time.Sleep(300 * time.Millisecond)
	consumer, err := js.Consumer(context.Background(), events.MainQueueName, "ocmshareprovider")
	require.NoError(t, err)
	require.Equal(t, 1, consumer.CachedInfo().NumAckPending)
}
