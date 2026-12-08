//go:build integration

package servercontract

import (
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestContractOIDCDualSourceSelfSignedCAAndUnboundFlows(t *testing.T) {
	// 1. Config-defined HTTP IdP (read-only) + UI-created HTTPS self-signed CA IdP.
	cfgIDP := newContractFakeIDP(t, false)
	uiIDP := newContractFakeIDP(t, true)

	extraYAML := fmt.Sprintf(`identity:
  registration: approval
  providers:
    - id: corp-cfg
      issuer: %q
      clientID: "cfg-client"
      clientSecret: "cfg-secret"
      labels:
        en: "Corp Config"
`, cfgIDP.srv.URL)

	srv := startContractServer(t, serverOptions{extraYAML: extraYAML})
	admin := srv.login(seedAdminUser, seedAdminPass)

	// 2. Config provider appears as source="config", editable=false, and refuses PUT/DELETE with 409.
	resp, body := admin.doJSON(http.MethodGet, "/v1/console/admin/oidc/providers", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list oidc providers = %d: %s", resp.StatusCode, body)
	}
	var listResp struct {
		Providers []struct {
			ID       string `json:"id"`
			Source   string `json:"source"`
			Editable bool   `json:"editable"`
		} `json:"providers"`
	}
	mustUnmarshal(t, body, &listResp)
	if len(listResp.Providers) != 1 || listResp.Providers[0].ID != "corp-cfg" ||
		listResp.Providers[0].Source != "config" || listResp.Providers[0].Editable {
		t.Fatalf("unexpected config provider view: %s", body)
	}
	resp, _ = admin.doJSON(http.MethodDelete, "/v1/console/admin/oidc/providers/corp-cfg", nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("DELETE config provider = %d, want 409", resp.StatusCode)
	}

	// 3. Create a UI provider with self-signed CA PEM, allowed_groups, and registration=approval.
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/oidc/providers", map[string]any{
		"id":             "lab-ui",
		"display_name":   "Lab UI IdP",
		"issuer":         uiIDP.srv.URL,
		"client_id":      "ui-client",
		"client_secret":  "ui-secret",
		"groups_claim":   "groups",
		"allowed_groups": []string{"devs"},
		"registration":   "approval",
		"ca_pem":         uiIDP.caPEM,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create ui oidc provider = %d: %s", resp.StatusCode, body)
	}

	// Verify /v1/console/auth/methods lists both providers and local_accounts=true.
	resp, body = srv.anonJSON(http.MethodGet, "/v1/console/auth/methods", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("auth methods = %d: %s", resp.StatusCode, body)
	}
	var methods struct {
		LocalAccounts bool `json:"local_accounts"`
		Providers     []struct {
			ID string `json:"id"`
		} `json:"providers"`
	}
	mustUnmarshal(t, body, &methods)
	if !methods.LocalAccounts || len(methods.Providers) != 2 {
		t.Fatalf("unexpected auth methods: %s", body)
	}

	// Helper to run browser OIDC auth-code + PKCE handshake against uiIDP (self-signed TLS).
	runOIDCLogin := func(providerID string) (*http.Client, *http.Response) {
		t.Helper()
		client := srv.newHTTPClient(false)
		// Allow dialing the self-signed HTTPS fake IdP from our test browser client.
		tr := srv.transport.Clone()
		tr.TLSClientConfig = &tls.Config{RootCAs: uiIDP.certPool()}
		client.Transport = tr

		// Step A: start -> 302 to IdP /authorize
		r1, err := client.Get(srv.controlBase + "/v1/console/auth/oidc/start?provider=" + providerID)
		if err != nil {
			t.Fatalf("oidc start: %v", err)
		}
		_ = r1.Body.Close()
		if r1.StatusCode != http.StatusFound {
			t.Fatalf("oidc start status = %d, want 302", r1.StatusCode)
		}
		authLoc := r1.Header.Get("Location")

		// Step B: IdP /authorize -> 302 to qalum callback
		r2, err := client.Get(authLoc)
		if err != nil {
			t.Fatalf("idp authorize: %v", err)
		}
		_ = r2.Body.Close()
		if r2.StatusCode != http.StatusFound {
			t.Fatalf("idp authorize status = %d, want 302", r2.StatusCode)
		}
		cbLoc := r2.Header.Get("Location")

		// Step C: qalum /v1/console/auth/oidc/callback
		r3, err := client.Get(cbLoc)
		if err != nil {
			t.Fatalf("oidc callback: %v", err)
		}
		_, _ = io.ReadAll(r3.Body)
		_ = r3.Body.Close()
		return client, r3
	}

	// 4. AllowedGroups enforcement: user without "devs" group must be rejected on callback.
	uiIDP.setNextUser("sub-outsider", "outsider@example.test", "Outsider", []string{"guests"})
	_, cbOutsider := runOIDCLogin("lab-ui")
	if loc := cbOutsider.Header.Get("Location"); !strings.Contains(loc, "error") && cbOutsider.StatusCode == http.StatusFound {
		// Check query string for error or non-link redirect
		u, _ := url.Parse(loc)
		if u.Path == "/console/link" {
			t.Fatalf("outsider without allowed group unexpectedly reached /console/link: %s", loc)
		}
	}

	// 5. Unbound user in allowed group -> redirected to /console/link -> create -> 202 pending_approval -> admin approves -> next OIDC login succeeds.
	uiIDP.setNextUser("sub-bob", "bob@example.test", "Bob OIDC", []string{"devs"})
	bobBrowser, cbBob := runOIDCLogin("lab-ui")
	if cbBob.StatusCode != http.StatusFound || cbBob.Header.Get("Location") != "/console/link" {
		t.Fatalf("unbound callback = %d loc=%q, want 302 /console/link", cbBob.StatusCode, cbBob.Header.Get("Location"))
	}

	// GET /v1/console/auth/oidc/pending describes the waiting sign-in.
	pendReq, _ := http.NewRequest(http.MethodGet, srv.controlBase+"/v1/console/auth/oidc/pending", nil)
	pendResp, err := bobBrowser.Do(pendReq)
	if err != nil {
		t.Fatalf("GET oidc/pending: %v", err)
	}
	pendBody, _ := io.ReadAll(pendResp.Body)
	_ = pendResp.Body.Close()
	if pendResp.StatusCode != http.StatusOK || !strings.Contains(string(pendBody), "sub-bob") {
		t.Fatalf("oidc/pending = %d: %s", pendResp.StatusCode, pendBody)
	}

	// POST /v1/console/auth/oidc/create under approval mode returns 202 pending_approval.
	createReq, _ := http.NewRequest(http.MethodPost, srv.controlBase+"/v1/console/auth/oidc/create", nil)
	createResp, err := bobBrowser.Do(createReq)
	if err != nil {
		t.Fatalf("POST oidc/create: %v", err)
	}
	createBody, _ := io.ReadAll(createResp.Body)
	_ = createResp.Body.Close()
	if createResp.StatusCode != http.StatusAccepted || !strings.Contains(string(createBody), "pending_approval") {
		t.Fatalf("oidc/create = %d: %s", createResp.StatusCode, createBody)
	}

	// Admin sees Bob in pending queue and approves him.
	resp, body = admin.doJSON(http.MethodGet, "/v1/console/admin/users/pending", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET pending users = %d: %s", resp.StatusCode, body)
	}
	var pendQueue struct {
		Pending []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"pending"`
		Total int `json:"total"`
	}
	mustUnmarshal(t, body, &pendQueue)
	if pendQueue.Total != 1 || len(pendQueue.Pending) != 1 || pendQueue.Pending[0].DisplayName != "Bob OIDC" {
		t.Fatalf("unexpected pending queue: %s", body)
	}
	bobID := pendQueue.Pending[0].ID

	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users/"+bobID+"/approve", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve bob = %d: %s", resp.StatusCode, body)
	}

	// Next OIDC sign-in for Bob now authenticates directly and sets the refresh cookie!
	bobBrowser2, cbBob2 := runOIDCLogin("lab-ui")
	if cbBob2.StatusCode != http.StatusFound || cbBob2.Header.Get("Location") != "/console/" {
		t.Fatalf("approved bob callback = %d loc=%q, want 302 /console/", cbBob2.StatusCode, cbBob2.Header.Get("Location"))
	}
	refReq, _ := http.NewRequest(http.MethodPost, srv.controlBase+"/v1/console/auth/refresh", nil)
	refResp, err := bobBrowser2.Do(refReq)
	if err != nil {
		t.Fatalf("bob refresh: %v", err)
	}
	refBody, _ := io.ReadAll(refResp.Body)
	_ = refResp.Body.Close()
	if refResp.StatusCode != http.StatusOK || !strings.Contains(string(refBody), bobID) {
		t.Fatalf("bob refresh after approved OIDC = %d: %s", refResp.StatusCode, refBody)
	}

	// 6. AUTH-051: Unbound OIDC sign-in bound to an existing local account using local username+password.
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users", map[string]any{
		"username":     "carol",
		"password":     "carol-password-123",
		"display_name": "Carol Local",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create carol = %d: %s", resp.StatusCode, body)
	}
	uiIDP.setNextUser("sub-carol", "carol@example.test", "Carol OIDC", []string{"devs"})
	carolBrowser, cbCarol := runOIDCLogin("lab-ui")
	if cbCarol.StatusCode != http.StatusFound || cbCarol.Header.Get("Location") != "/console/link" {
		t.Fatalf("unbound carol callback = %d loc=%q", cbCarol.StatusCode, cbCarol.Header.Get("Location"))
	}
	bindPayload := strings.NewReader(`{"username":"carol","password":"carol-password-123"}`)
	bindReq, _ := http.NewRequest(http.MethodPost, srv.controlBase+"/v1/console/auth/oidc/bind", bindPayload)
	bindReq.Header.Set("Content-Type", "application/json")
	bindResp, err := carolBrowser.Do(bindReq)
	if err != nil {
		t.Fatalf("POST oidc/bind: %v", err)
	}
	bindBody, _ := io.ReadAll(bindResp.Body)
	_ = bindResp.Body.Close()
	if bindResp.StatusCode != http.StatusOK {
		t.Fatalf("oidc/bind = %d: %s", bindResp.StatusCode, bindBody)
	}
}

func TestContractOIDCLockoutGuard(t *testing.T) {
	// When localAccounts=false, deleting or disabling the last enabled OIDC provider must return 409 (ErrOIDCLockout).
	idp := newContractFakeIDP(t, false)
	// First start with localAccounts=true to seed admin and create a UI OIDC provider, then restart with localAccounts=false.
	dataDir := t.TempDir()
	srv1 := startContractServer(t, serverOptions{dataDir: dataDir})
	admin1 := srv1.login(seedAdminUser, seedAdminPass)
	keyID, _, priv := srv1.registerAndApproveDevice(admin1, "admin-lockout-box", "lockout-test")

	resp, body := admin1.doJSON(http.MethodPost, "/v1/console/admin/oidc/providers", map[string]any{
		"id":            "only-idp",
		"display_name":  "Only IdP",
		"issuer":        idp.srv.URL,
		"client_id":     "only-client",
		"client_secret": "only-secret",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create only-idp = %d: %s", resp.StatusCode, body)
	}
	// Stop srv1 before restarting on the same SQLite DB.
	srv1.transport.CloseIdleConnections()
	_ = srv1.cmd.Process.Kill()
	_, _ = srv1.cmd.Process.Wait()

	localOff := false
	srv2 := startContractServer(t, serverOptions{
		dataDir:       dataDir,
		disableSeed:   true,
		localAccounts: &localOff,
	})

	// Use device-key-signed management request to try deleting the sole enabled OIDC provider -> must refuse with 409!
	resp, body = srv2.signedDeviceRequest(http.MethodDelete, "/v1/console/admin/oidc/providers/only-idp", nil, keyID, priv)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("DELETE sole OIDC provider with localAccounts=false = %d, want 409: %s", resp.StatusCode, body)
	}
}
