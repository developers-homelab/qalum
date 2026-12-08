//go:build integration

package servercontract

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestContract_RBACPermissionsCustomRolesAndGrants(t *testing.T) {
	srv := startContractServer(t, serverOptions{})
	admin := srv.login(seedAdminUser, seedAdminPass)

	// 1) List permissions: must expose all 33 Qalum permissions.
	resp, body := admin.doJSON(http.MethodGet, "/v1/console/admin/permissions?limit=100", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /admin/permissions = %d: %s", resp.StatusCode, body)
	}
	var permsOut struct {
		Permissions []struct {
			Name  string `json:"name"`
			Group string `json:"group"`
			Scope string `json:"scope"`
		} `json:"permissions"`
	}
	mustUnmarshal(t, body, &permsOut)
	if len(permsOut.Permissions) != 33 {
		t.Fatalf("expected 33 permissions, got %d", len(permsOut.Permissions))
	}

	// 2) Built-in roles cannot be modified or deleted (409).
	resp, body = admin.doJSON(http.MethodPatch, "/v1/console/admin/roles/admin", map[string]any{
		"description": "hacked",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("PATCH built-in role = %d, want 409: %s", resp.StatusCode, body)
	}
	resp, body = admin.doJSON(http.MethodDelete, "/v1/console/admin/roles/user", nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("DELETE built-in role = %d, want 409: %s", resp.StatusCode, body)
	}

	// 3) Custom role CRUD + permission-grants + user role assignment -> takes effect on next request without re-login.
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/roles", map[string]any{
		"name":        "auditor-ext",
		"description": "Read-only audit viewer",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /admin/roles = %d: %s", resp.StatusCode, body)
	}

	resp, body = admin.doJSON(http.MethodPatch, "/v1/console/admin/roles/auditor-ext", map[string]any{
		"name":        "audit-viewer",
		"description": "Renamed audit viewer",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /admin/roles/auditor-ext = %d: %s", resp.StatusCode, body)
	}

	// Grant audit:read to custom role audit-viewer via PUT /admin/permission-grants.
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/admin/permission-grants?provider=role&key=audit-viewer", map[string]any{
		"permissions": []map[string]any{
			{"name": "audit:read", "granted": true},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /admin/permission-grants (role) = %d: %s", resp.StatusCode, body)
	}

	// Create user Eve (no audit:read initially).
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users", map[string]any{
		"username":     "eve",
		"password":     "eve-pass-123",
		"display_name": "Eve Auditor",
		"is_admin":     false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create eve = %d: %s", resp.StatusCode, body)
	}
	var eveCreated struct {
		Principal struct {
			ID string `json:"id"`
		} `json:"principal"`
	}
	mustUnmarshal(t, body, &eveCreated)
	eveID := eveCreated.Principal.ID
	eve := srv.login("eve", "eve-pass-123")

	// Eve cannot read audit events yet (403).
	resp, _ = eve.doJSON(http.MethodGet, "/v1/console/admin/audit/events", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("eve GET audit/events before grant = %d, want 403", resp.StatusCode)
	}

	// Grant role audit-viewer to Eve -> immediate effect on her existing session!
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users/"+eveID+"/roles", map[string]any{
		"role": "audit-viewer",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("grant role = %d: %s", resp.StatusCode, body)
	}
	resp, body = eve.doJSON(http.MethodGet, "/v1/console/admin/audit/events", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("eve GET audit/events after role grant = %d: %s", resp.StatusCode, body)
	}

	// Revoke role audit-viewer from Eve -> immediately 403 again.
	resp, body = admin.doJSON(http.MethodDelete, "/v1/console/admin/users/"+eveID+"/roles/audit-viewer", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke role = %d: %s", resp.StatusCode, body)
	}
	resp, _ = eve.doJSON(http.MethodGet, "/v1/console/admin/audit/events", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("eve GET audit/events after role revoke = %d, want 403", resp.StatusCode)
	}

	// Direct user permission grant via provider=user.
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/admin/permission-grants?provider=user&key="+eveID, map[string]any{
		"permissions": []map[string]any{
			{"name": "audit:read", "granted": true},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /admin/permission-grants (user) = %d: %s", resp.StatusCode, body)
	}
	resp, body = eve.doJSON(http.MethodGet, "/v1/console/admin/audit/events", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("eve GET audit/events after user grant = %d: %s", resp.StatusCode, body)
	}

	// Delete custom role succeeds.
	resp, body = admin.doJSON(http.MethodDelete, "/v1/console/admin/roles/audit-viewer", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE custom role = %d: %s", resp.StatusCode, body)
	}
}

