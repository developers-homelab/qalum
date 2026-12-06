//go:build integration

package bootstrap

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/audit"
	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/identity"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

// admin_itest_test.go drives the administrative API the way `qalum admin`
// does: a device key, a challenge, a signature, and the permissions the
// caller's roles resolve to (AUTH-100).
//
// It also covers the two audit operations of §13, which existed, were tested
// at the package level, and were reachable from nowhere at all.

type adminClient struct {
	t     *testing.T
	ls    *liveServer
	base  string
	keyID string
	priv  ed25519.PrivateKey
	deps  *Deps
}

func newAdminClient(t *testing.T, grant ...string) *adminClient {
	t.Helper()
	return newAdminClientWith(t, nil, grant...)
}

// newAdminClientWith is newAdminClient on a server whose configuration tune
// adjusts first.
func newAdminClientWith(t *testing.T, tune func(*config.Config), grant ...string) *adminClient {
	t.Helper()
	ls := startServer(t, tune)
	ctx := context.Background()

	p := &identity.Principal{
		ID: "p-admin", DisplayName: "Root", Status: identity.StatusActive,
	}
	if err := ls.deps.Principals.CreatePrincipal(ctx, p); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	for _, role := range grant {
		if err := ls.deps.Roles.GrantRole(ctx, p.ID, role, ""); err != nil {
			t.Fatalf("GrantRole: %v", err)
		}
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	key, err := ls.deps.DeviceLogin.RegisterDirect(ctx, p.ID, pub, "admin-box", "")
	if err != nil {
		t.Fatalf("RegisterDirect: %v", err)
	}
	return &adminClient{t: t, ls: ls, base: ls.base, keyID: key.ID, priv: priv, deps: ls.deps}
}

// do signs one request the way the CLI does.
func (a *adminClient) do(method, path string) (*http.Response, []byte) {
	a.t.Helper()
	return a.doBody(method, path, nil)
}

// doBody is do with a JSON body, which the signature covers.
func (a *adminClient) doBody(method, path string, body []byte) (*http.Response, []byte) {
	a.t.Helper()
	nonce, _, err := a.deps.TunnelAuth.IssueChallenge(context.Background(), a.keyID)
	if err != nil {
		a.t.Fatalf("IssueChallenge: %v", err)
	}
	req, err := http.NewRequest(method, a.base+path, bytes.NewReader(body))
	if err != nil {
		a.t.Fatalf("request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// CN-003: the console API is mounted on the Control Host only, so a
	// request has to arrive addressed to it.
	req.Host = "control.example.com"
	wire.SignRequest(req, body, a.keyID, a.priv, nonce)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, _ := io.ReadAll(resp.Body)
	return resp, answer
}

func TestTheAdminAPIAcceptsTheDeviceKeyTheMachineAlreadyHolds(t *testing.T) {
	// AUTH-100: no third credential for the administrative path.
	a := newAdminClient(t, identity.RoleAdmin, identity.RoleUser)

	resp, body := a.do(http.MethodGet, "/v1/console/me")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me = %d (%s)", resp.StatusCode, body)
	}
	var me struct {
		Principal   struct{ ID string } `json:"principal"`
		Permissions []string            `json:"permissions"`
		SessionID   string              `json:"session_id"`
	}
	if err := json.Unmarshal(body, &me); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}
	if me.Principal.ID != "p-admin" {
		t.Errorf("principal = %q, want the key's owner", me.Principal.ID)
	}
	if len(me.Permissions) == 0 {
		t.Error("the signed caller resolved to no permissions")
	}
	// CN-002: a device key is not a browser session, and does not get one.
	if me.SessionID != "" {
		t.Errorf("a device-key caller was given session %q", me.SessionID)
	}
}

func TestAnUnsignedAdminRequestIsRefused(t *testing.T) {
	a := newAdminClient(t, identity.RoleAdmin)

	req, _ := http.NewRequest(http.MethodGet, a.base+"/v1/console/admin/users", nil)
	req.Host = "control.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

func TestASignatureFromAnotherKeyIsRefused(t *testing.T) {
	a := newAdminClient(t, identity.RoleAdmin)
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	nonce, _, err := a.deps.TunnelAuth.IssueChallenge(context.Background(), a.keyID)
	if err != nil {
		t.Fatalf("IssueChallenge: %v", err)
	}

	req, _ := http.NewRequest(http.MethodGet, a.base+"/v1/console/admin/users", nil)
	req.Host = "control.example.com"
	// Everything right except the key that signed it.
	wire.SignRequest(req, nil, a.keyID, otherPriv, nonce)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

func TestAdminEndpointsAreAuthorisedByPermissionAndNotByCredentialKind(t *testing.T) {
	// AUTH-072: holding a device key gets you in; what you may do comes from
	// your roles. A signed request from somebody with only the `user` role is
	// refused exactly as a browser session with that role would be.
	a := newAdminClient(t, identity.RoleUser)

	resp, body := a.do(http.MethodGet, "/v1/console/admin/users")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (%s)", resp.StatusCode, body)
	}
	// The message names the permission, so the fix is "grant this" rather
	// than a guess at which role is meant.
	if !strings.Contains(string(body), "users:read") {
		t.Errorf("the refusal does not name the permission: %s", body)
	}
}

// --- §13 audit access ---

func TestAuditExportIsReachableAndReturnsJSONLines(t *testing.T) {
	// AUD-014. The operation existed, was tested at the package level, and
	// nothing outside the package could reach it.
	a := newAdminClient(t, identity.RoleAdmin, identity.RoleUser)

	// Something to export.
	if err := a.deps.Audit.Record(context.Background(), "p-admin", "", "test_event",
		map[string]interface{}{"note": "for the export"}); err != nil {
		t.Fatalf("Record: %v", err)
	}

	resp, body := a.do(http.MethodGet, "/v1/console/admin/audit/export")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export = %d (%s)", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "ndjson") {
		t.Errorf("Content-Type = %q, want JSON Lines", ct)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) == 0 || lines[0] == "" {
		t.Fatal("the export returned nothing")
	}
	for i, line := range lines {
		var rec map[string]interface{}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("line %d is not JSON: %v (%s)", i, err, line)
		}
		if rec["hash"] == nil {
			t.Errorf("line %d carries no hash; the chain cannot be checked from an export", i)
		}
	}
}

