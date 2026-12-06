package trust

import (
	"net/http"
	"testing"
)

func TestResolverUntrustedPeerIgnoresForwarded(t *testing.T) {
	// TP-004: when the immediate peer is not a trusted hop, all forwarded
	// metadata is ignored and the transport peer is used.
	r := NewResolver(Config{
		TrustedProxies: []string{"10.0.0.0/8"},
	})
	req := httptestRequest("203.0.113.5:1234", map[string]string{
		"X-Forwarded-For":   "10.0.0.1",
		"X-Forwarded-Proto": "https",
	})
	info := r.Resolve(req)
	if info.ClientIP != "203.0.113.5" {
		t.Fatalf("expected transport peer 203.0.113.5, got %s (TP-001/TP-004)", info.ClientIP)
	}
	if info.Scheme != "http" {
		t.Fatalf("expected http (untrusted proto ignored), got %s", info.Scheme)
	}
}

func TestResolverTrustedPeerUsesForwarded(t *testing.T) {
	// TP-001/TP-014: trusted peer's forwarded metadata IS used.
	r := NewResolver(Config{
		TrustedProxies: []string{"10.0.0.0/8"},
	})
	req := httptestRequest("10.0.0.1:54321", map[string]string{
		"X-Forwarded-For":   "203.0.113.99",
		"X-Forwarded-Proto": "https",
		"X-Forwarded-Host":  "app.tunnel.example.com",
	})
	info := r.Resolve(req)
	if info.ClientIP != "203.0.113.99" {
		t.Fatalf("expected 203.0.113.99, got %s (TP-014)", info.ClientIP)
	}
	if info.Scheme != "https" {
		t.Fatalf("expected https, got %s (TP-015)", info.Scheme)
	}
	if info.Host != "app.tunnel.example.com" {
		t.Fatalf("expected app.tunnel.example.com, got %s", info.Host)
	}
}

func TestResolverForwardedPreferredOverLegacy(t *testing.T) {
	// TP-005: Forwarded (RFC 7239) preferred over X-Forwarded-*.
	r := NewResolver(Config{
		TrustedProxies: []string{"10.0.0.0/8"},
	})
	req := httptestRequest("10.0.0.1:54321", map[string]string{
		"Forwarded":       "for=203.0.113.50;proto=https;host=real.example.com",
		"X-Forwarded-For": "198.51.100.1",
	})
	info := r.Resolve(req)
	if info.ClientIP != "203.0.113.50" {
		t.Fatalf("expected 203.0.113.50 from Forwarded, got %s (TP-005)", info.ClientIP)
	}
	if info.Scheme != "https" {
		t.Fatalf("expected https from Forwarded, got %s", info.Scheme)
	}
	if info.Host != "real.example.com" {
		t.Fatalf("expected real.example.com from Forwarded, got %s", info.Host)
	}
}

func TestResolverRightToLeftChainWalk(t *testing.T) {
	// TP-006: walk right-to-left, discarding trusted hops, selecting first
	// non-trusted entry.
	r := NewResolver(Config{
		TrustedProxies: []string{"10.0.0.0/8", "172.16.0.0/12"},
	})
	req := httptestRequest("10.0.0.1:54321", map[string]string{
		"X-Forwarded-For": "203.0.113.99, 172.16.0.1, 10.0.0.2",
	})
	info := r.Resolve(req)
	// Right-to-left: 10.0.0.2 (trusted, skip), 172.16.0.1 (trusted, skip),
	// 203.0.113.99 (non-trusted, select).
	if info.ClientIP != "203.0.113.99" {
		t.Fatalf("expected 203.0.113.99 (right-to-left walk), got %s (TP-006)", info.ClientIP)
	}
}

func TestResolverIPv6BracketedPort(t *testing.T) {
	// TP-010: IPv6 including bracketed port forms.
	r := NewResolver(Config{
		TrustedProxies: []string{"2001:db8::/32"},
	})
	req := httptestRequest("[2001:db8::1]:54321", map[string]string{
		"Forwarded": "for=[2606:4700::1]:443;proto=https",
	})
	info := r.Resolve(req)
	if info.ClientIP != "2606:4700::1" {
		t.Fatalf("expected 2606:4700::1 (TP-010 IPv6), got %s", info.ClientIP)
	}
	if info.Scheme != "https" {
		t.Fatalf("expected https, got %s", info.Scheme)
	}
}

