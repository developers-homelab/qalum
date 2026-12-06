package trust

import (
	"net/http/httptest"
	"testing"
)

func TestABareAddressTrustsThatAddress(t *testing.T) {
	// The validator accepts "192.0.2.1" as well as "192.0.2.1/32", and the
	// resolver used to drop the bare form -- a configuration that looked
	// right and trusted nobody, so every client address was the proxy's.
	r := NewResolver(Config{TrustedProxies: []string{"10.0.0.5", "2001:db8::7"}})
	for ip, want := range map[string]bool{
		"10.0.0.5": true, "10.0.0.6": false,
		"2001:db8::7": true, "2001:db8::8": false,
	} {
		if got := r.IsTrustedHop(ip); got != want {
			t.Errorf("IsTrustedHop(%s) = %v, want %v", ip, got, want)
		}
	}

	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.0.0.5:4711"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := r.Resolve(req).ClientIP; got != "203.0.113.9" {
		t.Fatalf("client behind a bare-address proxy = %q, want the forwarded 203.0.113.9", got)
	}
}
