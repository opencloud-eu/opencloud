/*
 * Copyright 2022 The NATS Authors
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package jwt

import (
	"encoding/json"
	"fmt"
)

func loadAuthorizationRequest(data []byte, version int) (*AuthorizationRequestClaims, error) {
	if version != libVersion {
		return nil, fmt.Errorf("authorization request claims require version %d - received %d", libVersion, version)
	}
	var ac AuthorizationRequestClaims
	if err := json.Unmarshal(data, &ac); err != nil {
		return nil, err
	}
	return &ac, nil
}

func loadAuthorizationResponse(data []byte, version int) (*AuthorizationResponseClaims, error) {
	if version != libVersion {
		return nil, fmt.Errorf("authorization response claims require version %d - received %d", libVersion, version)
	}
	var ac AuthorizationResponseClaims
	if err := json.Unmarshal(data, &ac); err != nil {
		return nil, err
	}
	return &ac, nil
}
