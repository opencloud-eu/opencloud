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

package provider

import "net"

// MatchesEndpointIP compares a peer address to the resolved IPs of the selected
// OCM endpoint. Invalid addresses never match, even if the strings are identical.
func MatchesEndpointIP(addresses []string, peer string) bool {
	ip := net.ParseIP(peer)
	if ip == nil {
		return false
	}
	for _, address := range addresses {
		if ip.Equal(net.ParseIP(address)) {
			return true
		}
	}
	return false
}
