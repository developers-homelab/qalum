package console

import (
	"testing"
	"time"
)

// --- construction ---

func TestTokenIssuerRefusesAShortKey(t *testing.T) {
	if _, err := NewTokenIssuer([]byte("too short"), "https://control.example.com", time.Minute, nil); err == nil {
		t.Fatal("a 9-byte signing key was accepted")
	}
}
