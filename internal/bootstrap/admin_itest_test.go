package bootstrap

import (
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
)

func TestProxyProtocolIsOffUnlessConfigured(t *testing.T) {
	// TP-012: per listener and never inferred. Auto-detection would let a
	// client that can reach the port choose its own address.
	cfg := config.Default()
	if cfg.Proxy.ProxyProtocol {
		t.Fatal("PROXY protocol is on by default")
	}
}
