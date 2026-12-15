// Copyright 2018-2023 CERN
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// In applying this license, CERN does not waive the privileges and immunities
// granted to it by virtue of its status as an Intergovernmental Organization
// or submit itself to any jurisdiction.

package mentix

import (
	"context"
	"testing"
	"time"

	ocmprovider "github.com/cs3org/go-cs3apis/cs3/ocm/provider/v1beta1"
)

func TestIsProviderAllowedEndpointIP(t *testing.T) {
	const domain = "peer.example"
	const host = "ocm.example"
	a := &authorizer{
		conf: &config{VerifyRequestHostname: true},
		providers: []*ocmprovider.ProviderInfo{{
			Domain:   domain,
			Services: []*ocmprovider.Service{{Host: host, Endpoint: &ocmprovider.ServiceEndpoint{Type: &ocmprovider.ServiceType{Name: "OCM"}}}},
		}},
	}
	a.providersExpiration = time.Now().Add(time.Hour).Unix()
	a.providerIPs.Store(host, []string{"192.0.2.1", "2001:db8::1", "invalid"})
	for _, tc := range []struct {
		name, domain, ip string
		allow            bool
	}{
		{"compressed", domain, "2001:db8::1", true},
		{"expanded", domain, "2001:0DB8:0000:0000:0000:0000:0000:0001", true},
		{"other", domain, "2001:db8::2", false},
		{"invalid", domain, "invalid", false},
		{"empty", domain, "", false},
		{"IPv4", domain, "192.0.2.1", true},
		{"mapped", domain, "::ffff:192.0.2.1", true},
		{"other provider", "other.example:8443", "192.0.2.1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pi := &ocmprovider.ProviderInfo{Domain: tc.domain, Services: []*ocmprovider.Service{{Host: tc.ip}}}
			err := a.IsProviderAllowed(context.Background(), pi)
			if (err == nil) != tc.allow {
				t.Fatalf("allow = %v, want %v (err %v)", err == nil, tc.allow, err)
			}
		})
	}
}
