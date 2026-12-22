/*
 * Copyright 2026 The NATS Authors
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
	"fmt"

	"github.com/nats-io/nkeys"
)

// algorithmBindingIssue applies the monotonic algorithm rule to a claim: a
// classical (Ed25519) signer cannot sign a post-quantum subject or principal
// key, nor a claim listing post-quantum signing keys. signer is the signing
// key's algorithm: pair.Algorithm() on encode, the JOSE alg header on decode
// and nkeys.Algorithm(Issuer) in Validate. It returns "" when the claim
// satisfies the rule.
func algorithmBindingIssue(c Claims, signer nkeys.Alg) string {
	if c == nil || signer.IsPostQuantum() {
		return ""
	}
	// only accounts have a principal key apart from the subject and signing keys
	acct, _ := c.(*AccountClaims)
	if nkeys.Algorithm(c.Claims().Subject).IsPostQuantum() || acct.hasPQPrincipal() {
		return fmt.Sprintf("classical issuer cannot sign post-quantum %s", claimNoun(c))
	}
	if acct != nil {
		for k := range acct.SigningKeys {
			if nkeys.Algorithm(k).IsPostQuantum() {
				return fmt.Sprintf("classical issuer cannot sign %s with post-quantum signing keys", claimNoun(c))
			}
		}
	}
	return ""
}

// claimNoun names the claim in messages. ClaimType is not usable here because
// encode sets it only after these checks run.
func claimNoun(c Claims) string {
	switch c.(type) {
	case *OperatorClaims:
		return "operator"
	case *AccountClaims:
		return "account"
	case *UserClaims:
		return "user"
	default:
		return "claim"
	}
}

// checkAlgorithmBindings is algorithmBindingIssue as an error wrapping
// ErrAlgorithmMismatch, for the encode and decode paths.
func checkAlgorithmBindings(c Claims, signer nkeys.Alg) error {
	if issue := algorithmBindingIssue(c, signer); issue != "" {
		return fmt.Errorf("%w: %s", ErrAlgorithmMismatch, issue)
	}
	return nil
}

// checkEncodeIdentity is the identity check shared by Encode: pubKeyErr from
// the subject/public_key check (hint says how to set a missing key), then the
// algorithm binding to pair.
func checkEncodeIdentity(c Claims, pair nkeys.KeyPair, pubKeyErr error, hint string) error {
	if pubKeyErr != nil {
		return encodePublicKeyError(pubKeyErr, hint)
	}
	if pair != nil {
		return checkAlgorithmBindings(c, pair.Algorithm())
	}
	return nil
}

// addIdentityErrors is the identity check shared by Validate: pubKeyErr from
// the subject/public_key check, then the algorithm binding to the issuer.
func addIdentityErrors(vr *ValidationResults, c Claims, pubKeyErr error) {
	if pubKeyErr != nil {
		vr.AddError("%s", pubKeyErr.Error())
	}
	if iss := c.Claims().Issuer; iss != "" {
		if issue := algorithmBindingIssue(c, nkeys.Algorithm(iss)); issue != "" {
			vr.AddError("%s", issue)
		}
	}
}
