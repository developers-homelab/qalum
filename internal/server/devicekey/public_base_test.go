package devicekey

import (
	"net/http/httptest"
	"testing"
)

func TestTheBaseURLCarriesThePortTheRequestCameInOn(t *testing.T) {
	for _, tc := range []struct{ base, host, want string }{
		// The case that broke: a local server on a non-default port.
		{"http://127.0.0.1", "127.0.0.1:18480", "http://127.0.0.1:18480"},
		{"https://qalum.example.com", "qalum.example.com:8443", "https://qalum.example.com:8443"},
		// A default port is left out, so a registered IdP callback still matches.
		{"https://qalum.example.com", "qalum.example.com:443", "https://qalum.example.com"},
		{"http://127.0.0.1", "127.0.0.1:80", "http://127.0.0.1"},
		{"https://qalum.example.com", "qalum.example.com", "https://qalum.example.com"},
		// Only the port is taken from the request, never another name.
		{"https://qalum.example.com", "evil.example:8443", "https://qalum.example.com"},
		// A base that names its own port keeps it.
		{"http://127.0.0.1:9000", "127.0.0.1:18480", "http://127.0.0.1:9000"},
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Host = tc.host
		if got := PublicBase(tc.base, req); got != tc.want {
			t.Errorf("PublicBase(%q, Host %q) = %q, want %q", tc.base, tc.host, got, tc.want)
		}
	}
}

func TestTheLoginURLKeepsTheServersPort(t *testing.T) {
	// The harness's BaseURL has no port; the request names one.
	h := &Handler{BaseURL: "https://qalum.example.com"}
	req := httptest.NewRequest("POST", PathRegister, nil)
	req.Host = "qalum.example.com:8443"
	if got := h.loginURL(req, "abc"); got != "https://qalum.example.com:8443/console/devices/approve?handle=abc" {
		t.Fatalf("login URL = %q", got)
	}
}
