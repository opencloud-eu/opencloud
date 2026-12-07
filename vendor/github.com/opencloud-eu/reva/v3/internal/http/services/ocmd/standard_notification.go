// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// Portions copyright 2018-2026 CERN
// SPDX-License-Identifier: Apache-2.0

package ocmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	ocmnotification "github.com/opencloud-eu/reva/v3/pkg/ocm/notification"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/providerdomain"
)

var errInvalidNotification = errors.New("invalid OCM notification")

type notificationEnvelope struct {
	fields  map[string]json.RawMessage
	payload map[string]json.RawMessage
}

func parseNotificationEnvelope(body []byte) (notificationEnvelope, error) {
	var envelope notificationEnvelope
	if !utf8.Valid(body) {
		return envelope, errInvalidNotification
	}
	fields, err := notificationObject(body)
	if err != nil {
		return envelope, err
	}
	envelope.fields = fields
	if raw, ok := fields["notification"]; ok {
		envelope.payload, err = notificationObject(raw)
	}
	return envelope, err
}

// Read each object member once so a repeated envelope member cannot conceal
// standard fields from the classifier or change the selected grant.
func notificationObject(raw []byte) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, errInvalidNotification
	}
	members := make(map[string]json.RawMessage)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, errInvalidNotification
		}
		key, ok := token.(string)
		if _, exists := members[key]; !ok || exists {
			return nil, errInvalidNotification
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, errInvalidNotification
		}
		members[key] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, errInvalidNotification
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errInvalidNotification
	}
	return members, nil
}

func (n notificationEnvelope) isLegacy() bool {
	for key := range n.fields {
		if strings.EqualFold(key, "senderDomain") || strings.EqualFold(key, "shareType") {
			return false
		}
	}
	for key := range n.payload {
		if strings.EqualFold(key, "file") {
			return false
		}
	}
	return n.fields["providerId"] != nil && n.payload["grantee"] != nil
}

func (n notificationEnvelope) standardClaims() (ocmnotification.Claims, bool, error) {
	var claims ocmnotification.Claims
	for key, dst := range map[string]*string{
		"notificationType": &claims.Type, "senderDomain": &claims.SenderDomain,
		"resourceType": &claims.ResourceType, "shareType": &claims.ShareType,
	} {
		if raw, ok := n.fields[key]; ok {
			value, err := notificationString(raw)
			if err != nil {
				return claims, false, err
			}
			*dst = value
		}
	}
	if claims.Type == "" || claims.SenderDomain == "" || (claims.ResourceType == "" && claims.ShareType == "") {
		return claims, false, errInvalidNotification
	}
	var err error
	claims.SenderDomain, err = providerdomain.CanonicalOCMHost(claims.SenderDomain)
	if err != nil {
		return claims, false, errInvalidNotification
	}
	for _, key := range []string{"providerId", "collectionId"} {
		if raw, ok := n.fields[key]; ok {
			var value *string
			if json.Unmarshal(raw, &value) != nil || value == nil || hasLoneSurrogate(raw, *value) {
				return claims, false, errInvalidNotification
			}
		}
	}

	switch claims.Type {
	case "REQUEST_SHARE":
		err = n.validateCollection(claims)
	case "SHARE_DECLINED":
		if claims.ResourceType == "collection" {
			err = n.validateCollection(claims)
		} else {
			err = n.validateShareState(&claims)
		}
	case ocmnotification.PermissionChange, ocmnotification.Unshare, "SHARE_ACCEPTED", "REQUEST_RESHARE":
		err = n.validateShareState(&claims)
	case "CONTACT_REMOVED", "USER_REMOVED", "GROUP_REMOVED":
		err = n.validateRecipient(claims)
	case "OCM_SERVER_ADDED", "OCM_SERVER_REMOVED", "OCM_SERVER_LEFT":
		err = n.validateFederation(claims)
	default:
		// Unknown types have no known payload schema. The envelope still
		// requires an object when notification is present.
		return claims, false, nil
	}
	if err != nil {
		return claims, true, err
	}
	return claims, true, n.validateKnownPayload()
}

func (n notificationEnvelope) validateKnownPayload() error {
	for key, value := range n.payload {
		switch key {
		case "owner", "grantee", "sharedSecret", "expiration", "protocol":
			// Compatibility members cannot supply an identity or effect to a standard event.
		case "message":
			var message *string
			if json.Unmarshal(value, &message) != nil || message == nil {
				return errInvalidNotification
			}
		default:
			if _, err := notificationObject(value); err != nil {
				return err
			}
		}
	}

	return nil
}

func (n notificationEnvelope) validateCollection(claims ocmnotification.Claims) error {
	if claims.ResourceType != "collection" {
		return errInvalidNotification
	}
	if _, err := notificationString(n.fields["collectionId"]); err != nil {
		return err
	}
	if _, present := n.fields["collectionSize"]; present {
		return errInvalidNotification
	}
	collection, err := notificationObject(n.payload["collection"])
	if err != nil {
		return err
	}
	if err := validateNotificationAddress(collection["shareWith"]); err != nil {
		return err
	}
	if claims.Type == "SHARE_DECLINED" {
		return nil
	}
	if claims.ShareType == "" {
		return errInvalidNotification
	}
	if err := validateNotificationAddress(collection["owner"]); err != nil {
		return err
	}
	_, err = notificationPermissions(collection["permissions"])
	return err
}

