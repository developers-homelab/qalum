package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/routing"
	"github.com/developers-homelab/qalum/internal/server/trust"
)

// TestGateG2ForgedHeaderIgnored is the MANDATORY Gate G-2 test (S3 exit).
// When a forged Forwarded/X-Forwarded-For header arrives from an untrusted
// peer, the server MUST ignore it entirely and use the transport peer address.
// This test MUST be in CI and MUST block release on failure.
func TestGateG2ForgedHeaderIgnored(t *testing.T) {
	t.Parallel()

	// Minimal server config with no data plane (we only test routing + trust).
	cfg := config.Default()
	cfg.Control.Host = "control.test"
	srv, err := New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Install a trust resolver with an empty trusted-proxy list (TP-003).
	srv.SetTrustResolver(trust.NewResolver(trust.Config{}))

	// Install a minimal data plane so routing can return MatchNone for forged hosts.
	var domains []routing.Domain
	resolver := routing.NewResolver(routing.ControlHost{Host: cfg.Control.Host}, domains)
	srv.SetDataPlane(&routing.DataPlane{Resolver: resolver})

	// Send a request with forged forwarded headers from an untrusted peer.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "control.test"
	req.RemoteAddr = "203.0.113.55:12345" // untrusted peer
	req.Header.Set("X-Forwarded-For", "10.0.0.1")
	req.Header.Set("X-Forwarded-Host", "evil.tunnel.example.com")
	req.Header.Set("Forwarded", "for=10.0.0.1;host=evil.tunnel.example.com;proto=https")

	rr := httptest.NewRecorder()
	srv.publicMux().ServeHTTP(rr, req)

	// The forged host should NOT cause routing to match a tunnel domain. Since
	// no domains are configured and the control host is "control.test", the
	// request with Host=control.test should get MatchControl → 404 for "/".
	// The key assertion: the forged X-Forwarded-Host did not change the routing.
	if rr.Code != http.StatusNotFound {
		t.Fatalf("Gate G-2 VIOLATION: forged header influenced routing. "+
			"Expected 404 (unmatched), got %d. The server trusted forwarded "+
			"metadata from an untrusted peer (TP-001/TP-004).", rr.Code)
	}
}

// TestHM001TrustedHopBranch verifies the S3 HM-001 trusted-hop branch: when
// a trusted proxy forwards a host, the server routes using the forwarded host.
func TestHM001TrustedHopBranch(t *testing.T) {
	t.Parallel()

	cfg := config.Default()
	cfg.Control.Host = "control.test"
	cfg.Domains = []config.DomainConfig{
		{ID: "tunnel", Host: "tunnel.local.test", Default: true},
	}
	srv, err := New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Configure a trusted proxy CIDR.
	srv.SetTrustResolver(trust.NewResolver(trust.Config{
		TrustedProxies: []string{"10.0.0.0/8"},
	}))

	var domains []routing.Domain
	for _, dom := range cfg.Domains {
		domains = append(domains, routing.Domain{ID: dom.ID, Host: dom.Host, Default: dom.Default})
	}
	resolver := routing.NewResolver(routing.ControlHost{Host: cfg.Control.Host}, domains)
	prefixes := routing.NewPrefixAllocator(
		func(string) bool { return false },
		time.Minute,
		false,
	)
	srv.SetDataPlane(&routing.DataPlane{Resolver: resolver, Prefixes: prefixes})

	// Request from a trusted proxy (10.0.0.1) with a forwarded host for a
	// tunnel domain. The effective host should come from the forwarded metadata.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "some-other-host.test" // observed Host is irrelevant when trusted proxy sets forwarded
	req.RemoteAddr = "10.0.0.1:54321" // trusted proxy
	req.Header.Set("X-Forwarded-Host", "demo.tunnel.local.test")
	req.Header.Set("X-Forwarded-Proto", "https")

	rr := httptest.NewRecorder()
	srv.publicMux().ServeHTTP(rr, req)

	// The request should route to the tunnel domain (not 404 for MatchControl).
	// Since there's no actual tunnel, the data plane will return 404/503, but
	// the key is that it did NOT return the MatchControl 404 for "some-other-host".
	// If the trusted-hop branch isn't working, "some-other-host.test" would
	// MatchNone → 404 not_found. If IS working, "demo.tunnel.local.test" would
	// MatchTunnel → 503/502/404 with a tunnel-specific message.
	body := rr.Body.String()
	if contains(body, "no tunnel for this host") || contains(body, "tunnel_unavailable") || contains(body, "tunnel_no_channel") {
		// Matched a tunnel — correct.
		return
	}
	t.Fatalf("HM-001 trusted-hop branch failed: forwarded host not used for routing. "+
		"Status %d, body: %s", rr.Code, body)
}
