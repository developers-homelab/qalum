package bootstrap

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/proxyproto"
)

// client_resolver_test.go covers the resolver the console logins, the OIDC
// callbacks and the device key endpoints share: the address their rows record,
// and whether it is marked as established by the proxy configuration. It has
// to agree with the control channel's, or the same client is "proxy" on one
// screen and not on the next.

func TestConsoleClientResolverTrust(t *testing.T) {
	one := 1
	cases := []struct {
		name        string
		proxy       config.ProxyConfig
		peer        string
		headers     map[string]string
		proxyHeader bool
		wantAddr    string
		wantTrusted bool
	}{
		{"hop count, X-Forwarded-For", config.ProxyConfig{TrustedHopCount: &one}, "172.31.250.2:40000",
			map[string]string{"X-Forwarded-For": "172.31.250.10"}, false, "172.31.250.10", true},
		{"hop count, no chain", config.ProxyConfig{TrustedHopCount: &one}, "203.0.113.7:40000",
			nil, false, "203.0.113.7", false},
		{"trustedProxies, trusted peer", config.ProxyConfig{TrustedProxies: []string{"10.0.0.0/8"}}, "10.0.0.1:40000",
			map[string]string{"X-Forwarded-For": "203.0.113.9"}, false, "203.0.113.9", true},
		{"trustedProxies, untrusted peer", config.ProxyConfig{TrustedProxies: []string{"10.0.0.0/8"}}, "203.0.113.5:40000",
			map[string]string{"X-Forwarded-For": "198.51.100.1"}, false, "203.0.113.5", false},
		{"PROXY protocol header", config.ProxyConfig{ProxyProtocol: true}, "198.51.100.7:40000",
			nil, true, "198.51.100.7", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://control.example.com/", nil)
			req.RemoteAddr = c.peer
			for k, v := range c.headers {
				req.Header.Set(k, v)
			}
			if c.proxyHeader {
				req = req.WithContext(proxyproto.WithHeaderAddress(req.Context()))
			}
			addr, trusted := clientResolverFor(&config.Config{Proxy: c.proxy}).ClientInfo(req)
			if addr != c.wantAddr || trusted != c.wantTrusted {
				t.Fatalf("got %s trusted=%v, want %s trusted=%v", addr, trusted, c.wantAddr, c.wantTrusted)
			}
		})
	}
}
