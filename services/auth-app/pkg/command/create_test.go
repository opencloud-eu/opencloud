package command

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestCheckExpiration(t *testing.T) {
	tests := []struct {
		expiration time.Duration
		wantErr    bool
	}{
		{expiration: -time.Hour, wantErr: true},
		{expiration: 0, wantErr: true},
		{expiration: time.Millisecond, wantErr: true},
		{expiration: 999 * time.Millisecond, wantErr: true},
		{expiration: time.Second},
		{expiration: 72 * time.Hour},
	}

	for _, tt := range tests {
		t.Run(tt.expiration.String(), func(t *testing.T) {
			err := checkExpiration(tt.expiration)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
