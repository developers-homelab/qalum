package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDefaultBindsLoopbackUntilS3(t *testing.T) {
	// G-1: public listener defaults to loopback.
	cfg := Default()
	if got := cfg.Server.Listen; !isLoopback(got) {
		t.Fatalf("default public listen = %q, want loopback (G-1)", got)
	}
	if got := cfg.Server.AdminListen; !isLoopback(got) {
		t.Fatalf("default admin listen = %q, want loopback", got)
	}
}

func isLoopback(addr string) bool {
	return len(addr) >= 3 && (addr[:4] == "127." || addr == "::1" || addr == "localhost")
}

func TestValidateForwardedHeadersRequiresTrustedProxies(t *testing.T) {
	// CFG-003: forwardedHeaders: true with empty trustedProxies (TP-003).
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = true
	cfg.Proxy.TrustedProxies = nil
	cfg.Proxy.TrustedHopCount = nil
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for forwardedHeaders true + empty trustedProxies")
	}
}

func TestValidateRejectsTrustedProxiesAndHopCount(t *testing.T) {
	// CFG-003 / TP-007: trustedProxies combined with trustedHopCount.
	cfg := Default()
	hc := 1
	cfg.Proxy.ForwardedHeaders = false
	cfg.Proxy.TrustedProxies = []string{"10.0.0.0/8"}
	cfg.Proxy.TrustedHopCount = &hc
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for trustedProxies + trustedHopCount")
	}
}

func TestValidateRejectsOverlappingDomains(t *testing.T) {
	// CFG-003: overlapping domain definitions.
	cfg := Default()
	cfg.Domains = []DomainConfig{
		{ID: "a", Host: "Tunnel.Example.COM."},
		{ID: "b", Host: "tunnel.example.com"},
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for overlapping domains")
	}
}

func TestValidateRejectsTunnelDomainCollidesWithControlHost(t *testing.T) {
	// CFG-003 / HM-005.
	cfg := Default()
	cfg.Control.Host = "control.example.com"
	cfg.Domains = []DomainConfig{{ID: "d", Host: "control.example.com"}}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for tunnel domain colliding with control host")
	}
}

func TestValidateValidConfig(t *testing.T) {
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = false
	cfg.Control.Host = "control.example.com"
	cfg.Domains = []DomainConfig{{ID: "d", Host: "tunnel.example.com"}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestWarningsFlagsBroadPublicRange(t *testing.T) {
	// CFG-004.
	cfg := Default()
	cfg.Proxy.TrustedProxies = []string{"0.0.0.0/0", "10.0.0.0/8"}
	w := cfg.Warnings()
	found := false
	for _, line := range w {
		if contains(line, "0.0.0.0/0") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a warning about 0.0.0.0/0, got %v", w)
	}
	// Private ranges must not be flagged.
	for _, line := range w {
		if contains(line, "10.0.0.0/8") {
			t.Fatalf("private range 10.0.0.0/8 should not be flagged: %s", line)
		}
	}
}

func TestApplyDefaultsSetsSpecDefaults(t *testing.T) {
	// Defaults from §10.1.
	data := []byte("server:\n  listen: '127.0.0.1:9000'\n")
	restore := SetReadFile(func(string) ([]byte, error) { return data, nil })
	defer restore()
	cfg, err := Load("x")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Control.KeepaliveInterval != 30*time.Second {
		t.Errorf("keepalive = %v, want 30s", cfg.Control.KeepaliveInterval)
	}
	if cfg.Control.KeepaliveInterval != DefaultKeepaliveInterval {
		t.Errorf("pong = %v, want %v", cfg.Control.PongTimeout, DefaultPongTimeout)
	}
	if cfg.Limits.MaxRequestBody != DefaultMaxRequestBody {
		t.Errorf("maxRequestBody = %d, want %d", cfg.Limits.MaxRequestBody, DefaultMaxRequestBody)
	}
}

func TestLoadMissingFileReturnsDefaults(t *testing.T) {
	// Absent config file should yield defaults, not an error.
	restore := SetReadFile(func(string) ([]byte, error) { return nil, os.ErrNotExist })
	defer restore()
	cfg, err := Load("missing")
	if err != nil {
		t.Fatalf("Load missing: %v", err)
	}
	if cfg == nil {
		t.Fatal("nil cfg")
	}
}

func TestLoadParsesYAML(t *testing.T) {
	dir := t.TempDir()
	cPath := filepath.Join(dir, "c.yaml")
	yaml := `server:
  listen: "127.0.0.1:9090"
  adminListen: "127.0.0.1:9091"
proxy:
  forwardedHeaders: true
  trustedProxies: ["10.0.0.0/8"]
control:
  host: "control.example.com"
limits:
  maxRequestBody: 16777216
domains:
  - id: default
    host: tunnel.example.com
    default: true
`
	if err := os.WriteFile(cPath, []byte(yaml), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg, err := Load(cPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Listen != "127.0.0.1:9090" {
		t.Errorf("listen = %q", cfg.Server.Listen)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if cfg.Server.Listen != "127.0.0.1:9090" {
		t.Fatalf("listen not parsed")
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || (len(s) > 0 && sliceContains(s, sub)))
}

func sliceContains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
