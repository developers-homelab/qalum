//go:build integration

package sqlitestore

import (
	"context"
	"errors"
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

// custom_role_test.go covers custom roles (roles:write): created, renamed and
// deleted; a built-in role is neither changed nor deleted.

func roleNamed(t *testing.T, rs *RoleStore, name string) (identity.Role, bool) {
	t.Helper()
	all, err := rs.Roles(context.Background())
	if err != nil {
		t.Fatalf("Roles: %v", err)
	}
	for _, r := range all {
		if r.Name == name {
			return r, true
		}
	}
	return identity.Role{}, false
}

func TestACreatedRoleIsCustomWithNoGrantsAndNoHolders(t *testing.T) {
	_, rs, perms := newPermissions(t)
	ctx := context.Background()
	if err := rs.CreateRole(ctx, "auditor", "reads the trail"); err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	r, ok := roleNamed(t, rs, "auditor")
	if !ok || r.Builtin || r.Description != "reads the trail" {
		t.Fatalf("role = %+v (found %v), want custom auditor with its description", r, ok)
	}
	if g := roleGrants(t, perms)["auditor"]; len(g) != 0 {
		t.Errorf("a new role holds %v, want nothing", g)
	}
	counts, err := rs.HolderCounts(ctx)
	if err != nil || counts["auditor"] != 0 {
		t.Errorf("holders = (%d, %v), want 0", counts["auditor"], err)
	}
}

func TestARoleNameIsTakenWhateverItsCase(t *testing.T) {
	_, rs := newRoleStore(t)
	ctx := context.Background()
	for _, name := range []string{"Admin", "USER"} {
		if err := rs.CreateRole(ctx, name, ""); !errors.Is(err, identity.ErrAlreadyExists) {
			t.Errorf("CreateRole(%q) = %v, want ErrAlreadyExists", name, err)
		}
	}
	if err := rs.CreateRole(ctx, "ops", ""); err != nil {
		t.Fatal(err)
	}
	if err := rs.CreateRole(ctx, "dev", ""); err != nil {
		t.Fatal(err)
	}
	if err := rs.UpdateRole(ctx, "dev", "OPS", ""); !errors.Is(err, identity.ErrAlreadyExists) {
		t.Errorf("renaming dev to OPS = %v, want ErrAlreadyExists", err)
	}
	// A role may change the case of its own name.
	if err := rs.UpdateRole(ctx, "ops", "Ops", ""); err != nil {
		t.Errorf("renaming ops to Ops = %v, want it allowed", err)
	}
}

func TestARenameCarriesHoldersAndGrantsToTheNewName(t *testing.T) {
	ps, rs, perms := newPermissions(t)
	ctx := context.Background()
	if err := rs.CreateRole(ctx, "ops", "before"); err != nil {
		t.Fatal(err)
	}
	if _, err := perms.SetGrants(ctx, identity.ProviderRole, "ops", []identity.GrantChange{
		{Permission: identity.PermAuditRead, Granted: true},
	}); err != nil {
		t.Fatal(err)
	}
	seedPrincipal(t, ps, "p1", "local", "one")
	if err := rs.GrantRole(ctx, "p1", "ops", ""); err != nil {
		t.Fatal(err)
	}

	if err := rs.UpdateRole(ctx, "ops", "operators", "after"); err != nil {
		t.Fatalf("UpdateRole: %v", err)
	}
	if _, ok := roleNamed(t, rs, "ops"); ok {
		t.Error("the old name is still a role")
	}
	if r, ok := roleNamed(t, rs, "operators"); !ok || r.Description != "after" || r.Builtin {
		t.Errorf("renamed role = %+v (found %v)", r, ok)
	}
	if !hasRole(t, rs, "p1", "operators") || hasRole(t, rs, "p1", "ops") {
		t.Error("the holder did not move to the new name")
	}
	grants := roleGrants(t, perms)
	if !grants["operators"][identity.PermAuditRead] || len(grants["ops"]) != 0 {
		t.Errorf("grants = %v, want audit:read under operators only", grants)
	}
	held, err := perms.PermissionsOf(ctx, "p1")
	if err != nil || !held.Has(identity.PermAuditRead) {
		t.Errorf("after the rename p1 holds %v (%v), want audit:read still", held.Sorted(), err)
	}
}

func TestDeletingARoleRemovesItsHoldersAndGrants(t *testing.T) {
	ps, rs, perms := newPermissions(t)
	ctx := context.Background()
	if err := rs.CreateRole(ctx, "ops", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := perms.SetGrants(ctx, identity.ProviderRole, "ops", []identity.GrantChange{
		{Permission: identity.PermAuditRead, Granted: true},
	}); err != nil {
		t.Fatal(err)
	}
	seedPrincipal(t, ps, "p1", "local", "one")
	if err := rs.GrantRole(ctx, "p1", "ops", ""); err != nil {
		t.Fatal(err)
	}

	if err := rs.DeleteRole(ctx, "ops"); err != nil {
		t.Fatalf("DeleteRole: %v", err)
	}
	if _, ok := roleNamed(t, rs, "ops"); ok {
		t.Error("the role is still there")
	}
	if hasRole(t, rs, "p1", "ops") {
		t.Error("p1 still holds the deleted role")
	}
	if g := roleGrants(t, perms)["ops"]; len(g) != 0 {
		t.Errorf("the deleted role's grants remain: %v", g)
	}
	// A role created again under the name starts empty.
	if err := rs.CreateRole(ctx, "ops", ""); err != nil {
		t.Fatal(err)
	}
	if hasRole(t, rs, "p1", "ops") || len(roleGrants(t, perms)["ops"]) != 0 {
		t.Error("a new role under a deleted name inherited its holders or grants")
	}
}

func TestABuiltinRoleIsNeitherChangedNorDeleted(t *testing.T) {
	_, rs, perms := newPermissions(t)
	ctx := context.Background()
	before := roleGrants(t, perms)
	for _, name := range []string{identity.RoleAdmin, identity.RoleUser} {
		if err := rs.UpdateRole(ctx, name, name+"2", "x"); !errors.Is(err, identity.ErrBuiltinRole) {
			t.Errorf("UpdateRole(%s) = %v, want ErrBuiltinRole", name, err)
		}
		if err := rs.UpdateRole(ctx, name, name, "x"); !errors.Is(err, identity.ErrBuiltinRole) {
			t.Errorf("changing %s's description = %v, want ErrBuiltinRole", name, err)
		}
		if err := rs.DeleteRole(ctx, name); !errors.Is(err, identity.ErrBuiltinRole) {
			t.Errorf("DeleteRole(%s) = %v, want ErrBuiltinRole", name, err)
		}
		if r, ok := roleNamed(t, rs, name); !ok || !r.Builtin {
			t.Errorf("%s is gone or no longer built in: %+v", name, r)
		}
		if len(roleGrants(t, perms)[name]) != len(before[name]) {
			t.Errorf("%s's grants changed", name)
		}
	}
}

func TestChangingARoleThatDoesNotExistIsNotFound(t *testing.T) {
	_, rs := newRoleStore(t)
	ctx := context.Background()
	if err := rs.UpdateRole(ctx, "nobody", "x", ""); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("UpdateRole = %v, want ErrNotFound", err)
	}
	if err := rs.DeleteRole(ctx, "nobody"); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("DeleteRole = %v, want ErrNotFound", err)
	}
}