// matchesCollectionAuthorities runs after shape and signature validation.
func (n notificationEnvelope) matchesCollectionAuthorities(claims ocmnotification.Claims, endpoint string) bool {
	localURL, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	local, err := senderAuthority(localURL.Host)
	if err != nil {
		return false
	}
	collection, _ := notificationObject(n.payload["collection"])
	recipient, _ := notificationAddressHost(collection["shareWith"])
	if claims.Type == "SHARE_DECLINED" {
		return recipient == local
	}
	owner, _ := notificationAddressHost(collection["owner"])
	return owner == local && recipient == claims.SenderDomain
}

func (n notificationEnvelope) validateShareState(claims *ocmnotification.Claims) error {
	switch claims.ResourceType {
	case "", "collection", "federation":
		return errInvalidNotification
	}
	file, err := notificationObject(n.payload["file"])
	if err != nil {
		return err
	}
	claims.ProviderID, err = notificationString(file["providerId"])
	if err != nil {
		return err
	}
	if claims.Type == "REQUEST_RESHARE" {
		if err := validateNotificationAddress(file["shareWith"]); err != nil {
			return err
		}
	}
	if raw, ok := file["permissions"]; ok {
		permissions, err := notificationPermissions(raw)
		if err != nil {
			return err
		}
		claims.Permissions = &permissions
	}
	return nil
}

func notificationPermissions(raw json.RawMessage) ([]string, error) {
	var permissions []string
	if err := json.Unmarshal(raw, &permissions); err != nil || permissions == nil {
		return nil, errInvalidNotification
	}
	for _, permission := range permissions {
		switch permission {
		case "read", "write", "share", "create", "update", "delete", "view":
		default:
			return nil, errInvalidNotification
		}
	}
	return permissions, nil
}

func (n notificationEnvelope) validateRecipient(claims ocmnotification.Claims) error {
	if claims.ResourceType != "" {
		return errInvalidNotification
	}
	if claims.Type == "GROUP_REMOVED" && claims.ShareType == "group" {
		group, err := notificationObject(n.payload["group"])
		if err != nil {
			return err
		}
		_, err = notificationString(group["groupId"])
		return err
	}
	if claims.ShareType != "user" || claims.Type == "GROUP_REMOVED" {
		return errInvalidNotification
	}
	user, err := notificationObject(n.payload["user"])
	if err != nil {
		return err
	}
	if err := validateNotificationAddress(user["userId"]); err != nil {
		return err
	}
	if claims.Type == "CONTACT_REMOVED" {
		return validateNotificationAddress(user["targetUserId"])
	}
	if _, ok := user["targetUserId"]; ok {
		return errInvalidNotification
	}
	return nil
}

func (n notificationEnvelope) validateFederation(claims ocmnotification.Claims) error {
	if claims.ResourceType != "federation" || claims.ShareType != "" {
		return errInvalidNotification
	}
	federation, err := notificationObject(n.payload["federation"])
	if err != nil {
		return err
	}
	var id *string
	if json.Unmarshal(federation["federationId"], &id) != nil || id == nil {
		return errInvalidNotification
	}
	for _, field := range []string{"name", "mlsGroupId"} {
		if raw, ok := federation[field]; ok {
			var value *string
			if json.Unmarshal(raw, &value) != nil || value == nil {
				return errInvalidNotification
			}
		}
	}
	if claims.Type != "OCM_SERVER_REMOVED" {
		if *id == "" || strings.Trim(*id, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			return errInvalidNotification
		}
		// Current notices need no URL. A leave notice concerns the verified
		// senderDomain, and an older sender can still include a URL on ADDED.
		if claims.Type == "OCM_SERVER_LEFT" || federation["url"] == nil {
			return nil
		}
	}
	location, err := notificationString(federation["url"])
	if err != nil || strings.ContainsAny(location, "?#") {
		return errInvalidNotification
	}
	u, err := url.Parse(location)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return errInvalidNotification
	}
	if _, err := providerdomain.CanonicalOCMHost(u.Host); err != nil {
		return errInvalidNotification
	}
	return nil
}

func validateNotificationAddress(raw json.RawMessage) error {
	_, err := notificationAddressHost(raw)
	return err
}

func notificationAddressHost(raw json.RawMessage) (string, error) {
	address, err := notificationString(raw)
	if err != nil {
		return "", err
	}
	_, host, err := providerdomain.ParseOCMAddress(address)
	if err != nil {
		return "", errInvalidNotification
	}
	return host, nil
}

func notificationString(raw json.RawMessage) (string, error) {
	var value string
	if json.Unmarshal(raw, &value) != nil || value == "" || hasLoneSurrogate(raw, value) {
		return "", errInvalidNotification
	}
	return value, nil
}

// encoding/json decodes a lone surrogate escape such as \ud800 to U+FFFD, so
// two different identifiers could become one string. raw must be the valid
// JSON string that decoded came from.
func hasLoneSurrogate(raw []byte, decoded string) bool {
	if !strings.ContainsRune(decoded, utf8.RuneError) {
		return false
	}
	// The decoder already checked the escape syntax and the hex digits.
	unit := func(i int) rune {
		v, _ := strconv.ParseUint(string(raw[i+2:i+6]), 16, 16)
		return rune(v)
	}
	for i := 0; i+6 <= len(raw); i++ {
		switch {
		case raw[i] != '\\':
		case raw[i+1] != 'u':
			i++ // skip the escaped byte, which can be a backslash
		case !utf16.IsSurrogate(unit(i)):
			i += 5
		case i+12 <= len(raw) && raw[i+6] == '\\' && raw[i+7] == 'u' &&
			utf16.DecodeRune(unit(i), unit(i+6)) != unicode.ReplacementChar:
			i += 11
		default:
			return true
		}
	}
	return false
}
