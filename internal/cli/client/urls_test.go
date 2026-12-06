package client

import "testing"

// The Control Channel URL builder moved here from the connect command when both
// the daemon and the CLI needed the same answer; these tests came with it. Two
// copies would drift, and the first symptom would be one path dialling a
// different scheme than the other against the same server.

func TestServerURLDefaultsToWSSForABareHost(t *testing.T) {
	// Public deployments are TLS-only, so a bare authority means wss.
	if got := ServerURL("control.example.com"); got != "wss://control.example.com/connect" {
		t.Fatalf("serverURL = %q", got)
	}
}

func TestServerURLMapsHTTPToWS(t *testing.T) {
	// Local development runs over plain HTTP.
	if got := ServerURL("http://127.0.0.1:18080"); got != "ws://127.0.0.1:18080/connect" {
		t.Fatalf("serverURL = %q", got)
	}
}

func TestServerURLMapsHTTPSToWSS(t *testing.T) {
	if got := ServerURL("https://control.example.com"); got != "wss://control.example.com/connect" {
		t.Fatalf("serverURL = %q", got)
	}
}

func TestServerURLTrimsSurroundingSpace(t *testing.T) {
	if got := ServerURL("  control.example.com  "); got != "wss://control.example.com/connect" {
		t.Fatalf("serverURL = %q", got)
	}
}

func TestServerURLOnAnEmptyHost(t *testing.T) {
	if got := ServerURL(""); got != "" {
		t.Fatalf("serverURL = %q, want empty", got)
	}
	if got := ServerURL("   "); got != "" {
		t.Fatalf("serverURL = %q, want empty", got)
	}
}

func TestServerURLTargetsTheConnectEndpoint(t *testing.T) {
	// WS-001: the Control Channel lives at /connect on the Control Host.
	for _, host := range []string{"control.example.com", "http://127.0.0.1:8080", "https://control.example.com"} {
		if got := ServerURL(host); got[len(got)-len("/connect"):] != "/connect" {
			t.Errorf("ServerURL(%q) = %q, want it to end in /connect", host, got)
		}
	}
}

// --- orDefault ---

func TestPublicURLAssumesTLS(t *testing.T) {
	// HH-003: the public authority comes from the server. It is reached over
	// TLS, and the bare host the server states carries no scheme.
	if got := PublicURL("demo.tunnel.example.com"); got != "https://demo.tunnel.example.com" {
		t.Fatalf("PublicURL = %q", got)
	}
}

func TestPublicURLLeavesAFullURLAlone(t *testing.T) {
	// A server that states a full URL has already decided the scheme, and
	// prefixing another one would produce https://http://...
	const in = "http://localhost:18080"
	if got := PublicURL(in); got != in {
		t.Fatalf("PublicURL = %q, want it unchanged", got)
	}
}

func TestPublicURLOnAnEmptyHost(t *testing.T) {
	// Before the alloc frame arrives there is no authority to name, and
	// inventing one would point the caller at their own loopback.
	if got := PublicURL(""); got != "" {
		t.Fatalf("PublicURL = %q, want empty", got)
	}
}