func TestAuditExportFiltersByType(t *testing.T) {
	a := newAdminClient(t, identity.RoleAdmin, identity.RoleUser)
	ctx := context.Background()
	for _, event := range []string{"wanted_event", "other_event"} {
		if err := a.deps.Audit.Record(ctx, "p-admin", "", event, nil); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}

	_, body := a.do(http.MethodGet, "/v1/console/admin/audit/export?type=wanted_event")
	for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
		if line == "" {
			continue
		}
		var rec struct {
			EventType string `json:"event_type"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("not JSON: %v", err)
		}
		if rec.EventType != "wanted_event" {
			t.Errorf("the filter let through %q", rec.EventType)
		}
	}
}

func TestAuditVerifyIsReachableAndReportsAnIntactChain(t *testing.T) {
	// AUD-011. Tamper evidence that cannot be checked is a claim, not a
	// property.
	a := newAdminClient(t, identity.RoleAdmin, identity.RoleUser)
	if err := a.deps.Audit.Record(context.Background(), "p-admin", "", "test_event", nil); err != nil {
		t.Fatalf("Record: %v", err)
	}

	resp, body := a.do(http.MethodGet, "/v1/console/admin/audit/verify")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("verify = %d (%s)", resp.StatusCode, body)
	}
	var out struct {
		Intact bool `json:"intact"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}
	if !out.Intact {
		t.Fatalf("an untouched chain reported broken: %s", body)
	}
}

