//go:build integration

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/developers-homelab/qalum/internal/identity"
)

// control_channel_extra_test.go covers §6: the upgrade contract (WS-001,
// WS-002, WS-006, WS-007), liveness supervision (WS-003, WS-004, CLI-001),
// and revocation-driven closure (ID-034, ID-035).

func controlOpts(mutate func(*ControlChannelOptions)) ControlChannelOptions {
	cred := &identity.Credential{ID: "c1", PrincipalID: "p1"}
	opts := ControlChannelOptions{
		Auth:           &stubAuth{cred: cred},
		AllowedOrigins: []string{"https://control.example.com"},
		KeepaliveEvery: 50 * time.Millisecond,
		PongTimeout:    50 * time.Millisecond,
		MissedPongsMax: 3,
		ChannelMap:     identity.NewMemoryChannelMap(),
		Logger:         quietLogger(),
	}
	if mutate != nil {
		mutate(&opts)
	}
	return opts
}

func controlServer(t *testing.T, opts ControlChannelOptions) string {
	t.Helper()
	srv := httptest.NewServer(newControlChannelHandler(opts))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/connect"
}

func dial(t *testing.T, url string, headers http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: headers})
}

func authHeader() http.Header {
	return http.Header{"Authorization": {"Bearer good"}}
}

// --- WS-001/WS-002/WS-007: the upgrade ---

func TestAuthenticatedUpgradeSucceedsWithNoOrigin(t *testing.T) {
	// WS-007: a CLI sends no Origin, and that is the normal case.
	url := controlServer(t, controlOpts(nil))
	c, _, err := dial(t, url, authHeader())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	c.Close(websocket.StatusNormalClosure, "bye")
}

func TestUnauthenticatedUpgradeIsRefusedBeforeTheHandshake(t *testing.T) {
	// WS-002: reject with HTTP 401 before completing the handshake. Accepting
	// and then closing with a WebSocket status obscures the failure from
	// HTTP-layer observability.
	url := controlServer(t, controlOpts(nil))
	_, resp, err := dial(t, url, nil)
	if err == nil {
		t.Fatal("an unauthenticated dial upgraded")
	}
	if resp == nil {
		t.Fatal("no HTTP response; the failure is invisible at the HTTP layer (WS-002)")
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (WS-002)", resp.StatusCode)
	}
}

func TestRejectedUpgradeCarriesACorrelationID(t *testing.T) {
	// OBS-004/ERR-003: a rejected upgrade is still a public request.
	url := controlServer(t, controlOpts(nil))
	_, resp, _ := dial(t, url, nil)
	if resp == nil {
		t.Fatal("no HTTP response")
	}
	if resp.Header.Get("X-Qalum-Request-Id") == "" {
		t.Fatal("no X-Qalum-Request-Id on a 401 upgrade rejection")
	}
}

func TestForeignOriginIsRefusedWith403(t *testing.T) {
	// WS-006: a Control Channel initiated from a browser context is not a
	// supported flow; permitting it enables cross-site WebSocket hijacking.
	url := controlServer(t, controlOpts(nil))
	h := authHeader()
	h.Set("Origin", "https://evil.example.com")

	_, resp, err := dial(t, url, h)
	if err == nil {
		t.Fatal("a foreign Origin upgraded")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("status = %d, want 403 (WS-006)", code)
	}
}

func TestAllowlistedOriginIsAccepted(t *testing.T) {
	url := controlServer(t, controlOpts(nil))
	h := authHeader()
	h.Set("Origin", "https://control.example.com")

	c, _, err := dial(t, url, h)
	if err != nil {
		t.Fatalf("an allowlisted Origin was refused: %v", err)
	}
	c.Close(websocket.StatusNormalClosure, "bye")
}

func TestEmptyAllowlistRefusesEveryOrigin(t *testing.T) {
	// WS-006's allowlist is explicit: with none configured, any browser origin
	// is refused while a CLI (no Origin) still connects.
	url := controlServer(t, controlOpts(func(o *ControlChannelOptions) {
		o.AllowedOrigins = nil
	}))
	h := authHeader()
	h.Set("Origin", "https://control.example.com")
	if _, _, err := dial(t, url, h); err == nil {
		t.Fatal("an Origin was accepted with an empty allowlist")
	}

	c, _, err := dial(t, url, authHeader())
	if err != nil {
		t.Fatalf("a CLI dial with no Origin was refused: %v", err)
	}
	c.Close(websocket.StatusNormalClosure, "bye")
}

