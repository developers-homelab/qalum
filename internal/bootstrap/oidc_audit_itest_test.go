//go:build integration

package bootstrap

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/audit"
	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/identity"
)

// oidc_audit_itest_test.go: what happens through a provider is in the trail
// like what happens on the password form (AUD-005, AUD-006, CN-086). A real
// server, the signing fake provider, and the audit table read afterwards.
//
// Found 2026-11-11 against the real binary: an account made through a
// provider recorded only `console_login`, an account sent to the approval
// queue recorded nothing, and a wrong password on the bind form recorded
// nothing, while the same password on the login form did.

// detailsOf returns the decoded detail of every audit row of eventType.
func detailsOf(t *testing.T, s *oidcServer, eventType string) []map[string]interface{} {
	t.Helper()
	lines, err := s.deps.Audit.Export(context.Background(), audit.ExportFilter{EventTypes: []string{eventType}}, "test")
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	var out []map[string]interface{}
	for _, line := range lines {
		var rec audit.Record
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatalf("export line: %v", err)
		}
		var d map[string]interface{}
		if err := json.Unmarshal([]byte(rec.Detail), &d); err != nil {
			t.Fatalf("detail of %s: %v", rec.ID, err)
		}
		d["_principal_id"] = rec.PrincipalID
		out = append(out, d)
	}
	return out
}

func TestAnAccountMadeThroughAProviderIsAudited(t *testing.T) {
	s := startOIDCServer(t, nil)
	s.signInAndCreate(t)

	created := detailsOf(t, s, "principal_created")
	if len(created) != 1 {
		t.Fatalf("principal_created rows = %d, want the one account the sign-in made", len(created))
	}
	d := created[0]
	if d["source"] != "oidc" || d["provider"] != "test" || d["status"] != string(identity.StatusActive) || d["_principal_id"] == "" {
		t.Errorf("principal_created detail = %v, want source oidc, provider test, status active, the new principal", d)
	}
}

func TestAnAccountHeldForApprovalIsAudited(t *testing.T) {
	s := startOIDCServer(t, func(cfg *config.Config) {
		cfg.Identity.Registration = string(identity.RegistrationApproval)
	})
	s.signInThroughTheIdP(t)
	if resp, body := s.createAccount(t); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("create under approval = %d (%s), want 202", resp.StatusCode, body)
	}
	created := detailsOf(t, s, "principal_created")
	if len(created) != 1 || created[0]["status"] != string(identity.StatusPendingApproval) {
		t.Fatalf("principal_created = %v, want one row with status pending_approval", created)
	}
}

func TestAWrongPasswordOnTheBindFormIsAudited(t *testing.T) {
	s := startOIDCServer(t, nil)
	s.signInThroughTheIdP(t)
	req, _ := http.NewRequest(http.MethodPost, s.base+"/v1/console/auth/oidc/bind",
		strings.NewReader(`{"username":"nobody","password":"not-the-password"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("bind: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bind with a wrong password = %d, want 401", resp.StatusCode)
	}

	failures := detailsOf(t, s, "console_login_failure")
	if len(failures) != 1 {
		t.Fatalf("console_login_failure rows = %d, want 1", len(failures))
	}
	d := failures[0]
	if d["method"] != "oidc_bind" || d["username"] != "nobody" || d["reason"] != "invalid_credentials" || d["provider"] != "test" {
		t.Errorf("failure detail = %v, want method oidc_bind, the username, invalid_credentials, provider test", d)
	}
}

func TestARefusedProviderCallbackIsAudited(t *testing.T) {
	s := startOIDCServer(t, nil)
	// Start the login but stop before the provider: the transaction cookie is
	// set, and the callback then arrives with a state that is not its own --
	// what a forged callback looks like.
	s.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	start, err := s.client.Get(s.base + "/v1/console/auth/oidc/start?provider=test")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	_ = start.Body.Close()
	cb, err := s.client.Get(s.base + "/v1/console/auth/oidc/callback?state=forged&code=whatever")
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	_ = cb.Body.Close()
	if !strings.Contains(cb.Header.Get("Location"), "login_error=") {
		t.Fatalf("callback with a forged state went to %q, want the login page with an error", cb.Header.Get("Location"))
	}

	failures := detailsOf(t, s, "console_login_failure")
	if len(failures) != 1 || failures[0]["method"] != "oidc" || failures[0]["reason"] != "state_mismatch" || failures[0]["provider"] != "test" {
		t.Fatalf("console_login_failure = %v, want one oidc state_mismatch row for provider test", failures)
	}
}
