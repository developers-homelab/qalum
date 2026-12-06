//go:build integration

package sqlitestore

import (
	"context"
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

// rbac_test.go covers AUTH-070..AUTH-074: permissions are granted to roles
// under the role provider, users hold roles, and the `.any` suffix separates
// acting on your own rows from acting on somebody else's.

func newRoleStore(t *testing.T) (*PrincipalStore, *RoleStore) {
	t.Helper()
	ps, rs, _ := newPermissions(t)
	return ps, rs
}

func newPermissions(t *testing.T) (*PrincipalStore, *RoleStore, *identity.Permissions) {
	t.Helper()
	ps, _, _, store := newStores(t)
	return ps, NewRoleStore(store.Ent), NewPermissions(store.Ent)
}

// roleGrants is what each role holds under the role provider.
func roleGrants(t *testing.T, perms *identity.Permissions) map[string]map[identity.Permission]bool {
	t.Helper()
	grants, err := perms.Grants.GrantsOf(context.Background(), identity.ProviderRole)
	if err != nil {
		t.Fatalf("GrantsOf: %v", err)
	}
	out := map[string]map[identity.Permission]bool{}
	for _, g := range grants {
		if out[g.ProviderKey] == nil {
			out[g.ProviderKey] = map[identity.Permission]bool{}
		}
		out[g.ProviderKey][g.Permission] = true
	}
	return out
}

func TestShippedPermissionsMatchTheDatabase(t *testing.T) {
	// The definitions and what the seed grants the built-in roles must agree.
	// A permission defined but granted to nobody is a check nobody can ever
	// pass; one granted but not defined is a grant nothing consumes. Both are
	// silent.
	_, _, perms := newPermissions(t)
	granted := roleGrants(t, perms)

	defined := map[identity.Permission]bool{}
	for _, d := range identity.PermissionDefinitions() {
		defined[d.Name] = true
		if !granted[identity.RoleAdmin][d.Name] {
			t.Errorf("permission %q is defined but the admin role does not hold it", d.Name)
		}
		if granted[identity.RoleUser][d.Name] != d.UserRole {
			t.Errorf("the user role holds %q = %v, its definition says %v", d.Name, granted[identity.RoleUser][d.Name], d.UserRole)
		}
	}
	for role, ps := range granted {
		for p := range ps {
			if !defined[p] {
				t.Errorf("role %s is granted %q, which is not defined", role, p)
			}
		}
	}
}

func TestBothShippedRolesExistAndAreBuiltin(t *testing.T) {
	// AUTH-071: admin and user out of the box.
	_, rs, resolver := newPermissions(t)
	roles, err := rs.Roles(context.Background())
	if err != nil {
		t.Fatalf("Roles: %v", err)
	}
	seen := map[string]identity.Role{}
	for _, r := range roles {
		seen[r.Name] = r
	}
	granted := roleGrants(t, resolver)
	for _, name := range []string{identity.RoleAdmin, identity.RoleUser} {
		r, ok := seen[name]
		if !ok {
			t.Fatalf("role %q is not shipped", name)
		}
		if !r.Builtin {
			t.Errorf("role %q is not marked builtin", name)
		}
		if len(granted[name]) == 0 {
			t.Errorf("role %q carries no permissions", name)
		}
	}
}

func TestGrantAndRevokeRoleResolveToPermissions(t *testing.T) {
	ps, rs, resolver := newPermissions(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")

	if err := rs.GrantRole(ctx, "p1", identity.RoleUser, "admin-1"); err != nil {
		t.Fatalf("GrantRole: %v", err)
	}
	perms, err := resolver.PermissionsOf(ctx, "p1")
	if err != nil {
		t.Fatalf("PermissionsOf: %v", err)
	}
	if !perms.Has(identity.PermTunnelsRead) {
		t.Error("role user does not resolve to tunnels:read")
	}
	if perms.Has(identity.PermUsersDelete) {
		t.Error("role user resolves to users:delete")
	}

	if err := rs.RevokeRole(ctx, "p1", identity.RoleUser); err != nil {
		t.Fatalf("RevokeRole: %v", err)
	}
	perms, err = resolver.PermissionsOf(ctx, "p1")
	if err != nil {
		t.Fatalf("PermissionsOf: %v", err)
	}
	if len(perms) != 0 {
		t.Errorf("permissions survived the revoke: %v", perms.Sorted())
	}
}

func TestGrantRoleIsIdempotentAndRevokeToleratesAbsence(t *testing.T) {
	ps, rs := newRoleStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")

	for i := 0; i < 2; i++ {
		if err := rs.GrantRole(ctx, "p1", identity.RoleAdmin, ""); err != nil {
			t.Fatalf("GrantRole (attempt %d): %v", i+1, err)
		}
	}
	roles, err := rs.RolesOf(ctx, "p1")
	if err != nil {
		t.Fatalf("RolesOf: %v", err)
	}
	admins := 0
	for _, r := range roles {
		if r == identity.RoleAdmin {
			admins++
		}
	}
	if admins != 1 {
		t.Fatalf("RolesOf = %v; granting admin twice left %d grants", roles, admins)
	}
	if err := rs.RevokeRole(ctx, "p1", identity.RoleUser); err != nil {
		t.Errorf("revoking a role that is not held: %v", err)
	}
}

func TestGrantingARoleThatDoesNotExistIsRefused(t *testing.T) {
	// Without the check the grant would land, and the principal would hold a
	// role that resolves to nothing -- an authorisation failure that looks
	// like a permission mistake.
	ps, rs := newRoleStore(t)
	seedPrincipal(t, ps, "p1", "local", "dev")
	if err := rs.GrantRole(context.Background(), "p1", "auditor", ""); err == nil {
		t.Fatal("a grant of an undefined role was accepted")
	}
}

func TestCountPrincipalsWithPermissionSeesOnlyTheGivenStatus(t *testing.T) {
	ps, rs, resolver := newPermissions(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "one")
	seedPrincipal(t, ps, "p2", "local", "two")
	for _, id := range []string{"p1", "p2"} {
		if err := rs.GrantRole(ctx, id, identity.RoleAdmin, ""); err != nil {
			t.Fatalf("GrantRole: %v", err)
		}
	}
	if err := ps.SetPrincipalStatus(ctx, "p2", identity.StatusSuspended); err != nil {
		t.Fatalf("SetPrincipalStatus: %v", err)
	}

	n, err := resolver.CountPrincipalsWithPermission(ctx, identity.PermRolesAssign, identity.StatusActive)
	if err != nil {
		t.Fatalf("CountPrincipalsWithPermission: %v", err)
	}
	if n != 1 {
		t.Errorf("active holders of roles:assign = %d, want 1 (the suspended one must not count)", n)
	}

	// A principal holding the permission through two roles is still one
	// person, not two ways back in.
	if err := rs.GrantRole(ctx, "p1", identity.RoleUser, ""); err != nil {
		t.Fatalf("GrantRole: %v", err)
	}
	n, err = resolver.CountPrincipalsWithPermission(ctx, identity.PermTunnelsRead, identity.StatusActive)
	if err != nil {
		t.Fatalf("CountPrincipalsWithPermission: %v", err)
	}
	if n != 1 {
		t.Errorf("holders of tunnels:read = %d, want 1; the same person was counted once per role", n)
	}
}

// A grant to a role the operator defined is a grant like any other: whoever
// holds the role holds the permission, and the last-administrator count sees
// them (AUTH-072).
func TestAGrantToAnOperatorsRoleResolvesAndCounts(t *testing.T) {
	ps, rs, resolver := newPermissions(t)
	ctx := context.Background()
	store := rs.c
	if err := store.Role.Create().SetID("assigner").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.PermissionGrant.Create().SetPermission(string(identity.PermRolesAssign)).
		SetProvider(identity.ProviderRole).SetProviderKey("assigner").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	seedPrincipal(t, ps, "p1", "local", "one")
	if err := rs.RevokeRole(ctx, "p1", identity.RoleUser); err != nil {
		t.Fatal(err)
	}
	if err := rs.GrantRole(ctx, "p1", "assigner", ""); err != nil {
		t.Fatal(err)
	}
	perms, err := resolver.PermissionsOf(ctx, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if !perms.Has(identity.PermRolesAssign) || len(perms) != 1 {
		t.Errorf("permissions = %v, want exactly roles:assign", perms.Sorted())
	}
	if n, err := resolver.CountPrincipalsWithPermission(ctx, identity.PermRolesAssign, identity.StatusActive); err != nil || n != 1 {
		t.Errorf("holders of roles:assign = (%d, %v), want the assigner", n, err)
	}
}

func TestClaimGrantsFollowTheClaimAndManualGrantsDoNot(t *testing.T) {
	ps, rs := newRoleStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	seedPrincipal(t, ps, "p2", "local", "dev2")

	changed, err := rs.GrantRoleFromClaim(ctx, "p1", identity.RoleAdmin)
	if err != nil || !changed {
		t.Fatalf("first claim grant: changed=%v err=%v", changed, err)
	}
	if changed, _ := rs.GrantRoleFromClaim(ctx, "p1", identity.RoleAdmin); changed {
		t.Error("a repeated claim grant reported a change")
	}
	if changed, _ := rs.RevokeRoleFromClaim(ctx, "p1", identity.RoleAdmin); !changed {
		t.Error("a claim grant was not revoked by the claim")
	}

	_ = rs.GrantRole(ctx, "p2", identity.RoleAdmin, "root")
	if changed, _ := rs.GrantRoleFromClaim(ctx, "p2", identity.RoleAdmin); changed {
		t.Error("the claim overwrote a manual grant")
	}
	if changed, _ := rs.RevokeRoleFromClaim(ctx, "p2", identity.RoleAdmin); changed {
		t.Error("the claim revoked a manual grant")
	}
	if roles, _ := rs.RolesOf(ctx, "p2"); !holdsRole(roles, identity.RoleAdmin) {
		t.Errorf("roles = %v, the manual admin grant is gone", roles)
	}
}

func TestAnExplicitGrantTakesOverAClaimGrant(t *testing.T) {
	ps, rs := newRoleStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	_, _ = rs.GrantRoleFromClaim(ctx, "p1", identity.RoleAdmin)
	if err := rs.GrantRole(ctx, "p1", identity.RoleAdmin, "root"); err != nil {
		t.Fatal(err)
	}
	if changed, _ := rs.RevokeRoleFromClaim(ctx, "p1", identity.RoleAdmin); changed {
		t.Fatal("the claim revoked a role an administrator granted after it")
	}
}

func holdsRole(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// --- the legacy admin flag and the role table ---
//
// Roles are the record (AUTH-070). Principal.IsAdmin is read from the admin
// role, and an update applies only a change of it; anything else an update
// carries -- a rename -- leaves the role table alone.

func TestARenameDoesNotGiveBackARoleThatWasTakenAway(t *testing.T) {
	ps, rs := newRoleStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "stripped")
	if err := rs.RevokeRole(ctx, "p1", identity.RoleUser); err != nil {
		t.Fatalf("RevokeRole: %v", err)
	}

	p, err := ps.PrincipalByID(ctx, "p1")
	if err != nil {
		t.Fatalf("PrincipalByID: %v", err)
	}
	p.DisplayName = "Renamed"
	if err := ps.UpdatePrincipal(ctx, p); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	if roles, _ := rs.RolesOf(ctx, "p1"); len(roles) != 0 {
		t.Fatalf("roles after a rename = %v; the revoked role came back", roles)
	}
}

func TestARenameDoesNotDemoteAnAdministratorGrantedTheRole(t *testing.T) {
	// The seed, `admin role grant` and an OIDC claim all grant the role
	// without the flag. Renaming such an administrator used to delete the
	// role -- the last one included, past the last-administrator guard.
	ps, rs := newRoleStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "root")
	if err := rs.GrantRole(ctx, "p1", identity.RoleAdmin, ""); err != nil {
		t.Fatalf("GrantRole: %v", err)
	}

	p, err := ps.PrincipalByID(ctx, "p1")
	if err != nil {
		t.Fatalf("PrincipalByID: %v", err)
	}
	if !p.IsAdmin {
		t.Fatal("an administrator granted the role reads back as not one")
	}
	p.DisplayName = "Renamed"
	if err := ps.UpdatePrincipal(ctx, p); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	if !hasRole(t, rs, "p1", identity.RoleAdmin) {
		t.Fatal("a rename took the admin role away")
	}
}

func TestClearingTheAdminFlagRevokesTheRoleHoweverItWasGranted(t *testing.T) {
	ps, rs := newRoleStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "root")
	if err := rs.GrantRole(ctx, "p1", identity.RoleAdmin, ""); err != nil {
		t.Fatalf("GrantRole: %v", err)
	}

	p, err := ps.PrincipalByID(ctx, "p1")
	if err != nil {
		t.Fatalf("PrincipalByID: %v", err)
	}
	p.IsAdmin = false
	if err := ps.UpdatePrincipal(ctx, p); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	if hasRole(t, rs, "p1", identity.RoleAdmin) {
		t.Fatal("clearing the flag left the admin role in place")
	}
	if !hasRole(t, rs, "p1", identity.RoleUser) {
		t.Fatal("clearing the admin flag took the user role too")
	}
}

func TestEveryPrincipalReadSeesTheAdminRole(t *testing.T) {
	ps, rs := newRoleStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "root")
	if err := rs.GrantRole(ctx, "p1", identity.RoleAdmin, ""); err != nil {
		t.Fatalf("GrantRole: %v", err)
	}

	byKey, err := ps.PrincipalByKey(ctx, "local", "root")
	if err != nil || !byKey.IsAdmin {
		t.Errorf("PrincipalByKey: IsAdmin = %v, err = %v", byKey != nil && byKey.IsAdmin, err)
	}
	page, err := ps.ListPrincipals(ctx, identity.PrincipalFilter{})
	if err != nil || len(page.Principals) != 1 || !page.Principals[0].IsAdmin {
		t.Errorf("ListPrincipals did not read the admin role: %+v, %v", page, err)
	}
	listed, err := ps.ListPrincipals(ctx, identity.PrincipalFilter{Status: identity.StatusActive, OldestFirst: true})
	if err != nil || len(listed.Principals) != 1 || !listed.Principals[0].IsAdmin {
		t.Errorf("ListPrincipals by status did not read the admin role: %+v, %v", listed, err)
	}
}

func hasRole(t *testing.T, rs *RoleStore, principalID, role string) bool {
	t.Helper()
	roles, err := rs.RolesOf(context.Background(), principalID)
	if err != nil {
		t.Fatalf("RolesOf: %v", err)
	}
	for _, r := range roles {
		if r == role {
			return true
		}
	}
	return false
}
