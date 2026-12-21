/*
 * Copyright 2019-2020 The NATS Authors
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
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/nats-io/nkeys"
)

// DecorateJWT returns a decorated JWT that describes the kind of JWT.
// Self-verifying tokens (including all classical Ed25519 JWTs) are verified;
// non-self-verifying PQ child tokens are parsed once and checked structurally.
func DecorateJWT(jwtString string) ([]byte, error) {
	gc, err := verifiedOrParsedClaims(jwtString)
	if err != nil {
		return nil, err
	}
	return formatJwt(string(gc.ClaimType()), jwtString)
}

// verifiedOrParsedClaims verifies a self-verifying token; a token that needs
// its issuer key to verify is returned parsed but unverified.
func verifiedOrParsedClaims(jwtString string) (Claims, error) {
	ut, err := ParseUnverified(jwtString)
	if err != nil {
		return nil, err
	}
	gc, err := ut.Verify(nil)
	if err != nil {
		if !errors.Is(err, ErrIssuerKeyRequired) {
			return nil, err
		}
		gc = ut.UnverifiedClaims()
	}
	return gc, nil
}

func formatJwt(kind string, jwtString string) ([]byte, error) {
	templ := `-----BEGIN NATS %s JWT-----
%s
------END NATS %s JWT------

`
	w := bytes.NewBuffer(nil)
	kind = strings.ToUpper(kind)
	_, err := fmt.Fprintf(w, templ, kind, jwtString, kind)
	if err != nil {
		return nil, err
	}
	return w.Bytes(), nil
}

// DecorateSeed takes a seed and returns a string that wraps
// the seed in the form:
//
//	************************* IMPORTANT *************************
//	NKEY Seed printed below can be used sign and prove identity.
//	NKEYs are sensitive and should be treated as secrets.
//
//	-----BEGIN USER NKEY SEED-----
//	SUAIO3FHUX5PNV2LQIIP7TZ3N4L7TX3W53MQGEIVYFIGA635OZCKEYHFLM
//	------END USER NKEY SEED------
func DecorateSeed(seed []byte) ([]byte, error) {
	w := bytes.NewBuffer(nil)
	ts := bytes.TrimSpace(seed)
	if len(ts) < 2 {
		return nil, errors.New("seed is too short")
	}
	pre := string(ts[0:2])
	kind := ""
	switch pre {
	case "SU":
		kind = "USER"
	case "SA":
		kind = "ACCOUNT"
	case "SO":
		kind = "OPERATOR"
	default:
		return nil, errors.New("seed is not an operator, account or user seed")
	}
	header := `************************* IMPORTANT *************************
NKEY Seed printed below can be used to sign and prove identity.
NKEYs are sensitive and should be treated as secrets.

-----BEGIN %s NKEY SEED-----
`
	_, err := fmt.Fprintf(w, header, kind)
	if err != nil {
		return nil, err
	}
	w.Write(ts)

	footer := `
------END %s NKEY SEED------

*************************************************************
`
	_, err = fmt.Fprintf(w, footer, kind)
	if err != nil {
		return nil, err
	}
	return w.Bytes(), nil
}

var userConfigRE = regexp.MustCompile(`\s*(?:(?:[-]{3,}.*[-]{3,}\r?\n)([\w\-.=]+)(?:\r?\n[-]{3,}.*[-]{3,}(\r?\n|\z)))`)
var jwtBlockRE = regexp.MustCompile(`(?i)[-]{3,}\s*BEGIN\b[^\r\n]*\bJWT\s*[-]{3,}\r?\n([\w\-.=]+)\r?\n[-]{3,}\s*END\b[^\r\n]*\bJWT\s*[-]{3,}(?:\r?\n|\z)`)
var seedBlockRE = regexp.MustCompile(`(?i)[-]{3,}\s*BEGIN\b[^\r\n]*\bNKEY\s+SEED\s*[-]{3,}\r?\n([\w\-.=]+)\r?\n[-]{3,}\s*END\b[^\r\n]*\bNKEY\s+SEED\s*[-]{3,}(?:\r?\n|\z)`)
var anyPEMBlockRE = regexp.MustCompile(`(?i)[-]{3,}\s*BEGIN\b`)

// An user config file looks like this:
//  -----BEGIN NATS USER JWT-----
//  eyJ0eXAiOiJqd3QiLCJhbGciOiJlZDI1NTE5...
//  ------END NATS USER JWT------
//
//  ************************* IMPORTANT *************************
//  NKEY Seed printed below can be used sign and prove identity.
//  NKEYs are sensitive and should be treated as secrets.
//
//  -----BEGIN USER NKEY SEED-----
//  SUAIO3FHUX5PNV2LQIIP7TZ3N4L7TX3W53MQGEIVYFIGA635OZCKEYHFLM
//  ------END USER NKEY SEED------

// FormatUserConfig returns a decorated file with a decorated JWT and decorated seed.
// Classical Ed25519 user JWTs are signature-verified; post-quantum user JWTs
// (whose signing account key is not present here) are structurally validated
// including subject/public_key binding. Use FormatUserConfigWithKey to also
// verify a post-quantum user JWT signature against the issuing account key.
func FormatUserConfig(jwtString string, seed []byte) ([]byte, error) {
	gc, err := verifiedOrParsedClaims(jwtString)
	if err != nil {
		return nil, err
	}
	return formatUserConfigFromClaims(gc, jwtString, seed)
}

// FormatUserConfigWithKey verifies jwtString using issuerPublicKey before
// formatting the user credentials file.
func FormatUserConfigWithKey(jwtString string, seed []byte, issuerPublicKey string, opts ...VerifyOption) ([]byte, error) {
	gc, err := DecodeWithKey(jwtString, issuerPublicKey, opts...)
	if err != nil {
		return nil, err
	}
	return formatUserConfigFromClaims(gc, jwtString, seed)
}

func formatUserConfigFromClaims(gc Claims, jwtString string, seed []byte) ([]byte, error) {
	// decode only yields UserClaims for type "user"
	uc, ok := gc.(*UserClaims)
	if !ok {
		return nil, fmt.Errorf("%q cannot be serialized as a user config", string(gc.ClaimType()))
	}

	w := bytes.NewBuffer(nil)

	jd, err := formatJwt(string(gc.ClaimType()), jwtString)
	if err != nil {
		return nil, err
	}
	_, err = w.Write(jd)
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(bytes.TrimSpace(seed), []byte("SU")) {
		return nil, fmt.Errorf("nkey seed is not an user seed")
	}

	kp, err := nkeys.FromSeed(seed)
	if err != nil {
		return nil, err
	}
	defer kp.Wipe()
	id, err := kp.ID()
	if err != nil {
		return nil, err
	}
	if id != uc.Subject {
		return nil, fmt.Errorf("nkey seed does not match the jwt subject")
	}
	if kp.Algorithm().IsPostQuantum() || uc.PublicKey != "" {
		pk, err := kp.PublicKey()
		if err != nil {
			return nil, err
		}
		if pk != uc.PublicKey {
			return nil, fmt.Errorf("nkey seed does not match the jwt subject")
		}
	}

	d, err := DecorateSeed(seed)
	if err != nil {
		return nil, err
	}
	_, err = w.Write(d)
	if err != nil {
		return nil, err
	}

	return w.Bytes(), nil
}

// ParseDecoratedJWT takes a creds file and returns the JWT portion.
// When PEM-style headers are present, only a labeled JWT block is extracted so
// private NKey seeds can never be returned as a JWT.
func ParseDecoratedJWT(contents []byte) (string, error) {
	if match := jwtBlockRE.FindSubmatch(contents); len(match) > 1 {
		raw := match[1]
		tmp := make([]byte, len(raw))
		copy(tmp, raw)
		return string(tmp), nil
	}
	if anyPEMBlockRE.Match(contents) {
		return "", errors.New("no JWT block found in decorated input")
	}
	trimmed := bytes.TrimSpace(contents)
	if len(trimmed) > 0 && nkeys.Prefix(string(trimmed)) == nkeys.PrefixByteSeed {
		return "", errors.New("input contains an NKey seed rather than a JWT")
	}
	return string(contents), nil
}

// ParseDecoratedNKey takes a creds file, finds the NKey portion and creates a
// key pair from it.
func ParseDecoratedNKey(contents []byte) (nkeys.KeyPair, error) {
	var seed []byte

	if match := seedBlockRE.FindSubmatch(contents); len(match) > 1 {
		seed = match[1]
	} else if items := userConfigRE.FindAllSubmatch(contents, -1); len(items) > 1 {
		seed = items[1][1]
	} else {
		lines := bytes.Split(contents, []byte("\n"))
		for _, line := range lines {
			trimmed := bytes.TrimSpace(line)
			if bytes.HasPrefix(trimmed, []byte("SO")) ||
				bytes.HasPrefix(trimmed, []byte("SA")) ||
				bytes.HasPrefix(trimmed, []byte("SU")) {
				seed = trimmed
				break
			}
		}
	}
	if seed == nil {
		return nil, errors.New("no nkey seed found")
	}
	if !bytes.HasPrefix(seed, []byte("SO")) &&
		!bytes.HasPrefix(seed, []byte("SA")) &&
		!bytes.HasPrefix(seed, []byte("SU")) {
		return nil, errors.New("doesn't contain a seed nkey")
	}
	kp, err := nkeys.FromSeed(seed)
	if err != nil {
		return nil, err
	}
	return kp, nil
}

// ParseDecoratedUserNKey takes a creds file, finds the NKey portion and creates a
// key pair from it. Similar to ParseDecoratedNKey but fails for non-user keys.
func ParseDecoratedUserNKey(contents []byte) (nkeys.KeyPair, error) {
	nk, err := ParseDecoratedNKey(contents)
	if err != nil {
		return nil, err
	}
	if err := nkeys.CompatibleKeyPair(nk, nkeys.PrefixByteUser); err != nil {
		nk.Wipe()
		return nil, errors.New("doesn't contain an user seed nkey")
	}
	return nk, nil
}

// IssueUserJWT takes an account scoped signing key, account id, and use public key (and optionally a user's name, an expiration duration and tags) and returns a valid signed JWT.
// The scopedSigningKey, is a mandatory account scoped signing nkey pair to sign the generated jwt (note that it _must_ be a signing key attached to the account (and a _scoped_ signing key), not the account's private (seed) key).
// The accountId, is a mandatory public account nkey. Will return error when not set or not account nkey.
// The publicUserKey, is a mandatory public user nkey. Will return error when not set or not user nkey.
// The name, is an optional human-readable name. When absent, default to publicUserKey.
// The expirationDuration, is an optional but recommended duration, when the generated jwt needs to expire. If not set, JWT will not expire.
// The tags, is an optional list of tags to be included in the JWT.
//
// Returns:
// string, resulting jwt.
// error, when issues arose.
func IssueUserJWT(scopedSigningKey nkeys.KeyPair, accountId string, publicUserKey string, name string, expirationDuration time.Duration, tags ...string) (string, error) {
	normAccountID := normalizeIDIfPublicKey(accountId, nkeys.PrefixByteAccount)
	if !nkeys.IsValidAccountID(normAccountID) {
		return "", errors.New("issueUserJWT requires an account key for the accountId parameter, but got " + nkeys.Prefix(accountId).String())
	}

	if !nkeys.IsValidPublicUserKey(publicUserKey) {
		return "", errors.New("issueUserJWT requires an account key for the publicUserKey parameter, but got " + nkeys.Prefix(publicUserKey).String())
	}

	claim := NewUserClaims(publicUserKey)
	claim.SetScoped(true)

	if expirationDuration != 0 {
		claim.Expires = time.Now().Add(expirationDuration).UTC().Unix()
	}

	claim.IssuerAccount = normAccountID
	if name != "" {
		claim.Name = name
	} else {
		claim.Name = claim.Subject
	}

	claim.Tags = tags

	encoded, err := claim.Encode(scopedSigningKey)
	if err != nil {
		return "", errors.New("err encoding claim " + err.Error())
	}

	return encoded, nil
}
