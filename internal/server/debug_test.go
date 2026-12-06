package server

import (
	"net"
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
)

func TestDebugListenerDefaultsToLoopback(t *testing.T) {
	addr := config.Default().Server.DebugListen
	if addr != "127.0.0.1:8082" {
		t.Fatalf("default server.debugListen = %q, want 127.0.0.1:8082 (OBS-008)", addr)
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatalf("default server.debugListen %q is not loopback", addr)
	}
}
