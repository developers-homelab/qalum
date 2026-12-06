//go:build integration

package bootstrap

import (
	"net/http"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/routing"
	"github.com/developers-homelab/qalum/internal/setting"
)

// settings_itest_test.go covers the setting system wired into a running
// server (DESIGN.qalum-settings.md): a value changed in the console takes
// effect without a restart, and a tunnel domain added at run time is routed.

func TestASettingChangedInTheConsoleTakesEffectWithoutARestart(t *testing.T) {
	c := startLiveConsole(t, nil)
	if _, me := c.session(t, http.MethodGet, consoleAPI+"me", nil); me["poll_interval_seconds"] != float64(5) {
		t.Fatalf("poll interval before = %v, want the built-in 5", me["poll_interval_seconds"])
	}
	resp, body := c.session(t, http.MethodPut, consoleAPI+"settings?scope=global",
		map[string]any{"values": map[string]any{"console.pollInterval": "9s", "limits.maxTunnelsPerIdentity": "2"}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT settings = %d %v", resp.StatusCode, body)
	}
	if _, me := c.session(t, http.MethodGet, consoleAPI+"me", nil); me["poll_interval_seconds"] != float64(9) {
		t.Errorf("poll interval after = %v, want 9 at once", me["poll_interval_seconds"])
	}
	if got := c.deps.Settings.Int("limits.maxTunnelsPerIdentity"); got != 2 {
		t.Errorf("maxTunnelsPerIdentity = %d", got)
	}
}

func TestATunnelDomainAddedAtRunTimeIsRouted(t *testing.T) {
	c := startLiveConsole(t, func(cfg *config.Config) {
		cfg.Domains = []config.DomainConfig{{ID: "main", Host: "tunnel.example.test", Default: true}}
	})
	if c.deps.Resolver.Resolve("demo.extra.example.test").Kind == routing.MatchTunnel {
		t.Fatal("the domain resolves before it is added")
	}
	n := c.deps.Settings.NextIndex(setting.ListDomains)
	values := map[string]any{
		setting.ItemName(setting.ListDomains, n, "id"):   "extra",
		setting.ItemName(setting.ListDomains, n, "host"): "extra.example.test",
	}
	if resp, body := c.session(t, http.MethodPut, consoleAPI+"settings?scope=global", map[string]any{"values": values}); resp.StatusCode != http.StatusOK {
		t.Fatalf("adding the domain = %d %v", resp.StatusCode, body)
	}
	if m := c.deps.Resolver.Resolve("demo.extra.example.test"); m.Prefix != "demo" {
		t.Errorf("demo.extra.example.test resolves to %+v, want the prefix demo", m)
	}
	// The deployment's default stays the default.
	if host := c.deps.Resolver.DefaultTunnelHost(); host != "tunnel.example.test" {
		t.Errorf("default tunnel host = %q", host)
	}
	// A second default, or a host that overlaps, is refused.
	for _, bad := range []map[string]any{
		{setting.ItemName(setting.ListDomains, n+1, "id"): "two", setting.ItemName(setting.ListDomains, n+1, "host"): "two.example.test",
			setting.ItemName(setting.ListDomains, n+1, "default"): "true"},
		{setting.ItemName(setting.ListDomains, n+1, "id"): "dup", setting.ItemName(setting.ListDomains, n+1, "host"): "TUNNEL.example.test"},
		{setting.ItemName(setting.ListDomains, n+1, "id"): "ctl", setting.ItemName(setting.ListDomains, n+1, "host"): "127.0.0.1"},
	} {
		resp, body := c.session(t, http.MethodPut, consoleAPI+"settings?scope=global", map[string]any{"values": bad})
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("PUT %v = %d %v, want 400", bad, resp.StatusCode, body)
		}
		if msg, _ := body["message"].(string); !strings.Contains(msg, "domain") {
			t.Errorf("400 message %q does not say what is wrong", msg)
		}
	}
}
