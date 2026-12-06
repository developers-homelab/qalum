package client

// upgrade_test.go covers the client half: recognising an upgrade, and writing
// the handshake onto a raw socket rather than through net/http's client, which
// cannot hand back a connection.

import (
	"net/http"
	"strings"
	"testing"

	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

func TestAnUpgradeIsRecognisedOnlyWhenBothHeadersSaySo(t *testing.T) {
	// RFC 9110 §7.8 wants both. Acting on `Upgrade` alone would take over a
	// connection the caller still expects an ordinary response on.
	for _, tc := range []struct {
		name string
		h    http.Header
		want bool
	}{
		{"both", http.Header{"Upgrade": {"websocket"}, "Connection": {"Upgrade"}}, true},
		{"lowercase token", http.Header{"Upgrade": {"websocket"}, "Connection": {"keep-alive, upgrade"}}, true},
		{"upgrade alone", http.Header{"Upgrade": {"websocket"}}, false},
		{"connection alone", http.Header{"Connection": {"Upgrade"}}, false},
		{"upgrade token on a second Connection line", http.Header{"Upgrade": {"websocket"}, "Connection": {"keep-alive", "Upgrade"}}, true},
		{"an ordinary request", http.Header{"Accept": {"*/*"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isUpgradeRequest(tc.h); got != tc.want {
				t.Errorf("isUpgradeRequest = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAnUpgradeAlwaysGetsAByteStream(t *testing.T) {
	// The handshake is a GET with no Content-Length, so the ordinary rules say
	// "no body" -- and after the 101 the caller's side of the conversation
	// arrives as body frames. Without a reader there is nothing to relay them
	// into, which is what left a completed handshake silent in one direction.
	up := wire.Frame{Method: "GET", H: map[string][]string{"Upgrade": {"websocket"}, "Connection": {"Upgrade"}}}
	if !requestCanHaveBody(up) {
		t.Error("an upgrade was given no body reader")
	}
	plain := wire.Frame{Method: "GET", H: map[string][]string{}}
	if requestCanHaveBody(plain) {
		t.Error("an ordinary GET was given a body reader")
	}
}

func TestTheHandshakeIsWrittenAsHTTP(t *testing.T) {
	var b strings.Builder
	err := writeUpgradeRequest(&b, wire.Frame{
		Method: "GET", Path: "/chat", Query: "room=1",
		H: map[string][]string{
			"Host":              {"demo.tunnel.example.com"},
			"Upgrade":           {"websocket"},
			"Connection":        {"Upgrade"},
			"Sec-Websocket-Key": {"dGhlIHNhbXBsZSBub25jZQ=="},
		},
	})
	if err != nil {
		t.Fatalf("writeUpgradeRequest: %v", err)
	}
	out := b.String()
	for _, want := range []string{
		"GET /chat?room=1 HTTP/1.1\r\n",
		"Host: demo.tunnel.example.com\r\n",
		"Upgrade: websocket\r\n",
		"Sec-Websocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("handshake is missing %q:\n%s", want, out)
		}
	}
	if !strings.HasSuffix(out, "\r\n\r\n") {
		t.Errorf("handshake is not terminated:\n%q", out)
	}
	// HH-003: the public authority belongs in the request line's Host, once.
	if strings.Count(out, "Host:") != 1 {
		t.Errorf("Host appears %d times:\n%s", strings.Count(out, "Host:"), out)
	}
}

func TestEveryOfferIsWrittenOnALineOfItsOwn(t *testing.T) {
	var b strings.Builder
	err := writeUpgradeRequest(&b, wire.Frame{
		Method: "GET", Path: "/ws",
		H: map[string][]string{"Sec-Websocket-Protocol": {"chat", "superchat"}},
	})
	if err != nil {
		t.Fatalf("writeUpgradeRequest: %v", err)
	}
	want := "Sec-Websocket-Protocol: chat\r\nSec-Websocket-Protocol: superchat\r\n"
	if !strings.Contains(b.String(), want) {
		t.Errorf("handshake does not carry both offers in order:\n%s", b.String())
	}
}
