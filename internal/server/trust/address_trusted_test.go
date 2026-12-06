package trust

import (
	"net/http"
	"testing"

	"github.com/developers-homelab/qalum/internal/server/proxyproto"
)

// address_trusted_test.go covers ForwardedInfo.ClientIPTrusted, the
// client_address_trusted of the session, console and audit rows. It was
// derived from IsTrustedHop(peer), which knows only CIDR ranges, so behind a
// trustedHopCount proxy the address was taken from the chain and recorded as
// untrusted (2026-11-03, Traefik 3.7.8, trustedHopCount 1).

func TestHopCountAddressTakenFromTheChainIsTrusted(t *testing.T) {
	for name, headers := range map[string]map[string]string{
		"X-Forwarded-For": {"X-Forwarded-For": "172.31.250.10"},
		"Forwarded":       {"Forwarded": "for=172.31.250.10"},
	} {
		t.Run(name, func(t *testing.T) {
			got := hopCountResolver(1).Resolve(reqFrom("172.31.250.2:5555", headers))
			if got.ClientIP != "172.31.250.10" || !got.ClientIPTrusted {
				t.Fatalf("got %s trusted=%v, want 172.31.250.10 trusted=true (TP-007)",
					got.ClientIP, got.ClientIPTrusted)
			}
		})
	}
}

func TestHopCountPeerWithoutAChainIsNotTrusted(t *testing.T) {
	// Hop count trusts every peer by position, a client that bypassed the
	// proxy included. With no chain to take an address from, the address is
	// the socket's, and nothing vouched for it.
	got := hopCountResolver(1).Resolve(reqFrom("203.0.113.7:5555", nil))
	if got.ClientIP != "203.0.113.7" || got.ClientIPTrusted {
		t.Fatalf("got %s trusted=%v, want the peer 203.0.113.7 untrusted", got.ClientIP, got.ClientIPTrusted)
	}
}

func TestHopCountChainShorterThanTheCountIsNotTrusted(t *testing.T) {
	for name, headers := range map[string]map[string]string{
		"X-Forwarded-For": {"X-Forwarded-For": "172.31.250.10"},
		"Forwarded":       {"Forwarded": "for=172.31.250.10"},
	} {
		t.Run(name, func(t *testing.T) {
			got := hopCountResolver(2).Resolve(reqFrom("172.31.250.2:5555", headers))
			if got.ClientIP != "172.31.250.2" || got.ClientIPTrusted {
				t.Fatalf("got %s trusted=%v, want the peer 172.31.250.2 untrusted (no 2nd entry)",
					got.ClientIP, got.ClientIPTrusted)
			}
		})
	}
}

func TestCIDRModeTrustFollowsThePeer(t *testing.T) {
	// Unchanged by the hop count fix: a peer inside trustedProxies is trusted
	// whether or not it sends a chain, and one outside is not, whatever it sends.
	cases := []struct {
		name    string
		peer    string
		headers map[string]string
		want    bool
	}{
		{"trusted peer, X-Forwarded-For", "10.0.0.1:1", map[string]string{"X-Forwarded-For": "203.0.113.9"}, true},
		{"trusted peer, Forwarded", "10.0.0.1:1", map[string]string{"Forwarded": "for=203.0.113.9"}, true},
		{"trusted peer, no chain", "10.0.0.1:1", nil, true},
		{"trusted peer, all-trusted chain", "10.0.0.1:1", map[string]string{"X-Forwarded-For": "10.0.0.2"}, true},
		{"untrusted peer, X-Forwarded-For", "203.0.113.5:1", map[string]string{"X-Forwarded-For": "198.51.100.1"}, false},
		{"untrusted peer, no chain", "203.0.113.5:1", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := resolverWith("10.0.0.0/8").Resolve(reqFrom(c.peer, c.headers))
			if got.ClientIPTrusted != c.want {
				t.Fatalf("trusted = %v, want %v (client %s)", got.ClientIPTrusted, c.want, got.ClientIP)
			}
		})
	}
}

func TestNoProxyConfigurationTrustsNoAddress(t *testing.T) {
	req := reqFrom("10.0.0.1:1", map[string]string{"X-Forwarded-For": "203.0.113.9"})
	for name, r := range map[string]*Resolver{"nil": nil, "empty": resolverWith()} {
		if r.Resolve(req).ClientIPTrusted {
			t.Errorf("%s resolver: trusted = true, want false (TP-003)", name)
		}
	}
}

func TestFromTrustedHopIsThePeerNotTheAddress(t *testing.T) {
	// FromTrustedHop answers OBS-004's question -- may this request's own
	// headers (traceparent) be believed -- which is about the peer. A PROXY
	// header names the client, not a proxy, so it makes the address trusted
	// without making the peer a trusted hop (TP-013).
	proxied := reqFrom("198.51.100.7:5555", nil)
	proxied = proxied.WithContext(proxyproto.WithHeaderAddress(proxied.Context()))
	cases := []struct {
		name string
		r    *Resolver
		req  *http.Request
		want bool
	}{
		{"hop count, chain", hopCountResolver(1), reqFrom("172.31.250.2:1", map[string]string{"X-Forwarded-For": "203.0.113.9"}), true},
		{"hop count, no chain", hopCountResolver(1), reqFrom("203.0.113.7:1", nil), false},
		{"trustedProxies, peer inside", resolverWith("10.0.0.0/8"), reqFrom("10.0.0.1:1", nil), true},
		{"trustedProxies, peer outside", resolverWith("10.0.0.0/8"), reqFrom("203.0.113.5:1", nil), false},
		{"PROXY header, address outside trustedProxies", resolverWith("10.0.0.0/8"), proxied, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.r.Resolve(c.req).FromTrustedHop; got != c.want {
				t.Fatalf("FromTrustedHop = %v, want %v", got, c.want)
			}
		})
	}
}

func TestAnAddressFromAPROXYHeaderIsTrusted(t *testing.T) {
	// A PROXY protocol listener refuses connections without a header, so the
	// address it names was established by the infrastructure (TP-011).
	req := reqFrom("198.51.100.7:5555", nil)
	req = req.WithContext(proxyproto.WithHeaderAddress(req.Context()))
	for name, r := range map[string]*Resolver{
		"no proxy settings": resolverWith(),
		"trustedProxies":    resolverWith("10.0.0.0/8"),
		"trustedHopCount":   hopCountResolver(1),
	} {
		got := r.Resolve(req)
		if got.ClientIP != "198.51.100.7" || !got.ClientIPTrusted {
			t.Errorf("%s: got %s trusted=%v, want 198.51.100.7 trusted=true", name, got.ClientIP, got.ClientIPTrusted)
		}
	}
}