func TestAuditVerifyReportsABrokenChainAsAFindingNotAFault(t *testing.T) {
	// ID-061: verify "reports the first inconsistency". A broken chain used to
	// come back as 500 "internal error", with the record named only in the
	// server log, so the finding the command exists to make never reached the
	// person who ran it.
	a := newAdminClient(t, identity.RoleAdmin, identity.RoleUser)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := a.deps.Audit.Record(ctx, "p-admin", "", "test_event", map[string]interface{}{"n": i}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	var tampered string
	if err := a.deps.DB.DB.QueryRow(`SELECT id FROM audit_event ORDER BY seq LIMIT 1 OFFSET 1`).Scan(&tampered); err != nil {
		t.Fatalf("pick a row: %v", err)
	}
	if _, err := a.deps.DB.DB.Exec(`UPDATE audit_event SET detail = '{"n":"rewritten"}' WHERE id = '` + tampered + `'`); err != nil {
		t.Fatalf("tamper: %v", err)
	}

	resp, body := a.do(http.MethodGet, "/v1/console/admin/audit/verify")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("verify of a broken chain = %d (%s), want 200 with the finding", resp.StatusCode, body)
	}
	var out struct {
		Intact        bool   `json:"intact"`
		FirstBrokenID string `json:"first_broken_id"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}
	if out.Intact || out.FirstBrokenID != tampered {
		t.Fatalf("verify = %s, want intact=false and first_broken_id=%s", body, tampered)
	}
}

func TestAuditExportPagesWithACursor(t *testing.T) {
	// ID-063. The export used to stop at 10000 records with only a header to
	// say so, and the CLI did not read the header: the rest of the trail was
	// silently missing from every large export.
	a := newAdminClient(t, identity.RoleAdmin, identity.RoleUser)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if err := a.deps.Audit.Record(ctx, "p-admin", "", "paged_event", map[string]interface{}{"n": i}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	var seqs []int64
	path := "/v1/console/admin/audit/export?type=paged_event&limit=2"
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("the export did not end")
		}
		resp, body := a.do(http.MethodGet, path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("export = %d (%s)", resp.StatusCode, body)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
			var rec struct{ Seq int64 }
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("line %q: %v", line, err)
			}
			seqs = append(seqs, rec.Seq)
		}
		next := resp.Header.Get("X-Qalum-Next-Cursor")
		if next == "" {
			if resp.Header.Get("X-Qalum-Truncated") != "" {
				t.Error("the last page says it was truncated")
			}
			break
		}
		path = "/v1/console/admin/audit/export?type=paged_event&limit=2&cursor=" + next
	}
	if len(seqs) != 5 {
		t.Fatalf("export walked %d records, want 5: %v", len(seqs), seqs)
	}
	for i := 1; i < len(seqs); i++ {
		if seqs[i] <= seqs[i-1] {
			t.Fatalf("export order %v is not the chain's", seqs)
		}
	}
}

func TestTheAuditPageReadsNewestFirstWithNames(t *testing.T) {
	// CN-085: the console's audit page reads the trail a page at a time,
	// newest first, with the names of the accounts it mentions.
	a := newAdminClient(t, identity.RoleAdmin, identity.RoleUser)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := a.deps.Audit.Record(ctx, "p-admin", "", "listed_event", map[string]interface{}{"n": i}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	resp, body := a.do(http.MethodGet, "/v1/console/admin/audit/events?type=listed_event&limit=2")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events = %d (%s)", resp.StatusCode, body)
	}
	var page struct {
		Events []struct {
			Seq    int64
			Detail map[string]interface{}
		}
		Names      map[string]string
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}
	if len(page.Events) != 2 || page.Events[0].Seq <= page.Events[1].Seq || page.NextCursor == "" {
		t.Fatalf("page = %s, want two events newest first and a cursor", body)
	}
	if page.Events[0].Detail["n"] != float64(2) {
		t.Errorf("first event detail = %v, want the newest (n=2) as an object", page.Events[0].Detail)
	}
	if page.Names["p-admin"] != "Root" {
		t.Errorf("names = %v, want p-admin named Root", page.Names)
	}
}

func TestTheAuditPageFiltersByAnyOfSeveralEventTypes(t *testing.T) {
	// CN-085: the roles page reads role assignments and removals together,
	// type=role_granted&type=role_revoked; a record of any of them matches.
	a := newAdminClient(t, identity.RoleAdmin, identity.RoleUser)
	ctx := context.Background()
	for _, kind := range []string{"kind_a", "kind_b", "kind_c"} {
		if err := a.deps.Audit.Record(ctx, "p-admin", "", kind, nil); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	resp, body := a.do(http.MethodGet, "/v1/console/admin/audit/events?type=kind_a&type=kind_c")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events = %d (%s)", resp.StatusCode, body)
	}
	var page struct {
		Events []struct {
			EventType string `json:"event_type"`
		}
	}
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range page.Events {
		got = append(got, e.EventType)
	}
	if len(got) != 2 || got[0] != "kind_c" || got[1] != "kind_a" {
		t.Fatalf("events = %v, want kind_c then kind_a", got)
	}
}

func TestAuditAccessNeedsItsOwnPermission(t *testing.T) {
	// AUTH-074 puts audit:read and audit:export on the admin role only. An
	// ordinary user holding a device key must not be able to read the trail.
	a := newAdminClient(t, identity.RoleUser)

	for _, path := range []string{
		"/v1/console/admin/audit/export",
		"/v1/console/admin/audit/verify",
		"/v1/console/admin/audit/events",
	} {
		resp, body := a.do(http.MethodGet, path)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s as an ordinary user = %d, want 403 (%s)", path, resp.StatusCode, body)
		}
	}
}

func TestAnAuditReadIsItselfAudited(t *testing.T) {
	// AUD-015: reading the trail is an exercise of a power, and leaves a
	// trace like any other.
	a := newAdminClient(t, identity.RoleAdmin, identity.RoleUser)
	ctx := context.Background()

	before, err := a.deps.Audit.Export(ctx, audit.ExportFilter{EventTypes: []string{string(audit.EventAuditRead)}}, "test")
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if resp, body := a.do(http.MethodGet, "/v1/console/admin/audit/export"); resp.StatusCode != http.StatusOK {
		t.Fatalf("export = %d (%s)", resp.StatusCode, body)
	}
	after, err := a.deps.Audit.Export(ctx, audit.ExportFilter{EventTypes: []string{string(audit.EventAuditRead)}}, "test")
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if len(after) <= len(before) {
		t.Fatal("an audit read left no record of itself (AUD-015)")
	}
}

func TestTheConfiguredStreamCeilingReachesTheRegistry(t *testing.T) {
	// LIM-003. The setting parsed, validated and defaulted, and no code
	// outside internal/config ever read it.
	cfg := testConfig(t)
	cfg.Limits.MaxStreamsPerTunnel = 7
	d, _ := wireFor(t, cfg)

	if d.Channels.MaxStreamsPerTunnel != 7 {
		t.Fatalf("the registry got %d, want the configured 7", d.Channels.MaxStreamsPerTunnel)
	}
}
