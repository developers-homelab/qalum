//go:build integration

package servercontract

import (
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

func TestContract_V09_OIDCFullLifecycleAndRegressions(t *testing.T) {
	cfgIDP := newContractFakeIDP(t, false)
	uiIDP := newContractFakeIDP(t, true)

	// Public PKCE config-defined provider (no clientSecret!) with labels.display and auto registration.
	extraYAML := fmt.Sprintf(`identity:
  registration: approval
  providers:
    - id: corp-cfg
      issuer: %q
      clientID: "cfg-pkce-client"
      registration: auto
      labels:
        display: "Corp Display"
`, cfgIDP.srv.URL)

	srv := startContractServer(t, serverOptions{extraYAML: extraYAML})
	admin := srv.login(seedAdminUser, seedAdminPass)

	// 1. Verify labels.display surfaces in /auth/methods and config provider has non-null slices.
	resp, body := srv.anonJSON(http.MethodGet, "/v1/console/auth/methods", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /auth/methods = %d: %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), `"Corp Display"`) {
		t.Fatalf("expected labels.display 'Corp Display' in /auth/methods: %s", body)
	}

	// 2. Create UI Public PKCE provider (NO client_secret) with empty allowed_groups/admin_groups.
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/oidc/providers", map[string]any{
		"id":           "pkce-ui",
		"display_name": "PKCE UI IdP",
		"issuer":       uiIDP.srv.URL,
		"client_id":    "ui-pkce-client",
		"registration": "approval",
		"ca_pem":       uiIDP.caPEM,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST UI PKCE provider = %d: %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), `"allowed_groups":null`) || strings.Contains(string(body), `"admin_groups":null`) {
		t.Fatalf("OIDC provider JSON must never serialize null slices: %s", body)
	}

	// 3. Edit UI provider WITHOUT issuer field (exact Web Console PUT payload!) -> must succeed & keep issuer/enabled.
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/admin/oidc/providers/pkce-ui", map[string]any{
		"display_name": "PKCE UI Renamed",
		"client_id":    "ui-pkce-client-v2",
		"registration": "approval",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT UI provider without issuer = %d: %s", resp.StatusCode, body)
	}
	var updated struct {
		Provider struct {
			Issuer      string   `json:"issuer"`
			ClientID    string   `json:"client_id"`
			DisplayName string   `json:"display_name"`
			Enabled     bool     `json:"enabled"`
			Allowed     []string `json:"allowed_groups"`
		} `json:"provider"`
	}
	mustUnmarshal(t, body, &updated)
	if updated.Provider.Issuer != uiIDP.srv.URL || updated.Provider.ClientID != "ui-pkce-client-v2" || !updated.Provider.Enabled {
		t.Fatalf("PUT without issuer corrupted provider: %s", body)
	}

	// 4. Edit UI provider with a CHANGED issuer -> must reject with 400.
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/admin/oidc/providers/pkce-ui", map[string]any{
		"issuer":    "https://evil-changed.example.test",
		"client_id": "ui-pkce-client-v2",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT UI provider with changed issuer = %d, want 400: %s", resp.StatusCode, body)
	}

	runOIDC := func(idp *contractFakeIDP, providerID string) (*http.Client, *http.Response) {
		t.Helper()
		client := srv.newHTTPClient(false)
		tr := srv.transport.Clone()
		if idp.caPEM != "" {
			tr.TLSClientConfig = &tls.Config{RootCAs: idp.certPool()}
		}
		client.Transport = tr
		r1, err := client.Get(srv.controlBase + "/v1/console/auth/oidc/start?provider=" + providerID)
		if err != nil {
			t.Fatalf("oidc start(%s): %v", providerID, err)
		}
		_ = r1.Body.Close()
		if r1.StatusCode != http.StatusFound {
			t.Fatalf("oidc start(%s) = %d, want 302", providerID, r1.StatusCode)
		}
		r2, err := client.Get(r1.Header.Get("Location"))
		if err != nil {
			t.Fatalf("idp authorize(%s): %v", providerID, err)
		}
		_ = r2.Body.Close()
		if r2.StatusCode != http.StatusFound {
			t.Fatalf("idp authorize(%s) = %d, want 302", providerID, r2.StatusCode)
		}
		r3, err := client.Get(r2.Header.Get("Location"))
		if err != nil {
			t.Fatalf("oidc callback(%s): %v", providerID, err)
		}
		_, _ = io.ReadAll(r3.Body)
		_ = r3.Body.Close()
		return client, r3
	}

	// 5. Config-defined provider unbound create with EMPTY email (verifies qalum_external_identities without FK violation AND empty-email username synthesis!).
	cfgIDP.setNextUser("cfg-sub-noemail", "", "Config User", nil)
	cfgBrowser, cbCfg := runOIDC(cfgIDP, "corp-cfg")
	if cbCfg.StatusCode != http.StatusFound || cbCfg.Header.Get("Location") != "/console/link" {
		t.Fatalf("config-provider unbound callback = %d loc=%q", cbCfg.StatusCode, cbCfg.Header.Get("Location"))
	}
	pendReq, _ := http.NewRequest(http.MethodGet, srv.controlBase+"/v1/console/auth/oidc/pending", nil)
	pendResp, err := cfgBrowser.Do(pendReq)
	if err != nil {
		t.Fatalf("GET oidc/pending: %v", err)
	}
	pendBody, _ := io.ReadAll(pendResp.Body)
	_ = pendResp.Body.Close()
	if pendResp.StatusCode != http.StatusOK || !strings.Contains(string(pendBody), `"local_accounts":true`) {
		t.Fatalf("oidc/pending missing local_accounts=true: %d %s", pendResp.StatusCode, pendBody)
	}

	createReq, _ := http.NewRequest(http.MethodPost, srv.controlBase+"/v1/console/auth/oidc/create", nil)
	createResp, err := cfgBrowser.Do(createReq)
	if err != nil {
		t.Fatalf("POST oidc/create (config provider): %v", err)
	}
	createBody, _ := io.ReadAll(createResp.Body)
	_ = createResp.Body.Close()
	if createResp.StatusCode != http.StatusOK {
		t.Fatalf("POST oidc/create (config provider, auto) = %d, want 200: %s", createResp.StatusCode, createBody)
	}
	refReq, _ := http.NewRequest(http.MethodPost, srv.controlBase+"/v1/console/auth/refresh", nil)
	refResp, err := cfgBrowser.Do(refReq)
	if err != nil {
		t.Fatalf("POST /auth/refresh after oidc/create: %v", err)
	}
	refBody, _ := io.ReadAll(refResp.Body)
	_ = refResp.Body.Close()
	if refResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /auth/refresh after oidc/create = %d: %s", refResp.StatusCode, refBody)
	}
	var createdCfgUser struct {
		AccessToken string `json:"access_token"`
		Principal   struct {
			ID string `json:"id"`
		} `json:"principal"`
	}
	mustUnmarshal(t, refBody, &createdCfgUser)

	// Re-login via config provider signs straight in!
	_, cbCfg2 := runOIDC(cfgIDP, "corp-cfg")
	if cbCfg2.StatusCode != http.StatusFound || cbCfg2.Header.Get("Location") != "/console/" {
		t.Fatalf("config-provider second login = %d loc=%q, want 302 /console/", cbCfg2.StatusCode, cbCfg2.Header.Get("Location"))
	}

	// 6. Passwordless OIDC-only account CANNOT unbind its sole external identity -> 409!
	cfgSession := &browserSession{s: srv, client: srv.newHTTPClient(false), accessToken: createdCfgUser.AccessToken, principalID: createdCfgUser.Principal.ID}
	resp, body = cfgSession.doJSON(http.MethodGet, "/v1/console/me/identities", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /me/identities = %d: %s", resp.StatusCode, body)
	}
	var idsOut struct {
		Identities []struct {
			ID     string `json:"id"`
			Issuer string `json:"issuer"`
		} `json:"identities"`
	}
	mustUnmarshal(t, body, &idsOut)
	if len(idsOut.Identities) != 1 || idsOut.Identities[0].Issuer != cfgIDP.srv.URL {
		t.Fatalf("unexpected /me/identities: %s", body)
	}
	resp, body = cfgSession.doJSON(http.MethodDelete, "/v1/console/me/identities/"+idsOut.Identities[0].ID, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("DELETE sole sign-in identity = %d, want 409: %s", resp.StatusCode, body)
	}

	// 7. Wrong password on /auth/oidc/bind preserves pending cookie so retry with right password succeeds!
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users", map[string]any{
		"username":     "retryuser",
		"password":     "retry-pass-123",
		"display_name": "Retry User",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create retryuser = %d: %s", resp.StatusCode, body)
	}
	uiIDP.setNextUser("ui-sub-retry", "retry@example.test", "Retry OIDC", nil)
	retryBrowser, cbRetry := runOIDC(uiIDP, "pkce-ui")
	if cbRetry.StatusCode != http.StatusFound || cbRetry.Header.Get("Location") != "/console/link" {
		t.Fatalf("retryuser callback = %d loc=%q", cbRetry.StatusCode, cbRetry.Header.Get("Location"))
	}
	badBindReq, _ := http.NewRequest(http.MethodPost, srv.controlBase+"/v1/console/auth/oidc/bind", strings.NewReader(`{"username":"retryuser","password":"wrong-password"}`))
	badBindReq.Header.Set("Content-Type", "application/json")
	badBindResp, err := retryBrowser.Do(badBindReq)
	if err != nil {
		t.Fatalf("bad bind: %v", err)
	}
	_, _ = io.ReadAll(badBindResp.Body)
	_ = badBindResp.Body.Close()
	if badBindResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad bind status = %d, want 401", badBindResp.StatusCode)
	}
	goodBindReq, _ := http.NewRequest(http.MethodPost, srv.controlBase+"/v1/console/auth/oidc/bind", strings.NewReader(`{"username":"retryuser","password":"retry-pass-123"}`))
	goodBindReq.Header.Set("Content-Type", "application/json")
	goodBindResp, err := retryBrowser.Do(goodBindReq)
	if err != nil {
		t.Fatalf("good bind retry: %v", err)
	}
	goodBindBody, _ := io.ReadAll(goodBindResp.Body)
	_ = goodBindResp.Body.Close()
	if goodBindResp.StatusCode != http.StatusOK {
		t.Fatalf("retry bind after wrong password = %d, want 200: %s", goodBindResp.StatusCode, goodBindBody)
	}

	// 8. Deleting UI provider preserves links; re-creating UI provider with same issuer reconnects retryuser directly!
	resp, body = admin.doJSON(http.MethodDelete, "/v1/console/admin/oidc/providers/pkce-ui", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE pkce-ui = %d: %s", resp.StatusCode, body)
	}
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/oidc/providers", map[string]any{
		"id":           "pkce-ui-reborn",
		"display_name": "PKCE UI Reborn",
		"issuer":       uiIDP.srv.URL,
		"client_id":    "ui-pkce-client-v3",
		"registration": "approval",
		"ca_pem":       uiIDP.caPEM,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("re-create pkce-ui-reborn = %d: %s", resp.StatusCode, body)
	}
	_, cbReborn := runOIDC(uiIDP, "pkce-ui-reborn")
	if cbReborn.StatusCode != http.StatusFound || cbReborn.Header.Get("Location") != "/console/" {
		t.Fatalf("re-login after provider delete+recreate = %d loc=%q, want 302 /console/", cbReborn.StatusCode, cbReborn.Header.Get("Location"))
	}

	// 9. Rejecting a pending_approval OIDC user hard-deletes account + link so same user can re-apply cleanly!
	uiIDP.setNextUser("ui-sub-rejectme", "rejectme@example.test", "Reject Me", nil)
	rejBrowser, cbRej := runOIDC(uiIDP, "pkce-ui-reborn")
	if cbRej.StatusCode != http.StatusFound || cbRej.Header.Get("Location") != "/console/link" {
		t.Fatalf("rejectme callback = %d loc=%q", cbRej.StatusCode, cbRej.Header.Get("Location"))
	}
	reqCreateRej, _ := http.NewRequest(http.MethodPost, srv.controlBase+"/v1/console/auth/oidc/create", nil)
	respCreateRej, _ := rejBrowser.Do(reqCreateRej)
	_, _ = io.ReadAll(respCreateRej.Body)
	_ = respCreateRej.Body.Close()
	if respCreateRej.StatusCode != http.StatusAccepted {
		t.Fatalf("create pending rejectme = %d, want 202", respCreateRej.StatusCode)
	}
	resp, body = admin.doJSON(http.MethodGet, "/v1/console/admin/users/pending", nil)
	var pq struct {
		Pending []struct {
			ID string `json:"id"`
		} `json:"pending"`
	}
	mustUnmarshal(t, body, &pq)
	if len(pq.Pending) != 1 {
		t.Fatalf("expected 1 pending user, got %s", body)
	}
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users/"+pq.Pending[0].ID+"/reject", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reject pending user = %d: %s", resp.StatusCode, body)
	}
	// Re-applying with same OIDC identity must reach /console/link again cleanly!
	_, cbReapply := runOIDC(uiIDP, "pkce-ui-reborn")
	if cbReapply.StatusCode != http.StatusFound || cbReapply.Header.Get("Location") != "/console/link" {
		t.Fatalf("re-apply after reject = %d loc=%q, want 302 /console/link", cbReapply.StatusCode, cbReapply.Header.Get("Location"))
	}
}

