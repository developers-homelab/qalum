package routing

import (
	"net/http"
	"testing"
)

func TestStripWideningCookieDomain(t *testing.T) {
	tests := []struct {
		name        string
		cookieVal   string
		requestHost string
		want        string
	}{
		{
			name:        "host-scoped cookie (no Domain) stays intact",
			cookieVal:   "session=abc; Path=/; HttpOnly",
			requestHost: "demo.tunnel.example.com",
			want:        "session=abc; Path=/; HttpOnly",
		},
		{
			name:        "Domain=widens beyond host — stripped",
			cookieVal:   "session=abc; Domain=tunnel.example.com; Path=/",
			requestHost: "demo.tunnel.example.com",
			want:        "session=abc; Path=/",
		},
		{
			name:        "Domain=equals host — kept (not widening)",
			cookieVal:   "session=abc; Domain=demo.tunnel.example.com; Path=/",
			requestHost: "demo.tunnel.example.com",
			want:        "session=abc; Domain=demo.tunnel.example.com; Path=/",
		},
		{
			name:        "Domain=.tunnel.example.com (leading dot) — stripped",
			cookieVal:   "token=xyz; Domain=.tunnel.example.com; HttpOnly",
			requestHost: "app.tunnel.example.com",
			want:        "token=xyz; HttpOnly",
		},
		{
			name:        "Domain=example.com (parent) — stripped",
			cookieVal:   "id=123; Domain=example.com; Secure",
			requestHost: "demo.tunnel.example.com",
			want:        "id=123; Secure",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := http.Header{"Set-Cookie": {tt.cookieVal}}
			stripWideningCookieDomain(h, tt.requestHost)
			got := h.Get("Set-Cookie")
			if got != tt.want {
				t.Fatalf("stripWideningCookieDomain: got %q, want %q", got, tt.want)
			}
		})
	}
}