func TestContract_SettingsGlobalUserLockedAndSecretRedaction(t *testing.T) {
	srv := startContractServer(t, serverOptions{pollInterval: "2s"})
	admin := srv.login(seedAdminUser, seedAdminPass)

	// 1) Read global settings: verify locked config value, unlocked default, and secret redaction.
	resp, body := admin.doJSON(http.MethodGet, "/v1/console/settings?scope=global", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /settings?scope=global = %d: %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), seedAdminPass) {
		t.Fatalf("seed.password plaintext leaked in global settings response!")
	}
	var globalDoc struct {
		Scope    string `json:"scope"`
		Settings []struct {
			Name     string `json:"name"`
			Value    string `json:"value"`
			HasValue bool   `json:"has_value"`
			Provider string `json:"provider"`
			Secret   bool   `json:"secret"`
			Locked   bool   `json:"locked"`
			Writable bool   `json:"writable"`
		} `json:"settings"`
	}
	mustUnmarshal(t, body, &globalDoc)

	byName := map[string]struct {
		Value    string
		HasValue bool
		Provider string
		Secret   bool
		Locked   bool
		Writable bool
	}{}
	for _, s := range globalDoc.Settings {
		byName[s.Name] = struct {
			Value    string
			HasValue bool
			Provider string
			Secret   bool
			Locked   bool
			Writable bool
		}{s.Value, s.HasValue, s.Provider, s.Secret, s.Locked, s.Writable}
	}

	// console.pollInterval comes from YAML config and can be overridden globally.
	pi, ok := byName["console.pollInterval"]
	if !ok || pi.Provider != "config" || pi.Value != "2s" || !pi.Writable {
		t.Fatalf("expected console.pollInterval from config (2s, writable), got %+v (found=%v)", pi, ok)
	}
	// server.listen is deployment-only (config-only, not writable via API).
	sl, ok := byName["server.listen"]
	if !ok || sl.Writable {
		t.Fatalf("expected server.listen read-only, got %+v (found=%v)", sl, ok)
	}
	// seed.password is secret -> value=="", has_value==true, secret==true.
	sp, ok := byName["seed.password"]
	if !ok || !sp.Secret || sp.Value != "" || !sp.HasValue {
		t.Fatalf("expected seed.password redacted secret, got %+v (found=%v)", sp, ok)
	}

	// 2) Trying to overwrite a config-defined list item (domains.0.host) returns 409 Conflict (ErrLocked).
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/settings?scope=global", map[string]any{
		"values": map[string]string{
			"domains.0.host": "override.example.test",
		},
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("PUT locked config list item = %d, want 409: %s", resp.StatusCode, body)
	}
	// Trying to write a deployment-only setting (server.listen) returns 403 Forbidden.
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/settings?scope=global", map[string]any{
		"values": map[string]string{
			"server.listen": "127.0.0.1:19999",
		},
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("PUT deployment-only setting = %d, want 403: %s", resp.StatusCode, body)
	}

	// 3) Writing an unlocked global setting (identity.registration) persists and reflects provider="global".
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/settings?scope=global", map[string]any{
		"values": map[string]string{
			"identity.registration": "auto",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT unlocked global setting = %d: %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), `"identity.registration"`) || !strings.Contains(string(body), `"auto"`) {
		t.Fatalf("expected updated identity.registration=auto in response: %s", body)
	}

	// 4) User-scoped setting works via browser session and is forbidden via device key.
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/settings?scope=user", map[string]any{
		"values": map[string]string{
			"identity.deviceLoginConfirmation": "true",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT user setting = %d: %s", resp.StatusCode, body)
	}
	// Clear user override back to inherited with null.
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/settings?scope=user", map[string]any{
		"values": map[string]any{
			"identity.deviceLoginConfirmation": nil,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear user setting = %d: %s", resp.StatusCode, body)
	}
}

