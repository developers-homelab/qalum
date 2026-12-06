//go:build integration

package server

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/developers-homelab/qalum/internal/identity"
)

// TestControlChannelUpgradeDial exercises a full upgrade over httptest so we
// assert WS-002 is implemented at the protocol layer (a dial without a good
// Authorization header fails with HTTP 401, not a WebSocket close).
func TestControlChannelUpgradeDial(t *testing.T) {
	cred := &identity.Credential{ID: "c1", PrincipalID: "p1"}
	h := newControlChannelHandler(ControlChannelOptions{
		Auth:           &stubAuth{cred: cred},
		AllowedOrigins: []string{},
		KeepaliveEvery: time.Hour,
		MissedPongsMax: 3,
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/connect"
	// Dial without auth → expect HTTP error (not a successful upgrade).
	_, _, err := websocket.Dial(context.Background(), url, nil)
	if err == nil {
		t.Fatal("dial without auth succeeded — WS-002 broken")
	}
	// The dial error should mention 401 (coder/websocket surfaces status).
	if !strings.Contains(err.Error(), "401") {
		// Some clients surface "unexpected response"; accept either.
		if !strings.Contains(strings.ToLower(err.Error()), "401") && !strings.Contains(strings.ToLower(err.Error()), "unauthor") {
			t.Fatalf("dial error = %v, want something about 401", err)
		}
	}
}

// readUntilClosed is a wire loop that serves until the client goes, as the
// real one does.
type readUntilClosed struct{}

func (readUntilClosed) Serve(ctx context.Context, conn *websocket.Conn, cred *identity.Credential, logger *slog.Logger) error {
	for {
		if _, _, err := conn.Read(ctx); err != nil {
			return err
		}
	}
}

func TestTheHandlerReturnsWhenTheClientGoes(t *testing.T) {
	// The wire loop ended the moment the client closed, and released the
	// prefix -- but the handler then waited for the supervisor to miss
	// MissedPongsMax pings before returning. With the defaults that is about
	// 90 seconds after every disconnect, during which the channel stayed in
	// the ChannelMap, in qalum_active_channels and out of the log
	// (docs/qc/2026-08-26-capacity.md F-1; seen again on 2026-11-03 with real
	// binaries after qalum daemon stop).
	cred := &identity.Credential{ID: "c1", PrincipalID: "p1"}
	channels := identity.NewMemoryChannelMap()
	h := newControlChannelHandler(ControlChannelOptions{
		Auth:           &stubAuth{cred: cred},
		KeepaliveEvery: time.Hour, // missed pongs cannot be what ends it
		MissedPongsMax: 3,
		ChannelMap:     channels,
		WireHandler:    readUntilClosed{},
	})
	returned := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r)
		close(returned)
	}))
	defer srv.Close()

	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/connect"
	c, _, err := websocket.Dial(context.Background(), url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer good"}},
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	_ = c.Close(websocket.StatusNormalClosure, "bye")

	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("the control channel handler was still running 2s after its client closed")
	}
}
