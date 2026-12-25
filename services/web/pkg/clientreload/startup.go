// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package clientreload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/opencloud-eu/opencloud/services/web/pkg/config"
)

// _announcedKey is the key under which the fingerprint the web clients were last told about is kept.
const _announcedKey = "client-reload.announced"

// Fingerprint identifies a web configuration and version. Page covers everything a web client
// only applies when it loads the page, Config covers the options it applies at any time.
type Fingerprint struct {
	Page   string `json:"page"`
	Config string `json:"config"`
}

// NewFingerprint returns the fingerprint of the given configuration and web version. coreIndex
// is the index.html of the web core assets: it references the bundle files by their hashed
// names, so it changes with every web build. The announcement is left out, because it changes
// at runtime and has its own event.
func NewFingerprint(cfg *config.Config, version string, coreIndex []byte) (Fingerprint, error) {
	wc := cfg.Web.Config

	page, err := hash(struct {
		Version       string
		CoreIndex     []byte
		ThemeServer   string
		ThemePath     string
		Server        string
		Theme         string
		OpenIDConnect config.OIDC
		Apps          []string
		Applications  []config.Application
		ExternalApps  []config.ExternalApp
		Styles        []config.CustomStyle
		Scripts       []config.CustomScript
		Translations  []config.CustomTranslation
	}{
		Version:       version,
		CoreIndex:     coreIndex,
		ThemeServer:   cfg.Web.ThemeServer,
		ThemePath:     cfg.Web.ThemePath,
		Server:        wc.Server,
		Theme:         wc.Theme,
		OpenIDConnect: wc.OpenIDConnect,
		Apps:          wc.Apps,
		Applications:  wc.Applications,
		ExternalApps:  wc.ExternalApps,
		Styles:        wc.Styles,
		Scripts:       wc.Scripts,
		Translations:  wc.Translations,
	})
	if err != nil {
		return Fingerprint{}, err
	}

	options := wc.Options
	options.Announcement = nil
	opts, err := hash(options)
	if err != nil {
		return Fingerprint{}, err
	}

	return Fingerprint{Page: page, Config: opts}, nil
}

func hash(v any) (string, error) {
	// encoding/json sorts map keys, so the result is stable
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// Changed compares the given fingerprint with the one the web clients were last told about,
// stores it and returns the mode the clients need to apply the change. It returns false when
// nothing has changed, on the first start, or when another replica of the web service has
// already stored the same change, so that only one replica sends the event.
func Changed(ctx context.Context, kv jetstream.KeyValue, fp Fingerprint) (Mode, bool, error) {
	change, err := Announce(ctx, kv, fp)
	if err != nil || change == nil {
		return "", false, err
	}
	return change.Mode, true, nil
}

// Change is a change of the fingerprint the web clients were last told about, stored by this
// replica, which now has to send the event.
type Change struct {
	Mode     Mode
	previous []byte
	revision uint64
}

// Revert puts the previous fingerprint back, e.g. because the event couldn't be sent, so that the
// next check finds the change again and retries. If another replica stored a fingerprint in the
// meantime, it keeps that one.
func (c *Change) Revert(ctx context.Context, kv jetstream.KeyValue) error {
	if _, err := kv.Update(ctx, _announcedKey, c.previous, c.revision); err != nil && !errors.Is(err, jetstream.ErrKeyRevisionMismatch) {
		return err
	}
	return nil
}

// Announce is Changed, but returns the change, so that it can be reverted. It returns nil when
// there is nothing to announce.
func Announce(ctx context.Context, kv jetstream.KeyValue, fp Fingerprint) (*Change, error) {
	value, err := json.Marshal(fp)
	if err != nil {
		return nil, err
	}

	entry, err := kv.Get(ctx, _announcedKey)
	switch {
	case errors.Is(err, jetstream.ErrKeyNotFound):
		// first start with this feature: there is nothing to compare with
		if _, err := kv.Create(ctx, _announcedKey, value); err != nil && !errors.Is(err, jetstream.ErrKeyExists) {
			return nil, err
		}
		return nil, nil
	case err != nil:
		return nil, err
	}

	var previous Fingerprint
	if err := json.Unmarshal(entry.Value(), &previous); err != nil {
		// an unreadable value is replaced; reloading the page is the safe choice
		previous = Fingerprint{}
	}
	if previous == fp {
		return nil, nil
	}

	revision, err := kv.Update(ctx, _announcedKey, value, entry.Revision())
	if err != nil {
		if errors.Is(err, jetstream.ErrKeyRevisionMismatch) {
			// another replica was faster and sends the event
			return nil, nil
		}
		return nil, err
	}

	change := &Change{Mode: ModeConfig, previous: entry.Value(), revision: revision}
	if previous.Page != fp.Page {
		change.Mode = ModePage
	}
	return change, nil
}
