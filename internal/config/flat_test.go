package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// flat_test.go covers the flat key view the setting system reads (flat.go):
// the same paths CFG-006 names, and which of them some source actually set.

func TestFlattenUsesTheCFG006PathsAndTheValueGrammar(t *testing.T) {
	cfg := Default()
	cfg.applyDefaults()
	cfg.Domains = []DomainConfig{{ID: "main", Host: "tunnel.example.com", Default: true, ReservedLabels: []string{"www", "api"}}}
	cfg.Proxy.TrustedProxies = []string{"10.0.0.0/8", "192.168.0.0/16"}
	cfg.Identity.AllowedClaims = map[string]string{"hd": "example.com"}
	flat := Flatten(cfg)

	want := map[string]string{
		"domains.0.host":           "tunnel.example.com",
		"domains.0.default":        "true",
		"domains.0.reservedLabels": "www,api",
		"proxy.trustedProxies":     "10.0.0.0/8,192.168.0.0/16",
		"console.pollInterval":     "5s",
		"console.sessionTTL":       "720h",
		"limits.maxRequestBody":    "32MiB",
		"identity.allowedClaims":   `{"hd":"example.com"}`,
	}
	for k, v := range want {
		if flat[k] != v {
			t.Errorf("%s = %q, want %q", k, flat[k], v)
		}
	}
	if _, ok := flat["identity.localAccounts"]; ok {
		t.Error("an unset pointer key has a value")
	}
}

func TestPresentKeysNameWhatTheFileAndTheOverridesSet(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "qalum.yaml")
	body := "console:\n  pollInterval: 10s\ndomains:\n  - id: main\n    host: tunnel.example.com\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := LoadMerged(path, []string{"QALUM__LIMITS__MAX_REQUEST_BODY=1MiB"}, []string{"--audit.retention=24h"})
	if err != nil {
		t.Fatal(err)
	}
	for key, src := range map[string]Source{
		"console.pollInterval":  SourceFile,
		"domains.0.host":        SourceFile,
		"domains.0.id":          SourceFile,
		"limits.maxRequestBody": SourceEnv,
		"audit.retention":       SourceCLI,
	} {
		if got, ok := r.Present(key); !ok || got != src {
			t.Errorf("%s present from %q (%v), want %q", key, got, ok, src)
		}
	}
	if _, ok := r.Present("console.sessionTTL"); ok {
		t.Error("a key left at its default is reported as set")
	}
}

func TestFormatDurationReadsTheWayAnOperatorWritesIt(t *testing.T) {
	for d, want := range map[string]string{"5m0s": "5m", "72h0m0s": "72h", "1h30m0s": "1h30m", "30s": "30s", "0s": "0s"} {
		parsed, err := parseDurationForTest(d)
		if err != nil {
			t.Fatal(err)
		}
		if got := FormatDuration(parsed); got != want {
			t.Errorf("FormatDuration(%s) = %q, want %q", d, got, want)
		}
	}
}

func parseDurationForTest(s string) (time.Duration, error) { return time.ParseDuration(s) }