func TestChannelIsClosedAfterMissedPongs(t *testing.T) {
	// WS-004: the server MUST close a Control Channel after 3 consecutive
	// missed pongs and treat its tunnels as unavailable from that moment.
	// A client that stops reading stops answering pings.
	cm := identity.NewMemoryChannelMap()
	url := controlServer(t, controlOpts(func(o *ControlChannelOptions) {
		o.ChannelMap = cm
		o.KeepaliveEvery = 20 * time.Millisecond
		o.PongTimeout = 20 * time.Millisecond
		o.MissedPongsMax = 3
	}))

	c, _, err := dial(t, url, authHeader())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	// Never read: the pong is answered by the read loop, so this simulates a
	// client whose path has silently dropped.
	defer c.CloseNow()

	// The channel should be torn down within a few keepalive intervals.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		_, _, readErr := c.Read(ctx)
		cancel()
		if readErr != nil && !strings.Contains(readErr.Error(), "context deadline") {
			return // the server closed the channel
		}
	}
	t.Fatal("the channel survived well past 3 missed keepalive intervals (WS-004)")
}

// --- ID-034/ID-035: revocation closes live channels ---

func TestRevocationClosesTheLiveChannelWithADistinguishableCode(t *testing.T) {
	// ID-034: checking only at handshake would make revocation ineffective for
	// exactly the sessions that matter. ID-035: the close code must be
	// distinguishable from transport failure so the client stops retrying.
	cm := identity.NewMemoryChannelMap()
	url := controlServer(t, controlOpts(func(o *ControlChannelOptions) {
		o.ChannelMap = cm
		o.KeepaliveEvery = time.Hour // keep the supervisor out of the way
	}))

	c, _, err := dial(t, url, authHeader())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.CloseNow()

	// Let the handler register the channel.
	time.Sleep(100 * time.Millisecond)
	cm.CloseByCredential("c1", identity.CloseReasonRevoked)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _, readErr := c.Read(ctx)
	if readErr == nil {
		t.Fatal("the channel stayed open after its credential was revoked (ID-034)")
	}
	status := websocket.CloseStatus(readErr)
	if status == -1 {
		t.Fatalf("close was not a protocol close (%v); the client cannot tell revocation from a transport fault (ID-035)", readErr)
	}
	if status == websocket.StatusNormalClosure || status == websocket.StatusAbnormalClosure {
		t.Fatalf("close status = %v, want one distinguishable from a normal or transport close (ID-035)", status)
	}
}

func TestShutdownClosesChannelsWithAGoingAwayCode(t *testing.T) {
	// SC-005: close with a code indicating restart so clients reconnect
	// promptly rather than entering the terminal failed state.
	cm := identity.NewMemoryChannelMap()
	url := controlServer(t, controlOpts(func(o *ControlChannelOptions) {
		o.ChannelMap = cm
		o.KeepaliveEvery = time.Hour
	}))

	c, _, err := dial(t, url, authHeader())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.CloseNow()
	time.Sleep(100 * time.Millisecond)
	cm.CloseAll(identity.CloseReasonShutdown)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _, readErr := c.Read(ctx)
	if readErr == nil {
		t.Fatal("the channel stayed open through shutdown")
	}
	if got := websocket.CloseStatus(readErr); got != websocket.StatusGoingAway {
		t.Fatalf("close status = %v, want StatusGoingAway (SC-005)", got)
	}
}

func TestChannelIsUnregisteredOnDisconnect(t *testing.T) {
	// A stale entry would let revocation target a channel that is already gone
	// and, worse, leave a dead channel resolvable for forwarding.
	cm := identity.NewMemoryChannelMap()
	url := controlServer(t, controlOpts(func(o *ControlChannelOptions) {
		o.ChannelMap = cm
		o.KeepaliveEvery = time.Hour
	}))

	c, _, err := dial(t, url, authHeader())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	c.Close(websocket.StatusNormalClosure, "bye")
	time.Sleep(300 * time.Millisecond)

	// Closing an unregistered credential must be a no-op rather than a panic.
	cm.CloseByCredential("c1", identity.CloseReasonRevoked)
}
