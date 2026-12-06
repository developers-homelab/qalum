package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/developers-homelab/qalum/internal/server/proxyproto"
	"github.com/developers-homelab/qalum/internal/server/trust"
)

// control_channel_trust_test.go covers the client address a control channel
// session and its audit rows record, and whether it is marked as established
// by the proxy configuration: the console's "proxy" tag, the session's
// client_address_trusted, the audit detail's "trusted".

func TestControlChannelClientAddressTrust(t *testing.T) {
	one := 1
	hopCount := trust.NewResolver(trust.Config{TrustedHopCount: &one})
	cidr := trust.NewResolver(trust.Config{TrustedProxies: []string{"10.0.0.0/8"}})
	cases := []struct {
		name        string
		trust       *trust.Resolver
		peer        string
		headers     map[string]string
		proxyHeader bool
		wantAddr    string
		wantTrusted bool
	}{
		// The 2026-11-03 Traefik rehearsal: the address was right, the flag false.
		{"hop count, X-Forwarded-For", hopCount, "172.31.250.2:40000",
			map[string]string{"X-Forwarded-For": "172.31.250.10"}, false, "172.31.250.10", true},
		{"hop count, no chain", hopCount, "203.0.113.7:40000", nil, false, "203.0.113.7", false},
		{"trustedProxies, trusted peer", cidr, "10.0.0.1:40000",
			map[string]string{"X-Forwarded-For": "203.0.113.9"}, false, "203.0.113.9", true},
		{"trustedProxies, untrusted peer", cidr, "203.0.113.5:40000",
			map[string]string{"X-Forwarded-For": "198.51.100.1"}, false, "203.0.113.5", false},
		// The console already counted a PROXY header's address as trusted;
		// the control channel asked whether that address was itself a proxy.
		{"PROXY protocol header", trust.NewResolver(trust.Config{}), "198.51.100.7:40000",
			nil, true, "198.51.100.7", true},
		{"no resolver", nil, "203.0.113.5:40000",
			map[string]string{"X-Forwarded-For": "198.51.100.1"}, false, "203.0.113.5", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://control.example.com/connect", nil)
			req.RemoteAddr = c.peer
			for k, v := range c.headers {
				req.Header.Set(k, v)
			}
			if c.proxyHeader {
				req = req.WithContext(proxyproto.WithHeaderAddress(req.Context()))
			}
			h := &controlChannelHandler{opts: ControlChannelOptions{Trust: c.trust}}
			got := h.clientInfo(req)
			if got.Address != c.wantAddr || got.Trusted != c.wantTrusted {
				t.Fatalf("got %s trusted=%v, want %s trusted=%v", got.Address, got.Trusted, c.wantAddr, c.wantTrusted)
			}
		})
	}
}
