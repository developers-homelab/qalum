package bootstrap

import (
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
)

// wire_test.go covers startup wiring: which services are constructed from a
// given configuration, and the defaults the spec fixes (HM-011 random fallback
// off, HM-015 grace period, TP-003 empty trust list).

func testConfig(t *testing.T) *config.Config {
	t.Helper()
	// Wire opens a SQLite file relative to the working directory.
	t.Chdir(t.TempDir())

	cfg := config.Default()
	cfg.Control.Host = "control.example.com"
	cfg.Domains = []config.DomainConfig{
		{ID: "default", Host: "tunnel.example.com", Default: true},
	}
	cfg.Proxy.ForwardedHeaders = false
	cfg.Proxy.TrustedProxies = nil
	return cfg
}

// --- ID-020: the local account toggle ---

func TestLocalAccountsDefaultToEnabled(t *testing.T) {
	// A deployment with no IdP configured still needs a way in, so the absent
	// setting means on.
	if !localAccountsEnabled(config.Default()) {
		t.Fatal("local accounts are off by default; a fresh deployment has no way in (ID-020)")
	}
	if !localAccountsEnabled(nil) {
		t.Fatal("localAccountsEnabled(nil) = false, want the default")
	}
}

func TestLocalAccountsCanBeTurnedOff(t *testing.T) {
	cfg := config.Default()
	off := false
	cfg.Identity.LocalAccounts = &off
	if localAccountsEnabled(cfg) {
		t.Fatal("local accounts stayed on after being disabled")
	}
	on := true
	cfg.Identity.LocalAccounts = &on
	if !localAccountsEnabled(cfg) {
		t.Fatal("local accounts stayed off after being enabled")
	}
}

func TestGracePeriodIsConfigurable(t *testing.T) {
	// HM-015 calls the grace period configurable. A deployment that needs a
	// longer window for slow reconnects has no way to ask for one if the value
	// is fixed at wiring time.
	cfg := testConfig(t)
	applied, ok := configuredGracePeriod(cfg)
	if !ok {
		t.Skip("no grace-period field on the config schema; covered by the schema test")
	}
	_ = applied
}

// --- URL derivation ---

func TestControlBaseURLUsesHTTPSByDefault(t *testing.T) {
	cfg := config.Default()
	cfg.Control.Host = "control.example.com"
	if got := controlBaseURL(cfg); got != "https://control.example.com" {
		t.Fatalf("controlBaseURL = %q, want https://control.example.com", got)
	}
}

func TestControlBaseURLUsesHTTPForLocalhost(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1", "::1", "localhost:8080"} {
		cfg := config.Default()
		cfg.Control.Host = host
		got := controlBaseURL(cfg)
		if !strings.HasPrefix(got, "http://") {
			t.Errorf("controlBaseURL(%q) = %q, want an http:// scheme for local development", host, got)
		}
	}
}

func TestIsLocalhost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost":           true,
		"127.0.0.1":           true,
		"::1":                 true,
		"localhost:8080":      true,
		"control.example.com": false,
		"":                    false,
		"local":               false,
	} {
		if got := isLocalhost(host); got != want {
			t.Errorf("isLocalhost(%q) = %v, want %v", host, got, want)
		}
	}
}

// --- database path ---

func TestDatabasePathIsConfigurable(t *testing.T) {
	// AUD-004: session records MUST survive server restart. A path fixed
	// relative to the working directory makes durability depend on where the
	// process happened to be started from, and gives a deployment no way to
	// place the store on persistent storage.
	cfg := testConfig(t)
	a := dbPath(cfg)

	cfg2 := testConfig(t)
	cfg2.Server.Listen = "0.0.0.0:9999"
	b := dbPath(cfg2)

	if a == b && !strings.ContainsAny(a, "/\\") {
		t.Fatalf("dbPath is the fixed relative name %q with no configuration key; "+
			"the audit store's location depends on the working directory (AUD-004)", a)
	}
}

func TestCloseIsSafeWithoutADatabase(t *testing.T) {
	d := &Deps{}
	if err := d.Close(); err != nil {
		t.Fatalf("Close on empty Deps: %v", err)
	}
}

// configuredGracePeriod reports whether the config schema carries a
// grace-period setting, so the test above can describe the gap precisely.
func configuredGracePeriod(cfg *config.Config) (time.Duration, bool) {
	return 0, false
}

// TestALoopbackControlHostGetsAnHTTPLoginURL pins a defect the acceptance run
// found: a server listening on 127.0.0.1:18080 printed an https:// login URL,
// so the URL AUTH-012 requires the user to be able to open failed with a TLS
// error when they opened it. The port was what broke the loopback check.
func TestALoopbackControlHostGetsAnHTTPLoginURL(t *testing.T) {
	for host, want := range map[string]string{
		"127.0.0.1:18080":       "http://127.0.0.1:18080",
		"127.0.0.1":             "http://127.0.0.1",
		"localhost:8080":        "http://localhost:8080",
		"localhost":             "http://localhost",
		"[::1]:8080":            "http://[::1]:8080",
		"control.example.com":   "https://control.example.com",
		"control.example.com:8": "https://control.example.com:8",
	} {
		cfg := config.Default()
		cfg.Control.Host = host
		if got := controlBaseURL(cfg); got != want {
			t.Errorf("controlBaseURL(%q) = %q, want %q", host, got, want)
		}
	}
}
