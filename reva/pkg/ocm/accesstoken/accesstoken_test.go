// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package accesstoken

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/reva/pkg/sharedconf"
)

func TestToken(t *testing.T) {
	require.NoError(t, sharedconf.Decode(map[string]any{"jwt_secret": "x"}))
	synctest.Test(t, func(t *testing.T) {
		token, err := New("42", "s3cret")
		require.NoError(t, err)
		require.True(t, Is(token))

		time.Sleep(Lifetime - time.Second)
		share, err := Open(token)
		require.NoError(t, err)
		require.Equal(t, "s3cret", share.Secret)
		time.Sleep(time.Second)
		_, err = Open(token)
		require.ErrorContains(t, err, "expired")
	})
}
