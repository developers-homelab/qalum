//go:build integration

package console

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/setting"
)

// settings_test.go covers the settings endpoints (DESIGN.qalum-settings.md):
// each scope shows what the caller may see with the provider every value
// comes from, writes go through the setting manager, and what is the
// deployment's or another feature's cannot be changed here.

func withSettings(t *testing.T, h *writeHarness, _ string) *setting.Settings {
	t.Helper()
	ctx := context.Background()
	resolved := config.ResolvedOf(config.Default())
	key, err := h.db.SecretKey(ctx, db.SecretSettingKey)
	if err != nil {
		t.Fatal(err)
	}
	s, err := setting.New(ctx, setting.NewEntStore(h.db.Ent), resolved, key)
	if err != nil {
		t.Fatal(err)
	}
	h.handler.Settings = s
	return s
}

func settingsByName(t *testing.T, body map[string]interface{}) map[string]map[string]interface{} {
	t.Helper()
	out := map[string]map[string]interface{}{}
	list, _ := body["settings"].([]interface{})
	for _, x := range list {
		s := x.(map[string]interface{})
		out[s["name"].(string)] = s
	}
	return out
}

func TestTheSystemSettingsShowWhereEachValueComesFrom(t *testing.T) {
	h := newWriteHarness(t)
	withSettings(t, h, "")
	_, token := h.admin(t, "root")

	resp := h.do(t, http.MethodGet, PathPrefix+"settings?scope=global", "", withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET global = %d", resp.StatusCode)
	}
	all := settingsByName(t, decode(t, resp))
	poll := all["console.pollInterval"]
	if poll["value"] != "5s" || poll["provider"] != setting.ProviderDefault || poll["writable"] != true {
		t.Errorf("pollInterval = %v, want the built-in 5s, writable", poll)
	}
	listen := all["server.listen"]
	if listen == nil || listen["writable"] != false {
		t.Errorf("server.listen = %v, want shown and read-only", listen)
	}
	if db := all["database.url"]; db["secret"] != true || db["value"] != "" || db["has_value"] != false {
		t.Errorf("database.url = %v, want a secret with no value sent, and an empty one not set", db)
	}
	if _, ok := all[setting.RemoteAccess]; !ok {
		t.Error("an administrator does not see the Remote default among the system settings")
	}
}

