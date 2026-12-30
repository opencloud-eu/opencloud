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

import "github.com/nats-io/nkeys"

// Normalize rewrites the claim into its canonical form: full post-quantum
// public keys in fields that reference other entities become IDs, a
// post-quantum subject given as a full key becomes its ID with the key moved
// to public_key, and a classical public_key equal to the subject is cleared.
//
// Normalize never fails. Values that are not recognizable keys of the
// expected kind are left unchanged for Validate to report. Encode calls
// Normalize, so calling it directly is only needed to compare or edit
// values in canonical form before encoding.
func (a *AccountClaims) Normalize() {
	normalizeIdentity(&a.Subject, &a.PublicKey)
	for _, im := range a.Imports {
		if im != nil && im.Account != "" {
			im.Account = normalizeIDIfPublicKey(im.Account, nkeys.PrefixByteAccount)
		}
	}
	a.Authorization.normalize()
}

// Normalize rewrites the claim into its canonical form. See AccountClaims.Normalize.
func (oc *OperatorClaims) Normalize() {
	normalizeIdentity(&oc.Subject, &oc.PublicKey)
	oc.SystemAccount = normalizeIDIfPublicKey(oc.SystemAccount, nkeys.PrefixByteAccount)
}

// Normalize rewrites the claim into its canonical form. See AccountClaims.Normalize.
func (u *UserClaims) Normalize() {
	normalizeIdentity(&u.Subject, &u.PublicKey)
	u.IssuerAccount = normalizeIDIfPublicKey(u.IssuerAccount, nkeys.PrefixByteAccount)
}

// Normalize rewrites the claim into its canonical form. See AccountClaims.Normalize.
func (a *ActivationClaims) Normalize() {
	a.Subject = normalizeIDIfPublicKey(a.Subject, nkeys.PrefixByteAccount)
	a.IssuerAccount = normalizeIDIfPublicKey(a.IssuerAccount, nkeys.PrefixByteAccount)
}

// Normalize rewrites the claim into its canonical form. See AccountClaims.Normalize.
func (ar *AuthorizationResponseClaims) Normalize() {
	ar.Subject = normalizeIDIfPublicKey(ar.Subject, nkeys.PrefixByteUser)
	ar.Audience = normalizeIDIfPublicKey(ar.Audience, nkeys.PrefixByteServer)
	ar.IssuerAccount = normalizeIDIfPublicKey(ar.IssuerAccount, nkeys.PrefixByteAccount)
}

// normalizeIdentity puts subject and public_key in canonical form: a
// post-quantum subject given as a full key becomes its ID with the key in
// public_key, and a public_key that only repeats a classical subject (which is
// its own public key) is cleared.
func normalizeIdentity(subject, pub *string) {
	*subject, *pub = normalizeSubjectKey(*subject, *pub)
	if !nkeys.Algorithm(*subject).IsPostQuantum() && *pub == *subject {
		*pub = ""
	}
}

// setIdentity sets an operator or user identity from key, a public key or an
// ID: a post-quantum public key becomes its ID in subject and is kept in
// publicKey; anything else is the subject itself.
func setIdentity(subject, publicKey *string, key string) {
	*subject, *publicKey = normalizeSubjectKey(key, "")
}

// normalizeSubjectKey turns a post-quantum public key subject into its ID,
// keeping the key as the public key unless a different one is already set (so
// Encode/Validate rejects the mismatch). Other subjects are returned as is.
func normalizeSubjectKey(subject, pub string) (string, string) {
	if !nkeys.Algorithm(subject).IsPostQuantum() {
		return subject, pub
	}
	id, err := nkeys.IDFromPublicKey(subject)
	if err != nil {
		return subject, pub
	}
	if pub == "" {
		pub = subject
	}
	return id, pub
}

func normalizeIDIfPublicKey(val string, expectedPrefix nkeys.PrefixByte) string {
	if val == "" {
		return ""
	}
	if id, err := nkeys.IDFromPublicKey(val); err == nil && isValidIDForPrefixes(id, []nkeys.PrefixByte{expectedPrefix}) {
		return id
	}
	return val
}

func (ac *ExternalAuthorization) normalize() {
	for i, u := range ac.AuthUsers {
		ac.AuthUsers[i] = normalizeIDIfPublicKey(u, nkeys.PrefixByteUser)
	}
	for i, acc := range ac.AllowedAccounts {
		ac.AllowedAccounts[i] = normalizeAllowedAccount(acc)
	}
}

func normalizeAllowedAccount(acc string) string {
	if acc == AnyAccount {
		return acc
	}
	return normalizeIDIfPublicKey(acc, nkeys.PrefixByteAccount)
}

// AddAuthUsers adds users allowed to issue authorization responses. Full
// post-quantum user public keys are stored as their IDs.
func (ac *ExternalAuthorization) AddAuthUsers(users ...string) {
	for _, u := range users {
		ac.AuthUsers.Add(normalizeIDIfPublicKey(u, nkeys.PrefixByteUser))
	}
}

// RemoveAuthUsers removes users given as IDs or full public keys.
func (ac *ExternalAuthorization) RemoveAuthUsers(users ...string) {
	for _, u := range users {
		ac.AuthUsers.Remove(normalizeIDIfPublicKey(u, nkeys.PrefixByteUser))
	}
}

// HasAuthUser reports whether the user, given as an ID or full public key,
// is an auth user.
func (ac *ExternalAuthorization) HasAuthUser(user string) bool {
	return ac.AuthUsers.Contains(normalizeIDIfPublicKey(user, nkeys.PrefixByteUser))
}

// AddAllowedAccounts adds accounts whose users are sent to the auth callout.
// Full post-quantum account public keys are stored as their IDs; AnyAccount
// is kept as is.
func (ac *ExternalAuthorization) AddAllowedAccounts(accounts ...string) {
	for _, acc := range accounts {
		ac.AllowedAccounts.Add(normalizeAllowedAccount(acc))
	}
}

// RemoveAllowedAccounts removes accounts given as IDs or full public keys.
func (ac *ExternalAuthorization) RemoveAllowedAccounts(accounts ...string) {
	for _, acc := range accounts {
		ac.AllowedAccounts.Remove(normalizeAllowedAccount(acc))
	}
}

// HasAllowedAccount reports whether the account, given as an ID or full
// public key, is an allowed account.
func (ac *ExternalAuthorization) HasAllowedAccount(account string) bool {
	return ac.AllowedAccounts.Contains(normalizeAllowedAccount(account))
}
