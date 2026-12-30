/*
 * Copyright 2026 Kopano and its licensors
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 *
 */

package identifier

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"
)

// Types of second factors the identifier web app knows. Others can be offered,
// a web app which does not know a type cannot use it.
const (
	SecondFactorTypeTOTP     = "totp"
	SecondFactorTypeWebAuthn = "webauthn"
)

// SecondFactorResult is the outcome of a second factor check.
type SecondFactorResult string

// Second factor results.
const (
	// SecondFactorValid means the response was accepted. It is the only
	// result which lets a logon with a second factor proceed.
	SecondFactorValid SecondFactorResult = "valid"
	// SecondFactorRequired means the user has a second factor but no response
	// was sent.
	SecondFactorRequired SecondFactorResult = "required"
	// SecondFactorInvalid means the response was not accepted.
	SecondFactorInvalid SecondFactorResult = "invalid"
	// SecondFactorLocked means no responses are accepted at the moment, for
	// example after too many wrong ones.
	SecondFactorLocked SecondFactorResult = "locked"
)

// SecondFactorMethod is a way the user can provide a second factor.
type SecondFactorMethod struct {
	// Type is one of the SecondFactorType constants or a type of its own.
	Type string `json:"type"`
	// Data is passed to the web app as it is, for example the options of a
	// WebAuthn request. The identifier does not look at it.
	Data []byte `json:"data,omitempty"`
}

// SecondFactorResponse is what the web app sends for a SecondFactorMethod,
// for example the code of a TOTP or the assertion of a WebAuthn credential.
type SecondFactorResponse struct {
	Type  string `json:"type"`
	Value []byte `json:"value"`
}

// SecondFactorState tells the web app that a logon needs a second factor and
// which methods the user can use for it. The response is sent with the
// ticket in place of the password (ModeLogonSecondFactorTicket), so the web
// app does not need to keep the password.
type SecondFactorState struct {
	Result  SecondFactorResult   `json:"result"`
	Methods []SecondFactorMethod `json:"methods"`
	Ticket  string               `json:"ticket"`
}

// SecondFactor is an optional second step of the username and password logon.
// It is set in the identifier configuration, or implemented by the backend.
// The configuration takes precedence.
//
// The identifier has no storage of its own. Everything about a second factor
// comes from the implementation: which methods a user has, the data a method
// needs (a WebAuthn challenge, say) and keeping that state between the two
// calls. The identifier only carries it to the web app and back.
//
// Both calls only happen after the backend accepted the password, so they never
// tell anyone without it whether a user has a second factor. Everything else
// that makes a second factor safe is up to the implementation: limiting
// attempts (the identifier does not), accepting a response only once,
// comparing secrets in constant time and binding issued state to the user.
// Errors refuse the logon.
//
// The ticket of a logon which needs a second factor stays usable until it
// expires, also after a logon with it went through. Every use needs a new
// response, so accepting a response only once and limiting attempts cover it
// as well.
//
// The session the backend opened for the password is kept while the second
// factor is outstanding. When the user gives up, it lives until the backend
// expires it, not only as long as the ticket. A backend must not treat such
// a session as fully authenticated before the second factor was passed.
type SecondFactor interface {
	// SecondFactorMethods returns the methods the user can use. None means the
	// user has no second factor and the password is sufficient. It is not
	// called when the logon carries a response that was accepted.
	SecondFactorMethods(ctx context.Context, request *SecondFactorRequest) ([]SecondFactorMethod, error)

	// VerifySecondFactor checks a response for one of the methods. It is
	// called before SecondFactorMethods, so a method can check its response
	// against the state it issued before giving out new state. Only
	// SecondFactorValid lets the logon proceed. Any other result means the
	// methods decide: a user without methods logs on with the password alone,
	// a user with methods is asked again. A response of an unknown type or for
	// a user without a second factor must not be reported as valid.
	VerifySecondFactor(ctx context.Context, request *SecondFactorRequest, response *SecondFactorResponse) (SecondFactorResult, error)
}

