//go:build integration

package bootstrap

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/identity"
)

// console_routing_test.go drives the v0.2 console API through the real server:
// a real listener, the real public mux, and routing by Host. The property that
// needs a live server rather than a handler test is CN-003 -- that the
// management API is unreachable through a tunnel domain -- because it is a
// property of the routing layer, not of the handler.

const consoleAPI = "/v1/console/"

func seedConsoleAccount(t *testing.T, ls *liveServer, username, password string) {
	t.Helper()
	if ls.deps.LocalAccounts == nil {
		t.Fatal("local accounts not wired")
	}
	if _, err := ls.deps.LocalAccounts.CreateOrUpdateAccount(
		context.Background(), username, password, username); err != nil {
		t.Fatalf("seed account: %v", err)
	}
}

// CN-003: the console lives on the Control Host. A tunnel domain reaching user
// administration would mean anyone who can publish a tunnel can serve the
// console from their own hostname, and ID-070 draws the same line for the auth
// endpoints.
func TestConsoleAPIIsUnreachableThroughATunnelDomain(t *testing.T) {
	ls := startServer(t, nil)
	seedConsoleAccount(t, ls, "alice", "correct-horse-battery-staple")

	creds := map[string]string{"username": "alice", "password": "correct-horse-battery-staple"}

	// On the Control Host the request reaches the console and succeeds.
	resp, body := ls.do(t, http.MethodPost, consoleAPI+"auth/login", "control.example.com", creds)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("control host: status = %d, want 200 (%s)", resp.StatusCode, body)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}
	if out.TokenType != "Bearer" || out.AccessToken == "" {
		t.Fatalf("login response = %s, want a Bearer access token", body)
	}
	// CN-002: the console token is not a tunnel credential and must not look
	// like one.
	if identity.LooksLikeAPIKey(out.AccessToken) {
		t.Fatal("the console issued a token shaped like an API key (CN-002)")
	}

	// Through a tunnel host the same path is a 404 from the data plane: the
	// console handler is never consulted.
	for _, host := range []string{"demo.tunnel.example.com", "tunnel.example.com"} {
		resp, body := ls.do(t, http.MethodPost, consoleAPI+"auth/login", host, creds)
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("%s: console login succeeded through a tunnel domain (CN-003)", host)
		}
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("%s: status = %d, want 404 or 503 (%s)", host, resp.StatusCode, body)
		}
		if strings.Contains(string(body), "access_token") {
			t.Fatalf("%s: a token was issued through a tunnel domain: %s", host, body)
		}
	}
}

// CN-002 from the other side: a console access token is not a tunnel
// credential. The Control Channel must refuse it.
func TestAConsoleTokenCannotAuthenticateTheControlChannel(t *testing.T) {
	ls := startServer(t, nil)
	seedConsoleAccount(t, ls, "alice", "correct-horse-battery-staple")

	_, body := ls.do(t, http.MethodPost, consoleAPI+"auth/login", "control.example.com",
		map[string]string{"username": "alice", "password": "correct-horse-battery-staple"})
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}

	req, err := http.NewRequest(http.MethodGet, ls.base+"/connect", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Host = "control.example.com"
	req.Header.Set("Authorization", "Bearer "+out.AccessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /connect: %v", err)
	}
	defer resp.Body.Close()
	// WS-002 asserts authentication at the HTTP layer, so an unusable
	// credential is a 401 and never a completed upgrade.
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/connect with a console token = %d, want 401 (CN-002)", resp.StatusCode)
	}
}

// The W1 exit criterion at deployment level: a restart is not a mass
// revocation. The signing key and the session rows both live in the database
// (CN-017), so a token minted before the restart still works after it.
func TestConsoleSessionsSurviveAServerRestart(t *testing.T) {
	dir := t.TempDir()
	withDataDir := func(cfg *config.Config) { cfg.Server.DataDir = dir }

	first := startServer(t, withDataDir)
	seedConsoleAccount(t, first, "alice", "correct-horse-battery-staple")
	_, body := first.do(t, http.MethodPost, consoleAPI+"auth/login", "control.example.com",
		map[string]string{"username": "alice", "password": "correct-horse-battery-staple"})
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}
	first.close()

	second := startServer(t, withDataDir)
	req, err := http.NewRequest(http.MethodGet, second.base+consoleAPI+"me", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Host = "control.example.com"
	req.Header.Set("Authorization", "Bearer "+out.AccessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET me: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me after restart = %d, want 200 -- the restart invalidated a live session (CN-017)", resp.StatusCode)
	}
}

func TestConsoleCanBeTurnedOff(t *testing.T) {
	off := false
	ls := startServer(t, func(cfg *config.Config) { cfg.Console.Enabled = &off })

	if ls.deps.ConsoleSessions != nil {
		t.Error("console sessions were built with console.enabled false")
	}
	resp, body := ls.do(t, http.MethodPost, consoleAPI+"auth/login", "control.example.com",
		map[string]string{"username": "alice", "password": "x"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 with the console disabled (%s)", resp.StatusCode, body)
	}
}

// The auth endpoints and the console are separate path spaces: mounting the
// console must not have moved or shadowed method discovery (CD-004).
func TestConsoleDoesNotShadowTheAuthEndpoints(t *testing.T) {
	ls := startServer(t, nil)

	resp, body := ls.do(t, http.MethodGet, "/v1/auth/device/methods", "control.example.com", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("device methods = %d, want 200 (%s)", resp.StatusCode, body)
	}
}