func TestChangingASystemSettingStoresItAuditsItAndRefusesWhatIsNotHis(t *testing.T) {
	h := newWriteHarness(t)
	s := withSettings(t, h, "")
	_, token := h.admin(t, "root")

	resp := h.do(t, http.MethodPut, PathPrefix+"settings?scope=global",
		`{"values":{"console.pollInterval":"10s","console.sessionTTL":"48h"}}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT = %d", resp.StatusCode)
	}
	if v, _ := s.Get("console.pollInterval"); v.Value != "10s" || v.Provider != setting.ProviderGlobal {
		t.Errorf("pollInterval = %+v", v)
	}
	if h.audit.countOf(auditSettingChanged) != 2 {
		t.Errorf("setting_changed events = %d, want 2", h.audit.countOf(auditSettingChanged))
	}
	if ev := h.lastEvent(t, auditSettingChanged); ev.detail["to"] == nil {
		t.Errorf("audit detail = %v, want the new value", ev.detail)
	}
	// null clears the global value: the setting inherits again.
	h.do(t, http.MethodPut, PathPrefix+"settings?scope=global", `{"values":{"console.pollInterval":null}}`, withBearer(token))
	if v, _ := s.Get("console.pollInterval"); v.Provider != setting.ProviderDefault {
		t.Errorf("after clearing pollInterval comes from %s", v.Provider)
	}

	for body, want := range map[string]int{
		`{"values":{"console.pollInterval":"100ms"}}`: http.StatusBadRequest, // invalid
		`{"values":{"server.listen":":1"}}`:           http.StatusForbidden,  // the deployment's
		`{"values":{"remote.access":"allow"}}`:        http.StatusBadRequest, // Remote's own page
		`{"values":{"no.such":"x"}}`:                  http.StatusBadRequest,
	} {
		resp := h.do(t, http.MethodPut, PathPrefix+"settings?scope=global", body, withBearer(token))
		if resp.StatusCode != want {
			t.Errorf("PUT %s = %d, want %d", body, resp.StatusCode, want)
		}
	}
	resp = h.do(t, http.MethodPut, PathPrefix+"settings?scope=global", `{"values":{"console.pollInterval":"100ms"}}`, withBearer(token))
	if body := decode(t, resp); body["setting"] != "console.pollInterval" {
		t.Errorf("400 body = %v, want it to name the setting", body)
	}
}

func TestAnOrdinaryAccountSeesOnlyItsOwnSettings(t *testing.T) {
	h := newWriteHarness(t)
	s := withSettings(t, h, "")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	token := h.tokenFor(t, "alice")

	if resp := h.do(t, http.MethodGet, PathPrefix+"settings?scope=global", "", withBearer(token)); resp.StatusCode != http.StatusForbidden {
		t.Errorf("global as an ordinary account = %d, want 403", resp.StatusCode)
	}
	mine := settingsByName(t, decode(t, h.do(t, http.MethodGet, PathPrefix+"settings?scope=user", "", withBearer(token))))
	conf := mine[setting.DeviceLoginConfirmation]
	if conf == nil || conf["writable"] != true || conf["value"] != "false" {
		t.Fatalf("confirmation = %v, want off and writable", conf)
	}
	if remote := mine[setting.RemoteAccess]; remote == nil || remote["writable"] != false {
		t.Errorf("remote.access = %v, want shown (the user role holds remote:enable) and read-only", remote)
	}
	if _, ok := mine["console.pollInterval"]; ok {
		t.Error("a global-only setting is on the personal page")
	}
	resp := h.do(t, http.MethodPut, PathPrefix+"settings?scope=user",
		`{"values":{"identity.deviceLoginConfirmation":"true"}}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT own confirmation = %d", resp.StatusCode)
	}
	if v, _ := s.ForUser(context.Background(), setting.DeviceLoginConfirmation, alice.ID); v.Value != "true" || v.Provider != setting.ProviderUser {
		t.Errorf("alice's confirmation = %+v", v)
	}
	if resp := h.do(t, http.MethodPut, PathPrefix+"settings?scope=user",
		`{"values":{"remote.access":"allow"}}`, withBearer(token)); resp.StatusCode == http.StatusOK {
		t.Error("an account changed its own Remote setting (RM-003 keeps that with remote:manage)")
	}
}

func TestATunnelDomainIsAddedAndCannotGoWhileTunnelsAreOpen(t *testing.T) {
	h := newWriteHarness(t)
	s := withSettings(t, h, "")
	open := true
	s.CanRemove = func(context.Context, string, setting.Item) error {
		if open {
			return &setting.InvalidError{Name: setting.ListDomains, Reason: "a tunnel domain cannot be removed while tunnels are open"}
		}
		return nil
	}
	_, token := h.admin(t, "root")
	resp := h.do(t, http.MethodPut, PathPrefix+"settings?scope=global",
		`{"values":{"domains.0.id":"extra","domains.0.host":"extra.example.com"}}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("adding a domain = %d", resp.StatusCode)
	}
	body := decode(t, resp)
	lists, _ := body["lists"].([]interface{})
	var domains map[string]interface{}
	for _, l := range lists {
		if l.(map[string]interface{})["name"] == setting.ListDomains {
			domains = l.(map[string]interface{})
		}
	}
	items, _ := domains["items"].([]interface{})
	if len(items) != 1 || !strings.Contains(items[0].(map[string]interface{})["fields"].(map[string]interface{})["host"].(string), "extra") {
		t.Fatalf("domains = %v", domains)
	}
	resp = h.do(t, http.MethodPut, PathPrefix+"settings?scope=global",
		`{"values":{"domains.0.id":null,"domains.0.host":null}}`, withBearer(token))
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("removing it with tunnels open = %d, want 400", resp.StatusCode)
	}
	open = false
	resp = h.do(t, http.MethodPut, PathPrefix+"settings?scope=global",
		`{"values":{"domains.0.id":null,"domains.0.host":null}}`, withBearer(token))
	if resp.StatusCode != http.StatusOK || len(s.Items(setting.ListDomains)) != 0 {
		t.Errorf("removing it with none open = %d, items %v", resp.StatusCode, s.Items(setting.ListDomains))
	}
}