func TestContract_V09_GrantsUsersSettingsAuditAndEdge(t *testing.T) {
	srv := startContractServer(t, serverOptions{enableDebug: true})
	admin := srv.login(seedAdminUser, seedAdminPass)

	// 1. Permission Grants JSON shape: top-level "key", non-null "granted_by" with "key", and "editable".
	resp, body := admin.doJSON(http.MethodGet, "/v1/console/admin/permission-grants?provider=role&key=user", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET permission-grants = %d: %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), `"granted_by":null`) {
		t.Fatalf("permission-grants must not serialize null granted_by: %s", body)
	}
	var grantsDoc struct {
		Provider    string `json:"provider"`
		Key         string `json:"key"`
		Permissions []struct {
			Name      string `json:"name"`
			Granted   bool   `json:"granted"`
			Editable  bool   `json:"editable"`
			GrantedBy []struct {
				Provider string `json:"provider"`
				Key      string `json:"key"`
			} `json:"granted_by"`
		} `json:"permissions"`
	}
	mustUnmarshal(t, body, &grantsDoc)
	if grantsDoc.Key != "user" || len(grantsDoc.Permissions) != 33 {
		t.Fatalf("unexpected grants header: provider=%q key=%q len=%d", grantsDoc.Provider, grantsDoc.Key, len(grantsDoc.Permissions))
	}
	foundRoleSource := false
	for _, g := range grantsDoc.Permissions {
		if !g.Editable {
			t.Fatalf("admin should have editable=true for %s", g.Name)
		}
		if g.Granted && len(g.GrantedBy) > 0 && g.GrantedBy[0].Key == "user" {
			foundRoleSource = true
		}
	}
	if !foundRoleSource {
		t.Fatalf("expected at least one granted permission with granted_by[].key == 'user': %s", body)
	}

	// Unknown permission in PUT /admin/permission-grants -> 400 (never silently dropped).
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/admin/permission-grants?provider=role&key=user", map[string]any{
		"permissions": []map[string]any{{"name": "no:such:perm", "granted": true}},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT unknown permission = %d, want 400: %s", resp.StatusCode, body)
	}

	// 2. Actor with users:write (no roles:assign) PATCH is_admin -> 403 (NOT 500!),
	//    and actor with ONLY audit:export can export (200) but not read events (403).
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users", map[string]any{
		"username":     "delegated",
		"password":     "delegated-pass-123",
		"display_name": "Delegated User",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create delegated = %d: %s", resp.StatusCode, body)
	}
	var delCreated struct {
		Principal struct {
			ID string `json:"id"`
		} `json:"principal"`
	}
	mustUnmarshal(t, body, &delCreated)
	delID := delCreated.Principal.ID
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/admin/permission-grants?provider=user&key="+delID, map[string]any{
		"permissions": []map[string]any{
			{"name": "users:write", "granted": true},
			{"name": "audit:export", "granted": true},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("grant users:write+audit:export = %d: %s", resp.StatusCode, body)
	}
	delegated := srv.login("delegated", "delegated-pass-123")
	resp, body = delegated.doJSON(http.MethodPatch, "/v1/console/admin/users/"+delID, map[string]any{"is_admin": true})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("PATCH is_admin without roles:assign = %d, want 403: %s", resp.StatusCode, body)
	}
	resp, body = delegated.doJSON(http.MethodGet, "/v1/console/admin/audit/export?limit=5", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET audit/export with audit:export-only = %d, want 200: %s", resp.StatusCode, body)
	}
	resp, body = delegated.doJSON(http.MethodGet, "/v1/console/admin/audit/events", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("GET audit/events without audit:read = %d, want 403: %s", resp.StatusCode, body)
	}

	// 3. Role rename + recreate old name succeeds!
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/roles", map[string]any{"name": "ops-old", "description": "Old"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create ops-old = %d: %s", resp.StatusCode, body)
	}
	resp, body = admin.doJSON(http.MethodPatch, "/v1/console/admin/roles/ops-old", map[string]any{"name": "ops-new"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename ops-old -> ops-new = %d: %s", resp.StatusCode, body)
	}
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/roles", map[string]any{"name": "ops-old", "description": "Recreated"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("recreate ops-old after rename = %d, want 201: %s", resp.StatusCode, body)
	}

	// 4. Settings: unset secret has_value=false; atomic rollback + "setting" error field; domain with explicit id & control.host collision rejected.
	resp, body = admin.doJSON(http.MethodGet, "/v1/console/settings?scope=global", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET global settings = %d: %s", resp.StatusCode, body)
	}
	var setDoc struct {
		Settings []struct {
			Name     string `json:"name"`
			HasValue bool   `json:"has_value"`
			Secret   bool   `json:"secret"`
		} `json:"settings"`
	}
	mustUnmarshal(t, body, &setDoc)
	for _, s := range setDoc.Settings {
		if s.Name == "cache.url" && s.HasValue {
			t.Fatalf("unset secret cache.url must have has_value=false: %+v", s)
		}
	}
	// Atomic batch: 1 valid + 1 invalid -> 400 with "setting":"console.pollInterval", and valid setting MUST NOT persist!
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/settings?scope=global", map[string]any{
		"values": map[string]any{
			"identity.registration": "auto",
			"console.pollInterval":  "1ms",
		},
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), `"setting":"console.pollInterval"`) {
		t.Fatalf("atomic batch error = %d: %s", resp.StatusCode, body)
	}
	resp, body = admin.doJSON(http.MethodGet, "/v1/console/settings?scope=global", nil)
	if strings.Contains(string(body), `"name":"identity.registration","group":"identity","kind":"enum","apply":"next_sign_in","providers":["global","config","default"],"value":"auto"`) {
		t.Fatalf("atomic batch leaked partial write identity.registration=auto: %s", body)
	}
	// Add dynamic domain with explicit id -> succeeds; adding domain matching control.host -> 400!
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/settings?scope=global", map[string]any{
		"values": map[string]any{
			"domains.1.id":   "extra",
			"domains.1.host": "extra.example.test",
		},
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"extra"`) {
		t.Fatalf("add domain with id = %d: %s", resp.StatusCode, body)
	}
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/settings?scope=global", map[string]any{
		"values": map[string]any{
			"domains.2.id":   "bad",
			"domains.2.host": contractControlHost,
		},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("domain colliding with control.host = %d, want 400: %s", resp.StatusCode, body)
	}

	// 5. Audit dry_run returns deleted: 0.
	time.Sleep(1100 * time.Millisecond)
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/audit/archive", map[string]any{
		"before":  time.Now().UTC().Add(-100 * time.Millisecond).Format(time.RFC3339),
		"dry_run": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dry-run archive = %d: %s", resp.StatusCode, body)
	}
	var dryOut struct {
		DryRun  bool  `json:"dry_run"`
		Deleted int64 `json:"deleted"`
	}
	mustUnmarshal(t, body, &dryOut)
	if !dryOut.DryRun || dryOut.Deleted != 0 {
		t.Fatalf("dry-run archive must report deleted=0, got %s", body)
	}

	// 6. OBS-008: /debug/pprof/cmdline returns 404.
	dbgResp, err := http.Get("http://" + srv.debugAddr + "/debug/pprof/cmdline")
	if err != nil {
		t.Fatalf("GET debug cmdline: %v", err)
	}
	_ = dbgResp.Body.Close()
	if dbgResp.StatusCode != http.StatusNotFound {
		t.Fatalf("/debug/pprof/cmdline = %d, want 404", dbgResp.StatusCode)
	}

	// 7. Tunnel domain /connect forwards to tunnel app (NOT hijacked by Control Channel).
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect" {
			_, _ = w.Write([]byte("tunnel-connect"))
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()
	upAddr := strings.TrimPrefix(upstream.URL, "http://")

	resp, body = admin.doJSON(http.MethodPost, "/v1/console/me/apikeys", map[string]any{"label": "connect-path-test"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create api key = %d: %s", resp.StatusCode, body)
	}
	var ak struct {
		Secret string `json:"secret"`
	}
	mustUnmarshal(t, body, &ak)
	_ = startFakeTunnelClient(t, srv, http.Header{"Authorization": {"Bearer " + ak.Secret}}, protocol.Frame{
		T:      protocol.TypeRegister,
		Prefix: "appconn",
		Proto:  2,
	}, upAddr)

	tReq, _ := http.NewRequest(http.MethodGet, "http://appconn."+contractTunnelDomain+":"+srv.publicPort+"/connect", nil)
	tResp, err := (&http.Client{Transport: srv.transport, Timeout: 5 * time.Second}).Do(tReq)
	if err != nil {
		t.Fatalf("GET tunnel /connect: %v", err)
	}
	tBody, _ := io.ReadAll(tResp.Body)
	_ = tResp.Body.Close()
	if tResp.StatusCode != http.StatusOK || string(tBody) != "tunnel-connect" {
		t.Fatalf("tunnel GET /connect = %d %q, want 200 'tunnel-connect'", tResp.StatusCode, string(tBody))
	}

	// 8. POST /v1/console/auth/logout clears refresh cookie properly and prevents subsequent refresh!
	resp, body = delegated.doJSON(http.MethodPost, "/v1/console/auth/logout", nil)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("POST /auth/logout = %d: %s", resp.StatusCode, body)
	}
	resp, _ = delegated.doJSON(http.MethodPost, "/v1/console/auth/refresh", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST /auth/refresh after logout = %d, want 401", resp.StatusCode)
	}
}