func TestResolverMalformedEntryDiscardedNotRejected(t *testing.T) {
	// TP-009: discard malformed entries, don't reject the request.
	r := NewResolver(Config{
		TrustedProxies: []string{"10.0.0.0/8"},
	})
	req := httptestRequest("10.0.0.1:54321", map[string]string{
		"X-Forwarded-For": "203.0.113.99, , garbage",
	})
	info := r.Resolve(req)
	if info.ClientIP != "203.0.113.99" {
		t.Fatalf("expected 203.0.113.99 (malformed discarded), got %s (TP-009)", info.ClientIP)
	}
}

func TestStripForwardedRemovesAllMetadata(t *testing.T) {
	// TP-004 + HH-001: strip forwarded metadata + X-Qalum-* reserved headers.
	h := http.Header{}
	h.Set("X-Forwarded-For", "1.2.3.4")
	h.Set("X-Forwarded-Proto", "https")
	h.Set("X-Qalum-Request-Id", "abc123")
	h.Set("X-Qalum-Custom", "test")
	h.Set("Normal-Header", "keep")
	StripForwarded(h)
	if h.Get("X-Forwarded-For") != "" {
		t.Fatal("X-Forwarded-For should be stripped")
	}
	if h.Get("X-Forwarded-Proto") != "" {
		t.Fatal("X-Forwarded-Proto should be stripped")
	}
	if h.Get("X-Qalum-Request-Id") != "" {
		t.Fatal("X-Qalum-Request-Id should be stripped (HH-001)")
	}
	if h.Get("X-Qalum-Custom") != "" {
		t.Fatal("X-Qalum-Custom should be stripped (HH-001)")
	}
	if h.Get("Normal-Header") != "keep" {
		t.Fatal("Normal-Header should be preserved")
	}
}

func TestStripResponseReserved(t *testing.T) {
	// HH-002: tunnelled app cannot set X-Qalum-* in response.
	h := http.Header{
		"X-Qalum-Evil":  {"injected"},
		"Content-Type":  {"text/html"},
		"x-qalum-lower": {"case-insensitive"},
	}
	StripResponseReserved(h)
	if _, ok := h["X-Qalum-Evil"]; ok {
		t.Fatal("X-Qalum-Evil should be stripped from response (HH-002)")
	}
	if _, ok := h["x-qalum-lower"]; ok {
		t.Fatal("x-qalum-lower should be stripped (case-insensitive)")
	}
	if h.Get("Content-Type") != "text/html" {
		t.Fatal("Content-Type should be preserved")
	}
}

func TestTrustedHopCountMode(t *testing.T) {
	// TP-007: trustedHopCount selects the n-th entry from the right.
	hc := 2
	r := NewResolver(Config{TrustedHopCount: &hc})
	req := httptestRequest("10.0.0.1:54321", map[string]string{
		"X-Forwarded-For": "203.0.113.99, 172.16.0.1, 10.0.0.2",
	})
	info := r.Resolve(req)
	// n=2 from right: 172.16.0.1
	if info.ClientIP != "172.16.0.1" {
		t.Fatalf("expected 172.16.0.1 (n=2 from right), got %s (TP-007)", info.ClientIP)
	}
}

func TestEmptyTrustedProxiesIsSecureDefault(t *testing.T) {
	// TP-003: empty trusted-proxy list is the secure default.
	r := NewResolver(Config{})
	req := httptestRequest("203.0.113.5:1234", map[string]string{
		"X-Forwarded-For": "10.0.0.1",
	})
	info := r.Resolve(req)
	if info.ClientIP != "203.0.113.5" {
		t.Fatalf("empty trusted list: expected transport peer, got %s (TP-003)", info.ClientIP)
	}
}

// --- helpers ---

func httptestRequest(remoteAddr string, headers map[string]string) *http.Request {
	req, _ := http.NewRequest("GET", "http://example.com/", nil)
	req.RemoteAddr = remoteAddr
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req
}
