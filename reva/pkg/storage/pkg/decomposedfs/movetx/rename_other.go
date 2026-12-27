// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package movetx

func renameNoReplace(_, _ string) error {
	return errNoReplaceUnsupported
}
