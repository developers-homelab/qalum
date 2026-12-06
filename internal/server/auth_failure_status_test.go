package server

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

func TestAControlChannelUpgradeTheServerCannotCheckIsA503(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{fmt.Errorf("consume challenge: %w: connection refused", identity.ErrUnavailable), http.StatusServiceUnavailable, "unavailable"},
		{identity.ErrUnknownChallenge, http.StatusConflict, "challenge_expired"},
		{identity.ErrRevoked, http.StatusForbidden, "revoked"},
		{identity.ErrInvalidToken, http.StatusUnauthorized, "unauthorized"},
	} {
		status, code := authFailureStatus(tc.err)
		if status != tc.status || code != tc.code {
			t.Errorf("authFailureStatus(%v) = %d %s, want %d %s", tc.err, status, code, tc.status, tc.code)
		}
	}
}
