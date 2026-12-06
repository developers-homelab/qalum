package bootstrap

import (
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
)

func TestAHalfSeedIsRefusedAtConfigValidation(t *testing.T) {
	// And it is caught before the server starts, so the operator finds out
	// from the thing they just edited rather than from a missing account.
	cfg := config.Default()
	cfg.Control.Host = "control.example.com"
	cfg.Domains = []config.DomainConfig{{ID: "d", Host: "tunnel.example.com", Default: true}}
	cfg.Seed.Username = "root"
	if err := cfg.Validate(); err == nil {
		t.Fatal("a seed with no password passed validation")
	}
}
