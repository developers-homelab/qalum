package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// stubAuth is an Authenticator that accepts "Bearer good" and rejects others.
type stubAuth struct{ cred *identity.Credential }

func (s *stubAuth) AuthenticateControlChannel(ctx context.Context, r *http.Request) (*identity.Credential, error) {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer good") {
		return s.cred, nil
	}
	return nil, identity.ErrInvalidToken
}

func TestControlChannelRejects401BeforeHandshake(t *testing.T) {
	// WS-002 / R-3: an unauthenticated upgrade appears as HTTP 401, NOT a
	// WebSocket close. We assert by checking the response status *after* the
	// handler writes 401 (no Upgrade header, no 101).
	cred := &identity.Credential{ID: "c1", PrincipalID: "p1"}
	h := newControlChannelHandler(ControlChannelOptions{
		Auth:           &stubAuth{cred: cred},
		KeepaliveEvery: time.Hour, // don't ping in this test
		MissedPongsMax: 3,
	})

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/connect", nil)
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (WS-002)", rr.Code)
	}
	// HTTP 401 must include the correlation id header.
	if id := rr.Header().Get("X-Qalum-Request-Id"); id == "" {
		t.Fatal("missing X-Qalum-Request-Id on 401")
	}
	// Must NOT have attempted the upgrade (no 101).
	if rr.Code == 101 {
		t.Fatal("handler upgraded before auth (R-3)")
	}
}

func TestControlChannelRejectsForeignOrigin(t *testing.T) {
	// WS-006: a foreign Origin with a valid credential is rejected (403). A
	// browser-context Control Channel is not a supported flow.
	cred := &identity.Credential{ID: "c1", PrincipalID: "p1"}
	h := newControlChannelHandler(ControlChannelOptions{
		Auth:           &stubAuth{cred: cred},
		AllowedOrigins: []string{"https://control.example.com"},
		KeepaliveEvery: time.Hour,
	})
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/connect", nil)
	req.Header.Set("Authorization", "Bearer good")
	req.Header.Set("Origin", "https://evil.example.com")
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (WS-006)", rr.Code)
	}
}

func TestControlChannelAllowsAbsentOriginWhenAuthed(t *testing.T) {
	// WS-007: a CLI carries no Origin header; it is permitted subject to WS-002.
	// We can't fully upgrade without a real WebSocket dial, but we assert the
	// handler does not reject at the Origin check (no 403) by using a fake that
	// short-circuits Accept. coder/websocket Accept will fail the upgrade in a
	// httptest.ResponseRecorder context, which is fine — we only assert that we
	// did not return 401 or 403 for the *origin* path.
	cred := &identity.Credential{ID: "c1", PrincipalID: "p1"}
	h := newControlChannelHandler(ControlChannelOptions{
		Auth:           &stubAuth{cred: cred},
		AllowedOrigins: []string{"https://control.example.com"},
		KeepaliveEvery: time.Hour,
	})
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/connect", nil)
	req.Header.Set("Authorization", "Bearer good")
	// No Origin header.
	h.ServeHTTP(rr, req)
	// We expect a non-4xx for the "no origin" case: either an upgrade failure
	// (500-ish, from coder/websocket against ResponseRecorder) or a successful
	// 101. Either way, NOT 401 and NOT 403.
	if rr.Code == http.StatusUnauthorized || rr.Code == http.StatusForbidden {
		t.Fatalf("absent Origin was rejected: status=%d (WS-007)", rr.Code)
	}
}

func TestTunnelRegistryRegistersAndLooksUp(t *testing.T) {
	// S1 in-memory registry; routing expands in S2.
	r := NewTunnelRegistry()
	cred := &identity.Credential{ID: "c1", PrincipalID: "p1"}
	ch := &testS1Channel{credID: "c1"}
	r.RegisterChannel(cred, ch)
	if !r.HasChannel("c1") {
		t.Fatal("registry does not see registered channel")
	}
	r.UnregisterChannel("c1")
	if r.HasChannel("c1") {
		t.Fatal("registry still sees unregistered channel")
	}
}

type testS1Channel struct {
	credID string
	closed []identity.CloseReason
}

func (c *testS1Channel) CredentialID() string { return c.credID }
func (c *testS1Channel) Close(r identity.CloseReason) {
	c.closed = append(c.closed, r)
}

var _ context.Context
