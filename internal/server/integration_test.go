package server

import (
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
)

func TestIntegrationDefaultConfigBindsLoopback(t *testing.T) {
	// G-1: default config public listener is loopback only.
	cfg := config.Default()
	if cfg.Server.Listen != "127.0.0.1:8080" {
		t.Fatalf("default public listen = %q, want 127.0.0.1:8080 (G-1)", cfg.Server.Listen)
	}
	if cfg.Server.AdminListen != "127.0.0.1:8081" {
		t.Fatalf("default admin listen = %q, want 127.0.0.1:8081", cfg.Server.AdminListen)
	}
}
