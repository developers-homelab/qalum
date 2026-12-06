//go:build integration

package console

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/sqlitestore"
)

// oidcrole_test.go covers what an OIDC sign-in does to the admin role
// (ID-043). The rule: a role the claim granted follows the claim, and one an
// administrator or the seed granted is never the claim's to take away.

type roleHarness struct {
	*oidcHarness
	provider *fakeOIDC
	roles    *sqlitestore.RoleStore
	id       string
}

func newRoleHarness(t *testing.T) *roleHarness {
	t.Helper()
	provider := &fakeOIDC{providers: []OIDCProviderInfo{{ID: "keycloak"}}, verified: aVerifiedIdentity("alice")}
	h := newOIDCHarness(t, provider)
	p := aPrincipal("pr-1", "alice")
	if err := h.principals.CreatePrincipal(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	h.bind(t, p.ID, provider.verified)
	h.handler.AdminClaimConfigured = true
	return &roleHarness{oidcHarness: h, provider: provider, roles: sqlitestore.NewRoleStore(h.db.Ent), id: p.ID}
}

// signIn completes one OIDC login, with the claim matching or not.
func (h *roleHarness) signIn(t *testing.T, claimGrantsAdmin bool) {
	t.Helper()
	h.provider.verified.GrantsAdmin = claimGrantsAdmin
	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak")
	cb := h.noRedirect(t, PathPrefix+"auth/oidc/callback?code=c&state="+url.QueryEscape(h.provider.seenState), txnCookie(t, start))
	if cb.StatusCode != http.StatusFound || cb.Header.Get("Location") != PagePath {
		t.Fatalf("sign-in did not land on the console: %d %q", cb.StatusCode, cb.Header.Get("Location"))
	}
}

func (h *roleHarness) isAdmin(t *testing.T) bool {
	t.Helper()
	roles, err := h.roles.RolesOf(context.Background(), h.id)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range roles {
		if r == identity.RoleAdmin {
			return true
		}
	}
	return false
}

// The incident this guards: an administrator promoted by hand, on a deployment
// with no admin claim configured, lost the role at the next OIDC sign-in.
func TestSignInDoesNotTakeAwayAnAdminRoleAnAdministratorGranted(t *testing.T) {
	h := newRoleHarness(t)
	if err := h.roles.GrantRole(context.Background(), h.id, identity.RoleAdmin, "root"); err != nil {
		t.Fatal(err)
	}
	h.signIn(t, false)
	if !h.isAdmin(t) {
		t.Fatal("a hand-granted admin role was revoked by an OIDC sign-in that carried no admin claim")
	}
}

func TestSignInDoesNotTakeAwaySeedGrantedAdmin(t *testing.T) {
	h := newRoleHarness(t)
	if err := h.roles.GrantRole(context.Background(), h.id, identity.RoleAdmin, ""); err != nil {
		t.Fatal(err)
	}
	h.signIn(t, false)
	if !h.isAdmin(t) {
		t.Fatal("a seed-granted admin role was revoked by an OIDC sign-in")
	}
}

func TestAdminRoleGrantedByTheClaimFollowsTheClaim(t *testing.T) {
	h := newRoleHarness(t)
	h.signIn(t, true)
	if !h.isAdmin(t) {
		t.Fatal("a matching admin claim did not grant the role")
	}
	h.signIn(t, true)
	h.signIn(t, false)
	if h.isAdmin(t) {
		t.Fatal("the role outlived the claim that granted it (ID-043)")
	}
}

func TestAMatchingClaimDoesNotClaimOwnershipOfAHandGrantedRole(t *testing.T) {
	h := newRoleHarness(t)
	_ = h.roles.GrantRole(context.Background(), h.id, identity.RoleAdmin, "root")
	h.signIn(t, true)
	h.signIn(t, false)
	if !h.isAdmin(t) {
		t.Fatal("the claim took over a role an administrator had granted")
	}
}

func TestAnAdministratorGrantingAClaimGrantedRoleMakesItTheirs(t *testing.T) {
	h := newRoleHarness(t)
	h.signIn(t, true)
	if err := h.roles.GrantRole(context.Background(), h.id, identity.RoleAdmin, "root"); err != nil {
		t.Fatal(err)
	}
	h.signIn(t, false)
	if !h.isAdmin(t) {
		t.Fatal("an explicit grant did not survive the claim going away")
	}
}

func TestClaimRoleChangesAreAuditedOnlyWhenTheyChangeSomething(t *testing.T) {
	h := newRoleHarness(t)
	h.signIn(t, true)
	h.signIn(t, true)
	if n := h.audit.countOf(auditRoleGranted); n != 1 {
		t.Fatalf("role_granted events = %d, want 1 (repeat sign-ins change nothing)", n)
	}
	h.signIn(t, false)
	h.signIn(t, false)
	if n := h.audit.countOf(auditRoleRevoked); n != 1 {
		t.Fatalf("role_revoked events = %d, want 1", n)
	}
	for _, e := range h.audit.events {
		if (e.eventType == auditRoleGranted || e.eventType == auditRoleRevoked) && e.detail["source"] != "claim" {
			t.Errorf("%s detail = %v, want source=claim", e.eventType, e.detail)
		}
	}
}

func TestWithNoAdminClaimConfiguredASignInLeavesRolesAlone(t *testing.T) {
	h := newRoleHarness(t)
	h.signIn(t, true) // claim grants while configured
	h.handler.AdminClaimConfigured = false
	h.signIn(t, false)
	if !h.isAdmin(t) {
		t.Fatal("a sign-in changed roles although the deployment defines no admin claim")
	}
	if n := h.audit.countOf(auditRoleRevoked); n != 0 {
		t.Fatalf("role_revoked events = %d, want 0", n)
	}
}

// A provider with admin groups decides the admin role even where the deployment
// defines no admin claim, in both directions.
func TestProviderAdminGroupsGrantAndWithdrawTheRoleWithoutADeploymentClaim(t *testing.T) {
	h := newRoleHarness(t)
	h.handler.AdminClaimConfigured = false
	h.provider.verified.AdminManaged = true

	h.signIn(t, true)
	if !h.isAdmin(t) {
		t.Fatal("membership of an admin group did not grant the role")
	}
	h.signIn(t, false)
	if h.isAdmin(t) {
		t.Fatal("the role outlived the group membership that granted it")
	}
}

func TestProviderAdminGroupsNeverTakeAwayAHandGrantedRole(t *testing.T) {
	h := newRoleHarness(t)
	h.handler.AdminClaimConfigured = false
	h.provider.verified.AdminManaged = true
	_ = h.roles.GrantRole(context.Background(), h.id, identity.RoleAdmin, "root")
	h.signIn(t, false)
	if !h.isAdmin(t) {
		t.Fatal("leaving the admin group took away a role an administrator granted")
	}
}
