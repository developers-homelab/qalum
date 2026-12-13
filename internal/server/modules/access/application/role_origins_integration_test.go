//go:build integration

package application

import (
	"context"
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	accessdb "github.com/developers-homelab/qalum/internal/server/modules/access/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestClaimRoleOriginsPreserveManualGrantsAndAccountCleanup(t *testing.T) {
	ctx := context.Background()
	cfg := config.Default()
	cfg.Server.DataDir = t.TempDir()
	cfg.Seed.Username, cfg.Seed.Password = "origin-admin", "origin-regression-only"
	stack, err := foundation.Open(ctx, foundation.Options{Config: cfg, ExtraMigrations: []foundation.MigrationSource{accessdb.MigrationSource(database.EngineSQLite)}})
	if err != nil {
		t.Fatal(err)
	}
	defer stack.Close()
	svc, err := NewService(stack, accessdb.NewStore(stack.DB.Dialect), NewSettingsService(stack))
	if err != nil {
		t.Fatal(err)
	}
	seed, err := svc.ApplySeed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	member, err := svc.CreateAccount(ctx, seed.PrincipalID, contracts.CreateAccountRequest{Username: "origin-member", Password: cfg.Seed.Password, Status: contracts.StatusActive, Roles: []string{foundation.RoleUser}})
	if err != nil {
		t.Fatal(err)
	}
	sysCtx, err := stack.BindSystem(ctx)
	if err != nil {
		t.Fatal(err)
	}
	claim := func(granted bool) {
		t.Helper()
		if err := stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return svc.syncClaimRoleInUOW(work, member.ID, foundation.RoleAdmin, granted)
		}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want bool) {
		t.Helper()
		permissions, err := svc.EffectivePermissions(ctx, member.ID)
		if err != nil || permissions[foundation.PermAuditRead] != want {
			t.Fatalf("audit permission = %v, want %v (%v)", permissions[foundation.PermAuditRead], want, err)
		}
	}
	claim(true)
	if err := svc.GrantRole(ctx, seed.PrincipalID, member.ID, foundation.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	claim(false)
	check(true) // Removing the claim cannot remove the independently granted role.
	if err := svc.RevokeRole(ctx, seed.PrincipalID, member.ID, foundation.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	check(false)
	claim(true)
	if err := svc.GrantRole(ctx, seed.PrincipalID, member.ID, foundation.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if err := svc.RevokeRole(ctx, seed.PrincipalID, member.ID, foundation.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	check(true) // Removing the manual origin leaves the claim origin intact.
	if err := svc.GrantRole(ctx, seed.PrincipalID, member.ID, foundation.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteAccount(ctx, seed.PrincipalID, member.ID); err != nil {
		t.Fatal(err)
	}
	if err := stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		roles, err := stack.PolicyStore.PrincipalRoleIDs(work, foundation.HostScopeRef, scope.PrincipalRef{Kind: "user", ID: member.ID})
		if len(roles) != 0 {
			t.Errorf("deleted account retained roles: %v", roles)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