// SecondFactorRequest describes the logon a second factor is checked for. It
// is the same for every call of one logon, from the accepted password until
// the second factor was passed, so an implementation can bind issued state,
// such as a WebAuthn challenge, to the session and know when it was passed.
type SecondFactorRequest struct {
	UserID   string
	Username string
	// SessionRef is the session the backend opened for the password, or nil.
	SessionRef *string
	// Audience is the validated client of the logon, empty when unknown.
	Audience string
}

// ErrSecondFactorExpired is returned by a SecondFactor when the logon can no
// longer pass its second factor, for example because the backend session
// expired or was revoked. The logon is refused like one with an expired
// ticket, so the web app asks for the password again, instead of failing.
var ErrSecondFactorExpired = errors.New("second factor logon expired")

// secondFactorTicketMaxAge is how long a ticket of a logon whose password was
// accepted can be used to pass its second factor. Afterwards the password is
// needed again.
const secondFactorTicketMaxAge = 5 * time.Minute

// secondFactorTicketAudience keeps tickets and logon cookies apart, although
// both are encrypted with the same key.
var secondFactorTicketAudience = jwt.Audience{"lico-second-factor-ticket"}

// Claims of a second factor ticket, besides the registered ones.
type secondFactorTicketClaims struct {
	Username     string                 `json:"un"`
	ClientID     string                 `json:"cid,omitempty"`
	SessionRef   *string                `json:"sid,omitempty"`
	LockedScopes []string               `json:"lscp,omitempty"`
	Claims       map[string]interface{} `json:"bc,omitempty"`
}

// secondFactor returns the second factor of the configuration, or of the
// backend when it provides one, or nil.
func (i *Identifier) secondFactor() SecondFactor {
	if i.Config.SecondFactor != nil {
		return i.Config.SecondFactor
	}
	secondFactor, _ := i.backend.(SecondFactor)
	return secondFactor
}

// checkSecondFactor returns nil when the logon of a user whose password was
// accepted may proceed. Otherwise it returns what the web app needs to ask for
// the second factor, with a ticket for the next attempt: the one given, or a
// new one for a logon with the password. The session the backend opened for
// the password stays, the ticket refers to it. It is destroyed when the
// second factor cannot be checked.
func (i *Identifier) checkSecondFactor(ctx context.Context, user *IdentifiedUser, response *SecondFactorResponse, clientID, ticket string) (*SecondFactorState, error) {
	secondFactor := i.secondFactor()
	if user == nil || secondFactor == nil {
		return nil, nil
	}

	request := &SecondFactorRequest{
		UserID:     user.Subject(),
		Username:   user.Username(),
		SessionRef: user.SessionRef(),
		Audience:   clientID,
	}
	state, err := secondFactorState(ctx, secondFactor, request, response)
	if err == nil && state != nil {
		state.Ticket = ticket
		if state.Ticket == "" {
			state.Ticket, err = i.newSecondFactorTicket(user, clientID)
		}
	}
	if err != nil {
		if !errors.Is(err, ErrSecondFactorExpired) {
			// An expired session is gone already.
			i.destroyBackendSession(ctx, user)
		}
		return nil, err
	}
	return state, nil
}

func (i *Identifier) destroyBackendSession(ctx context.Context, user *IdentifiedUser) {
	if user.SessionRef() == nil {
		return
	}
	if err := i.backend.DestroySession(ctx, user.SessionRef()); err != nil {
		i.logger.WithError(err).Warnln("identifier failed to destroy backend session of a logon without second factor")
	}
}

