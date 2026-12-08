//go:build integration

package client

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/exposure"
	"github.com/developers-homelab/qalum/internal/server/transport/edge"
)

// stubVerifier accepts a fixed API key bearer token for CLI end-to-end tests.
type stubVerifier struct {
	principal accesscontracts.TunnelPrincipal
}

func (s *stubVerifier) VerifyAPIKey(_ context.Context, bearerToken string) (accesscontracts.TunnelPrincipal, error) {
	if strings.HasPrefix(bearerToken, "good") {
		return s.principal, nil
	}
	return accesscontracts.TunnelPrincipal{}, accesscontracts.ErrUnauthorized
}

func (s *stubVerifier) VerifyDeviceKeyChallenge(context.Context, accesscontracts.SignedRequest) (accesscontracts.TunnelPrincipal, error) {
	return accesscontracts.TunnelPrincipal{}, accesscontracts.ErrUnauthorized
}

func (s *stubVerifier) VerifyDeviceKeyHTTPRequest(context.Context, accesscontracts.SignedRequest) (accesscontracts.TunnelPrincipal, accesscontracts.Account, error) {
	return accesscontracts.TunnelPrincipal{}, accesscontracts.Account{}, accesscontracts.ErrUnauthorized
}

func (s *stubVerifier) VerifyOwnerActive(context.Context, string) (accesscontracts.Account, error) {
	return accesscontracts.Account{ID: s.principal.PrincipalID, Status: accesscontracts.StatusActive}, nil
}

func (s *stubVerifier) PermissionsOf(context.Context, string) (map[string]bool, error) {
	return map[string]bool{foundation.PermTunnelsRead: true}, nil
}

func (s *stubVerifier) GetDeviceKey(context.Context, string) (accesscontracts.DeviceKey, error) {
	return accesscontracts.DeviceKey{}, accesscontracts.ErrNotFound
}

// tunnelTestbed wires an upstream, an in-process panGOlin edge server with
// modules/exposure, and a real CLI client -- then returns the public URL.
func tunnelTestbed(t testing.TB, upstreamHandler http.Handler) string {
	t.Helper()

	upstream := httptest.NewServer(upstreamHandler)
	t.Cleanup(upstream.Close)
	upPort := strings.TrimPrefix(strings.Split(upstream.URL, ":")[2], "//")
	upstreamPort, _ := atoi(upPort)

	cfg := config.Default()
	cfg.Control.Host = "control.example.com"
	cfg.Domains = []config.DomainConfig{
		{ID: "default", Host: "tunnel.example.com", Default: true},
	}
	cfg.Tunnels.GracePeriod = time.Minute
	cfg.Tunnels.RandomFallback = false

	verifier := &stubVerifier{
		principal: accesscontracts.TunnelPrincipal{
			PrincipalID:    "principal-e2e",
			Username:       "e2e",
			DisplayName:    "E2E User",
			CredentialID:   "cred-e2e",
			CredentialKind: "api_key",
		},
	}
	stack := &foundation.Stack{
		Config: cfg,
		Events: foundation.NewEventBus(),
		Clock:  func() time.Time { return time.Now().UTC() },
	}
	expPort, livePort := exposure.WireDirect(stack, verifier, nil)
	channels := edge.NewChannelMux()
	dp := &edge.DataPlane{
		Live:         livePort,
		Channels:     channels,
		RespHeaderTO: 30 * time.Second,
		Logger:       slog.Default(),
	}

	edgeSrv, err := edge.New(cfg, slog.Default())
	if err != nil {
		t.Fatalf("edge.New: %v", err)
	}
	edgeSrv.SetDataPlane(dp)
	edgeSrv.SetControlChannel(edge.ControlChannelOptions{
		Verifier: verifier,
		Exposure: expPort,
		Channels: channels,
		Logger:   slog.Default(),
	})

	srv := httptest.NewUnstartedServer(edgeSrv.PublicHandler())
	srv.EnableHTTP2 = false
	srv.Start()
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		err := DialAndRun(ctx, ConnectOptions{
			ServerURL:       srv.URL,
			Token:           "good",
			Upstream:        Upstream{Port: upstreamPort, Protocol: "http"},
			RequestedPrefix: "demo",
			AcceptRandom:    false,
		})
		if err != nil && !strings.Contains(strings.ToLower(err.Error()), "closed") && err != errPrefixRefused && ctx.Err() == nil {
			t.Logf("client ended: %v", err)
		}
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if live, ok := livePort.Serveable("demo"); ok && live {
			return srv.URL
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("tunnel prefix demo did not become live within deadline")
	return srv.URL
}

// TestConnectEndToEnd opens a server, dials the Control Channel, registers a
// prefix, and serves a public GET through the tunnel to a local upstream.
func TestConnectEndToEnd(t *testing.T) {
	base := tunnelTestbed(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("hello from upstream @ " + r.URL.Path))
	}))

	req, _ := http.NewRequest(http.MethodGet, base+"/hello", nil)
	req.Host = "demo.tunnel.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("public GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "hello from upstream") {
		t.Fatalf("expected proxied body, got %d: %s", resp.StatusCode, body)
	}
}

func atoi(s string) (int, error) {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("not int: %s", s)
		}
		n = n*10 + int(c-'0')
	}
	return n, nil
}

func TestLargeResponseSurvivesTheTunnel(t *testing.T) {
	// LIM-002: 1 MiB response must survive WebSocket frame chunking.
	const size = 1 << 20
	base := tunnelTestbed(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(bytes.Repeat([]byte("y"), size))
	}))

	req, _ := http.NewRequest(http.MethodGet, base+"/big", nil)
	req.Host = "demo.tunnel.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if len(body) != size {
		t.Fatalf("got %d bytes, want %d", len(body), size)
	}
}

func TestLargeUploadSurvivesTheTunnel(t *testing.T) {
	// LIM-002: 1 MiB upload must survive WebSocket frame chunking.
	const size = 1 << 20
	base := tunnelTestbed(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		_, _ = fmt.Fprintf(w, "received %d", n)
	}))

	req, _ := http.NewRequest(http.MethodPost, base+"/upload", bytes.NewReader(bytes.Repeat([]byte("z"), size)))
	req.Host = "demo.tunnel.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", resp.StatusCode, body)
	}
	if want := fmt.Sprintf("received %d", size); string(body) != want {
		t.Fatalf("upstream saw %q, want %q", body, want)
	}
}