func TestContract_AuditEventsExportVerifyAndArchive(t *testing.T) {
	srv := startContractServer(t, serverOptions{})
	admin := srv.login(seedAdminUser, seedAdminPass)

	// Generate distinct auditable events (user creation + role grant + role revoke).
	resp, body := admin.doJSON(http.MethodPost, "/v1/console/admin/users", map[string]any{
		"username":     "frank",
		"password":     "frank-pass-123",
		"display_name": "Frank Target",
		"is_admin":     false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create frank = %d: %s", resp.StatusCode, body)
	}
	var frank struct {
		Principal struct {
			ID string `json:"id"`
		} `json:"principal"`
	}
	mustUnmarshal(t, body, &frank)
	frankID := frank.Principal.ID

	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users/"+frankID+"/roles", map[string]any{"role": "admin"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("grant admin to frank = %d: %s", resp.StatusCode, body)
	}
	resp, body = admin.doJSON(http.MethodDelete, "/v1/console/admin/users/"+frankID+"/roles/admin", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke admin from frank = %d: %s", resp.StatusCode, body)
	}

	// 1) GET /v1/console/admin/audit/events with repeated ?type= filters & verify detail + names map.
	resp, body = admin.doJSON(http.MethodGet, "/v1/console/admin/audit/events?type=role_granted&type=role_revoked", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /admin/audit/events = %d: %s", resp.StatusCode, body)
	}
	var evOut struct {
		Events []struct {
			Seq         int64           `json:"seq"`
			ID          string          `json:"id"`
			EventType   string          `json:"event_type"`
			PrincipalID string          `json:"principal_id"`
			Detail      json.RawMessage `json:"detail"`
		} `json:"events"`
		Names      map[string]string `json:"names"`
		NextCursor string            `json:"next_cursor"`
	}
	mustUnmarshal(t, body, &evOut)
	if len(evOut.Events) < 2 {
		t.Fatalf("expected >= 2 role events, got %d: %s", len(evOut.Events), body)
	}
	seenGranted, seenRevoked := false, false
	for _, ev := range evOut.Events {
		var d struct {
			Role    string `json:"role"`
			ActorID string `json:"actor_id"`
		}
		mustUnmarshal(t, ev.Detail, &d)
		if d.Role != "admin" || d.ActorID != admin.principalID {
			t.Fatalf("unexpected role event detail: %s", ev.Detail)
		}
		if ev.EventType == "role_granted" {
			seenGranted = true
		}
		if ev.EventType == "role_revoked" {
			seenRevoked = true
		}
	}
	if !seenGranted || !seenRevoked {
		t.Fatalf("missing expected role_granted/role_revoked events: %s", body)
	}
	if evOut.Names[frankID] != "Frank Target" || evOut.Names[admin.principalID] != seedAdminName {
		t.Fatalf("expected resolved names map for frank & admin, got %+v", evOut.Names)
	}

	// 2) GET /v1/console/admin/audit/export paginated NDJSON using X-Qalum-Next-Cursor.
	var exportedSeqs []int64
	cursor := ""
	for pageNum := 0; pageNum < 20; pageNum++ {
		path := "/v1/console/admin/audit/export?limit=2"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		resp, body = admin.doJSON(http.MethodGet, path, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("export page %d = %d: %s", pageNum, resp.StatusCode, body)
		}
		ct := resp.Header.Get("Content-Type")
		if !strings.HasPrefix(ct, "application/x-ndjson") {
			t.Fatalf("expected application/x-ndjson, got %q", ct)
		}
		sc := bufio.NewScanner(bytes.NewReader(body))
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var rec struct {
				Seq       int64  `json:"seq"`
				EventType string `json:"event_type"`
			}
			mustUnmarshal(t, []byte(line), &rec)
			exportedSeqs = append(exportedSeqs, rec.Seq)
		}
		next := resp.Header.Get("X-Qalum-Next-Cursor")
		if next == "" {
			break
		}
		if resp.Header.Get("X-Qalum-Truncated") != "true" {
			t.Fatalf("expected X-Qalum-Truncated=true when cursor is present")
		}
		cursor = next
	}
	if len(exportedSeqs) < 4 {
		t.Fatalf("expected >= 4 exported audit records, got %d", len(exportedSeqs))
	}
	// Ascending monotonic seq across pages.
	for i := 1; i < len(exportedSeqs); i++ {
		if exportedSeqs[i] <= exportedSeqs[i-1] {
			t.Fatalf("exported seqs not strictly ascending: %v", exportedSeqs)
		}
	}

	// 3) GET /v1/console/admin/audit/verify -> intact: true, starts_at_seq: 1.
	resp, body = admin.doJSON(http.MethodGet, "/v1/console/admin/audit/verify", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /admin/audit/verify = %d: %s", resp.StatusCode, body)
	}
	var verify1 struct {
		Intact             bool  `json:"intact"`
		StartsAtSeq        int64 `json:"starts_at_seq"`
		ArchivedThroughSeq int64 `json:"archived_through_seq"`
	}
	mustUnmarshal(t, body, &verify1)
	if !verify1.Intact || verify1.StartsAtSeq != 1 {
		t.Fatalf("expected intact chain starting at seq 1, got %s", body)
	}

	// 4) Archive dry_run + real archive + verify joined archive boundary.
	// Wait slightly so cutoff is strictly <= server's now and after the events generated above.
	time.Sleep(1100 * time.Millisecond)
	cutoff := time.Now().UTC().Add(-200 * time.Millisecond).Format(time.RFC3339)

	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/audit/archive", map[string]any{
		"before":  cutoff,
		"dry_run": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("archive dry_run = %d: %s", resp.StatusCode, body)
	}
	var dryRes struct {
		Count int `json:"count"`
	}
	mustUnmarshal(t, body, &dryRes)
	if dryRes.Count < 1 {
		t.Fatalf("expected dry_run count >= 1, got %s", body)
	}

	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/audit/archive", map[string]any{
		"before":  cutoff,
		"dry_run": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("archive real = %d: %s", resp.StatusCode, body)
	}
	var realRes struct {
		Count int `json:"count"`
	}
	mustUnmarshal(t, body, &realRes)
	if realRes.Count < 1 {
		t.Fatalf("expected real archive count >= 1, got %s", body)
	}

	// Verify again: chain + archives must remain intact and archived_through_seq > 0.
	resp, body = admin.doJSON(http.MethodGet, "/v1/console/admin/audit/verify", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /admin/audit/verify after archive = %d: %s", resp.StatusCode, body)
	}
	var verify2 struct {
		Intact             bool  `json:"intact"`
		StartsAtSeq        int64 `json:"starts_at_seq"`
		ArchivedThroughSeq int64 `json:"archived_through_seq"`
		Archives           struct {
			Intact bool `json:"intact"`
			Files  int  `json:"files"`
		} `json:"archives"`
	}
	mustUnmarshal(t, body, &verify2)
	if !verify2.Intact || verify2.ArchivedThroughSeq < 1 || !verify2.Archives.Intact || verify2.Archives.Files < 1 {
		t.Fatalf("expected intact post-archive verify, got %s", body)
	}
}