func secondFactorState(ctx context.Context, secondFactor SecondFactor, request *SecondFactorRequest, response *SecondFactorResponse) (*SecondFactorState, error) {
	result := SecondFactorRequired
	if response != nil {
		verified, err := secondFactor.VerifySecondFactor(ctx, request, response)
		if err != nil {
			return nil, err
		}
		switch verified {
		case SecondFactorValid:
			return nil, nil
		case SecondFactorLocked:
			result = SecondFactorLocked
		default:
			// A response was sent and not accepted, whatever was returned.
			result = SecondFactorInvalid
		}
	}

	// Asked after a refused response as well, a method may need new state for
	// the next attempt.
	methods, err := secondFactor.SecondFactorMethods(ctx, request)
	if err != nil || len(methods) == 0 {
		// Without methods the user has no second factor, the password is
		// sufficient.
		return nil, err
	}

	return &SecondFactorState{
		Result:  result,
		Methods: methods,
	}, nil
}

// newSecondFactorTicket encrypts what the logon of the user needs after its
// second factor was passed, the same way as the logon cookie, so the identifier
// stays without state.
func (i *Identifier) newSecondFactorTicket(user *IdentifiedUser, clientID string) (string, error) {
	if i.encrypter == nil {
		return "", errors.New("identifier has no encryption key for second factor tickets")
	}
	now := time.Now()
	claims := jwt.Claims{
		Issuer:    i.backend.Name(),
		Audience:  secondFactorTicketAudience,
		Subject:   user.Subject(),
		IssuedAt:  jwt.NewNumericDate(now),
		NotBefore: jwt.NewNumericDate(now),
		Expiry:    jwt.NewNumericDate(now.Add(secondFactorTicketMaxAge)),
	}
	return jwt.Encrypted(i.encrypter).Claims(claims).Claims(&secondFactorTicketClaims{
		Username:     user.Username(),
		ClientID:     clientID,
		SessionRef:   user.SessionRef(),
		LockedScopes: user.LockedScopes(),
		Claims:       user.Claims(),
	}).Serialize()
}

// userFromSecondFactorTicket returns the user of a valid ticket for the
// username and client, or nil. The session of the backend has to be alive.
func (i *Identifier) userFromSecondFactorTicket(ctx context.Context, ticket, username, clientID string) *IdentifiedUser {
	subject, ticketClaims := i.readSecondFactorTicket(ticket)
	if ticketClaims == nil || !strings.EqualFold(ticketClaims.Username, username) || ticketClaims.ClientID != clientID {
		return nil
	}
	if ticketClaims.SessionRef != nil {
		if err := i.backend.RefreshSession(ctx, subject, ticketClaims.SessionRef, ticketClaims.Claims); err != nil {
			return nil
		}
	}

	return &IdentifiedUser{
		sub:      subject,
		username: ticketClaims.Username,
		backend:  i.backend,

		sessionRef: ticketClaims.SessionRef,
		claims:     ticketClaims.Claims,

		lockedScopes: ticketClaims.LockedScopes,
	}
}

// readSecondFactorTicket decrypts a ticket and checks that it is one of this
// identifier and backend, and not expired. It returns nil claims otherwise.
func (i *Identifier) readSecondFactorTicket(ticket string) (string, *secondFactorTicketClaims) {
	if i.recipient == nil {
		return "", nil
	}
	token, err := i.parseEncrypted(ticket)
	if err != nil {
		return "", nil
	}
	var claims jwt.Claims
	var ticketClaims secondFactorTicketClaims
	if err = token.Claims(i.recipient.Key, &claims, &ticketClaims); err != nil {
		return "", nil
	}
	// No leeway, a ticket lives exactly secondFactorTicketMaxAge.
	if err = claims.ValidateWithLeeway(jwt.Expected{
		Issuer:      i.backend.Name(),
		AnyAudience: secondFactorTicketAudience,
		Time:        time.Now(),
	}, 0); err != nil {
		i.logger.WithError(err).Debugln("identifier refused second factor ticket")
		return "", nil
	}
	if claims.Subject == "" || claims.Expiry == nil {
		i.logger.Debugln("identifier refused second factor ticket without subject or expiry")
		return "", nil
	}
	return claims.Subject, &ticketClaims
}
