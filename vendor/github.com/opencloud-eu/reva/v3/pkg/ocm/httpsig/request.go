// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package httpsig

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/dunglas/httpsfv"
	"github.com/yaronf/httpsign"
)

var errMalformedSignature = errors.New("malformed HTTP signature headers")

// RequestSignature holds the unverified OCM signature on a request.
type RequestSignature struct {
	request *http.Request
	details *httpsign.MessageDetails
}

// ParseRequestSignature checks the OCM signature headers and freshness before
// any network lookups. ErrUnsigned indicates that there is no OCM signature.
func ParseRequestSignature(r *http.Request) (*RequestSignature, error) {
	if r == nil {
		return nil, errMalformedSignature
	}
	inputs, signatures := r.Header.Values("Signature-Input"), r.Header.Values("Signature")
	if len(inputs) == 0 && len(signatures) == 0 {
		return nil, ErrUnsigned
	}
	if err := validateSignatureHeaders(inputs, signatures); err != nil {
		return nil, err
	}
	details, err := httpsign.RequestDetailsByTag(r, tag)
	if errors.Is(err, httpsign.ErrSignatureTagNotFound) {
		return nil, ErrUnsigned
	}
	if err != nil {
		return nil, err
	}
	if details.KeyID == nil || *details.KeyID == "" {
		return nil, errors.New("the OCM signature has no keyid")
	}
	now := time.Now()
	if details.Created == nil || details.Created.Add(maxAge).Before(now) || details.Created.After(now.Add(maxSkew)) {
		return nil, errors.New("the OCM signature is outside the permitted time window")
	}
	if details.Expires != nil && now.After(*details.Expires) {
		return nil, errors.New("the OCM signature has expired")
	}
	return &RequestSignature{request: r, details: details}, nil
}

func validateSignatureHeaders(inputs, signatures []string) error {
	input, err := parseSignatureDictionary(inputs)
	if err != nil {
		return err
	}
	signature, err := parseSignatureDictionary(signatures)
	if err != nil {
		return err
	}
	if len(input.Names()) != len(signature.Names()) {
		return errMalformedSignature
	}
	for _, name := range input.Names() {
		member, _ := input.Get(name)
		covered, ok := member.(httpsfv.InnerList)
		if !ok {
			return errMalformedSignature
		}
		for _, component := range covered.Items {
			if _, ok := component.Value.(string); !ok {
				return errMalformedSignature
			}
		}
		if tagValue, exists := covered.Params.Get("tag"); exists {
			if _, ok := tagValue.(string); !ok {
				return errMalformedSignature
			}
		}
		value, _ := signature.Get(name)
		item, ok := value.(httpsfv.Item)
		if !ok {
			return errMalformedSignature
		}
		if raw, ok := item.Value.([]byte); !ok || len(raw) == 0 {
			return errMalformedSignature
		}
	}
	return nil
}

func parseSignatureDictionary(values []string) (*httpsfv.Dictionary, error) {
	dict, err := httpsfv.UnmarshalDictionary(values)
	if err != nil {
		return nil, errMalformedSignature
	}
	// The structured-fields parser replaces repeated keys. Count the parsed
	// members and their parameters against the wire to reject that ambiguity.
	members, parameters := countDictionaryEntries(strings.Join(values, ", "))
	if len(dict.Names()) != members {
		return nil, errMalformedSignature
	}
	for _, name := range dict.Names() {
		member, _ := dict.Get(name)
		switch value := member.(type) {
		case httpsfv.InnerList:
			parameters -= len(value.Params.Names())
			for _, component := range value.Items {
				parameters -= len(component.Params.Names())
			}
		case httpsfv.Item:
			parameters -= len(value.Params.Names())
		}
	}
	if parameters != 0 {
		return nil, errMalformedSignature
	}
	return dict, nil
}

func countDictionaryEntries(wire string) (members, parameters int) {
	members = 1
	var quoted, escaped, inner bool
	for _, char := range wire {
		switch {
		case escaped:
			escaped = false
		case quoted && char == '\\':
			escaped = true
		case char == '"':
			quoted = !quoted
		case !quoted && char == '(':
			inner = true
		case !quoted && char == ')':
			inner = false
		case !quoted && !inner && char == ',':
			members++
		case !quoted && char == ';':
			parameters++
		}
	}
	return members, parameters
}
