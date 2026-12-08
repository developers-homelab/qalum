//go:build integration

package servercontract

import (
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestContractAuthSessionRefreshReplayAndAccountLifecycle(t *testing.T) {
	srv := startContractServer(t, serverOptions{})

	// 1. Seeded admin signs in via local password and receives refresh cookie + access token.
	admin := srv.login(seedAdminUser, seedAdminPass)

	resp, body := admin.doJSON(http.MethodGet, "/v1/console/me", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /me = %d: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	var me struct {
		Principal struct {
			ID          string   `json:"id"`
			DisplayName string   `json:"display_name"`
			Status      string   `json:"status"`
			Roles       []string `json:"roles"`
		} `json:"principal"`
		Permissions []string `json:"permissions"`
		SessionID   string   `json:"session_id"`
	}
	mustUnmarshal(t, body, &me)
	if me.Principal.DisplayName != seedAdminName || me.Principal.Status != "active" || me.SessionID == "" {
		t.Fatalf("unexpected /me payload: %s", body)
	}
	if len(me.Permissions) == 0 {
		t.Fatalf("seeded admin resolved no permissions: %s", body)
	}

	// 2. PATCH /v1/console/me updates own display name.
	resp, body = admin.doJSON(http.MethodPatch, "/v1/console/me", map[string]any{"display_name": "Root Operator"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /me = %d: %s", resp.StatusCode, body)
	}
	var patched struct {
		Principal struct {
			DisplayName string `json:"display_name"`
		} `json:"principal"`
	}
	mustUnmarshal(t, body, &patched)
	if patched.Principal.DisplayName != "Root Operator" {
		t.Fatalf("display_name = %q, want Root Operator", patched.Principal.DisplayName)
	}

	// 3. Last-admin guard (CN-024): suspending or deleting the sole admin must be refused with 409.
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users/"+admin.principalID+"/suspend", nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("suspend sole admin = %d, want 409: %s", resp.StatusCode, body)
	}
	resp, body = admin.doJSON(http.MethodDelete, "/v1/console/admin/users/"+admin.principalID, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("delete sole admin = %d, want 409: %s", resp.StatusCode, body)
	}

	// 4. Create a standard local user via admin API.
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users", map[string]any{
		"username":     "alice",
		"password":     "alice-password-123",
		"display_name": "Alice Dev",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create user alice = %d: %s", resp.StatusCode, body)
	}
	var created struct {
		Principal struct {
			ID string `json:"id"`
		} `json:"principal"`
	}
	mustUnmarshal(t, body, &created)
	aliceID := created.Principal.ID

	// 5. Refresh token rotation & replay family revocation (CN-014).
	aliceS1 := srv.login("alice", "alice-password-123")
	refreshURL, _ := url.Parse(srv.controlBase + "/v1/console/auth/refresh")
	initialCookies := aliceS1.client.Jar.Cookies(refreshURL)
	if len(initialCookies) == 0 {
		t.Fatalf("expected qalum_console_refresh cookie on login")
	}
	oldRefreshCookie := *initialCookies[0]

	// First refresh rotates token cleanly.
	resp, body = aliceS1.doJSON(http.MethodPost, "/v1/console/auth/refresh", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first refresh = %d: %s", resp.StatusCode, body)
	}
	var refreshed struct {
		AccessToken string `json:"access_token"`
	}
	mustUnmarshal(t, body, &refreshed)
	aliceS1.accessToken = refreshed.AccessToken

	// Replaying the already-rotated cookie must fail with 401 AND revoke the entire session.
	replayClient := srv.newHTTPClient(false)
	replayReq, _ := http.NewRequest(http.MethodPost, srv.controlBase+"/v1/console/auth/refresh", nil)
	replayReq.AddCookie(&oldRefreshCookie)
	replayResp, err := replayClient.Do(replayReq)
	if err != nil {
		t.Fatalf("replay refresh: %v", err)
	}
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed refresh = %d, want 401", replayResp.StatusCode)
	}
	// Session is now revoked: subsequent refresh with rotated cookie must also fail.
	resp, _ = aliceS1.doJSON(http.MethodPost, "/v1/console/auth/refresh", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("post-reuse refresh = %d, want 401", resp.StatusCode)
	}

	// 6. Password change keeps current session and revokes other browser sessions.
	aliceCur := srv.login("alice", "alice-password-123")
	aliceOther := srv.login("alice", "alice-password-123")

	resp, body = aliceCur.doJSON(http.MethodPost, "/v1/console/me/password", map[string]any{
		"current_password": "alice-password-123",
		"new_password":     "alice-password-456",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("change password = %d: %s", resp.StatusCode, body)
	}
	if r, b := aliceCur.doJSON(http.MethodGet, "/v1/console/me", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("current session after password change = %d: %s", r.StatusCode, b)
	}
	if r, b := aliceOther.doJSON(http.MethodGet, "/v1/console/me", nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("other session after password change = %d, want 401: %s", r.StatusCode, b)
	}

	// 7. Suspend immediately invalidates session and blocks login; resume restores login.
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users/"+aliceID+"/suspend", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("suspend alice = %d: %s", resp.StatusCode, body)
	}
	if r, b := aliceCur.doJSON(http.MethodGet, "/v1/console/me", nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("suspended user /me = %d, want 401: %s", r.StatusCode, b)
	}
	if r, _ := srv.anonJSON(http.MethodPost, "/v1/console/auth/login", map[string]any{
		"username": "alice", "password": "alice-password-456",
	}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("suspended user login = %d, want 401 (CN-019)", r.StatusCode)
	}

	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users/"+aliceID+"/resume", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resume alice = %d: %s", resp.StatusCode, body)
	}
	resumed := srv.login("alice", "alice-password-456")
	if r, b := resumed.doJSON(http.MethodPost, "/v1/console/auth/logout", nil); r.StatusCode != http.StatusOK && r.StatusCode != http.StatusNoContent {
		t.Fatalf("logout = %d: %s", r.StatusCode, b)
	}
	if r, _ := resumed.doJSON(http.MethodGet, "/v1/console/me", nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("logged-out session /me = %d, want 401", r.StatusCode)
	}
}

func TestContractSeedAdminCLI(t *testing.T) {
	if strings.TrimSpace(t.Name()) != "" && filepath.IsAbs(builtSeedAdminBin) {
		// Only applies to embedded SQLite deployments (seedadmin opens SQLite -db directly).
	}
	dataDir := t.TempDir()
	cmd := exec.Command(builtSeedAdminBin, "-db", dataDir, "-user", "bootadmin", "-password", "boot-secret-999")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("seedadmin failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "bootadmin") {
		t.Fatalf("seedadmin output missing username: %s", out)
	}

	// Start server without seed: config pointing at the same dataDir; bootadmin must log in with admin perms.
	srv := startContractServer(t, serverOptions{
		disableSeed: true,
		dataDir:     dataDir,
	})
	boot := srv.login("bootadmin", "boot-secret-999")
	resp, body := boot.doJSON(http.MethodGet, "/v1/console/admin/users", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bootadmin GET /admin/users = %d: %s", resp.StatusCode, body)
	}
}
