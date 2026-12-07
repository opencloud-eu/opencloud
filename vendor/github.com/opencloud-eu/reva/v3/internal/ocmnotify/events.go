// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmnotify

import (
	"github.com/opencloud-eu/reva/v3/pkg/events"
	"github.com/opencloud-eu/reva/v3/pkg/events/stream"
)

// EventOptions carries the existing OCM service event settings.
type EventOptions struct {
	Endpoint             string `mapstructure:"natsaddress"`
	Cluster              string `mapstructure:"natsclusterid"`
	TLSInsecure          bool   `mapstructure:"tlsinsecure"`
	TLSRootCACertificate string `mapstructure:"tlsrootcacertificate"`
	EnableTLS            bool   `mapstructure:"enabletls"`
	AuthUsername         string `mapstructure:"authusername"`
	AuthPassword         string `mapstructure:"authpassword"`
}

// OpenStream opens a publisher when the operator configured an event endpoint.
func (options EventOptions) OpenStream(name string) (events.Stream, error) {
	if options.Endpoint == "" {
		return nil, nil
	}
	return stream.NatsFromConfig(name, false, stream.NatsConfig(options))
}
