package trust

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// warn_test.go covers the two proxy misconfigurations that otherwise fail
// silently: in both, every recorded client address is the proxy's own, which
// is also what the AUTH-025 address comparison and the per-source throttles
// then see. The resolution itself is unchanged (TP-004, TP-008); these only
// check that the operator is told, once.

// warnedResolver resets the once-per-process guards and returns a resolver
// that logs into the returned buffer.
func warnedResolver(t *testing.T, cfg Config) (*Resolver, *bytes.Buffer) {
	t.Helper()
	warnedIgnoredForwarding.Store(false)
	warnedAllTrustedChain.Store(false)
	t.Cleanup(func() {
		warnedIgnoredForwarding.Store(false)
		warnedAllTrustedChain.Store(false)
	})
	var buf bytes.Buffer
	cfg.Logger = slog.New(slog.NewTextHandler(&buf, nil))
	return NewResolver(cfg), &buf
}

func warnings(buf *bytes.Buffer) []string {
	var out []string
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, "level=WARN") {
			out = append(out, line)
		}
	}
	return out
}

func TestForwardedHeadersFromAnUntrustedPrivatePeerWarnOnce(t *testing.T) {
	// The proxy in front of the server was never added to trustedProxies.
	r, buf := warnedResolver(t, Config{})
	for i := 0; i < 2; i++ {
		got := r.Resolve(reqFrom("172.21.0.2:5555", map[string]string{"X-Forwarded-For": "203.0.113.9"}))
		if got.ClientIP != "172.21.0.2" {
			t.Fatalf("ClientIP = %q, want the transport peer (TP-004)", got.ClientIP)
		}
	}
	ws := warnings(buf)
	if len(ws) != 1 {
		t.Fatalf("got %d warnings, want exactly one:\n%s", len(ws), buf)
	}
	if !strings.Contains(ws[0], "proxy.trustedProxies") || !strings.Contains(ws[0], "172.21.0.2") {
		t.Errorf("the warning does not name the setting and the peer: %s", ws[0])
	}
	if strings.Contains(buf.String(), "203.0.113.9") {
		t.Errorf("the warning repeats a forwarded header value, which the client controls: %s", buf)
	}
}

func TestAForwardedHeaderFromAnUntrustedPrivatePeerWarns(t *testing.T) {
	r, buf := warnedResolver(t, Config{TrustedProxies: []string{"10.0.0.5"}})
	r.Resolve(reqFrom("[fd00::7]:5555", map[string]string{"Forwarded": "for=203.0.113.9"}))
	if len(warnings(buf)) != 1 {
		t.Fatalf("want one warning for an RFC 7239 header from an untrusted private peer:\n%s", buf)
	}
}

func TestForwardedHeadersFromAPublicPeerDoNotWarn(t *testing.T) {
	// A server facing the internet sees X-Forwarded-For from its clients'
	// own forward proxies; telling the operator to trust those would be wrong.
	r, buf := warnedResolver(t, Config{})
	r.Resolve(reqFrom("203.0.113.5:5555", map[string]string{"X-Forwarded-For": "198.51.100.1"}))
	if ws := warnings(buf); len(ws) != 0 {
		t.Fatalf("a public peer produced a warning: %v", ws)
	}
}

func TestRequestsWithoutForwardedHeadersDoNotWarn(t *testing.T) {
	r, buf := warnedResolver(t, Config{})
	r.Resolve(reqFrom("127.0.0.1:5555", nil))
	r.Resolve(reqFrom("127.0.0.1:5555", map[string]string{"X-Forwarded-For": " "}))
	if ws := warnings(buf); len(ws) != 0 {
		t.Fatalf("a request with no forwarded chain produced a warning: %v", ws)
	}
}

func TestAnAllTrustedChainWarnsOnce(t *testing.T) {
	// The trusted range covers the clients as well as the proxy.
	r, buf := warnedResolver(t, Config{TrustedProxies: []string{"10.0.0.0/8"}})
	for i := 0; i < 2; i++ {
		got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{"X-Forwarded-For": "10.0.0.9"}))
		if got.ClientIP != "10.0.0.5" {
			t.Fatalf("ClientIP = %q, want the transport peer (TP-008)", got.ClientIP)
		}
	}
	ws := warnings(buf)
	if len(ws) != 1 {
		t.Fatalf("got %d warnings, want exactly one:\n%s", len(ws), buf)
	}
	if !strings.Contains(ws[0], "proxy.trustedProxies") || !strings.Contains(ws[0], "10.0.0.5") {
		t.Errorf("the warning does not name the setting and the proxy: %s", ws[0])
	}
}

func TestAnAllTrustedForwardedChainWarns(t *testing.T) {
	r, buf := warnedResolver(t, Config{TrustedProxies: []string{"10.0.0.0/8"}})
	r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{"Forwarded": "for=10.0.0.9, for=10.0.0.7"}))
	if len(warnings(buf)) != 1 {
		t.Fatalf("want one warning for an all-trusted RFC 7239 chain:\n%s", buf)
	}
}

func TestAChainWithAnUntrustedClientDoesNotWarn(t *testing.T) {
	r, buf := warnedResolver(t, Config{TrustedProxies: []string{"10.0.0.0/8"}})
	r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{"X-Forwarded-For": "203.0.113.9, 10.0.0.9"}))
	r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{"Forwarded": "for=203.0.113.9"}))
	r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{"X-Forwarded-For": "garbage"}))
	if ws := warnings(buf); len(ws) != 0 {
		t.Fatalf("a correctly resolved chain produced a warning: %v", ws)
	}
}

func TestHopCountModeDoesNotWarn(t *testing.T) {
	n := 1
	r, buf := warnedResolver(t, Config{TrustedHopCount: &n})
	r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{"X-Forwarded-For": "10.0.0.9"}))
	r.Resolve(reqFrom("127.0.0.1:5555", map[string]string{"X-Forwarded-For": "203.0.113.9"}))
	if ws := warnings(buf); len(ws) != 0 {
		t.Fatalf("hop-count mode produced a warning: %v", ws)
	}
}
