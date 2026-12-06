//go:build integration

package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/audit"
	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/identity"
)

// seed_test.go covers AUTH-080..AUTH-084: where the first administrator comes
// from, when it is applied, and what happens when it is not configured.

func seededConfig(t *testing.T, tune func(*config.Config)) *config.Config {
	t.Helper()
	cfg := testConfig(t)
	if tune != nil {
		tune(cfg)
	}
	return cfg
}

func TestTheSeedCreatesTheFirstAdministrator(t *testing.T) {
	// AUTH-080: the first administrator comes from deployment configuration,
	// not from a separate tool that needs the server stopped.
	cfg := seededConfig(t, func(c *config.Config) {
		c.Seed.Username = "root"
		c.Seed.Password = "correct-horse-battery-staple"
	})
	d, _ := wireFor(t, cfg)
	ctx := context.Background()

	p, err := d.LocalAccounts.Authenticate(ctx, "root", "correct-horse-battery-staple", "")
	if err != nil {
		t.Fatalf("the seeded account cannot log in: %v", err)
	}
	perms, err := d.Permissions.PermissionsOf(ctx, p.ID)
	if err != nil {
		t.Fatalf("PermissionsOf: %v", err)
	}
	// AUTH-070: it is an administrator because it holds the permissions, not
	// because a column says so.
	for _, want := range []identity.Permission{
		identity.PermRolesAssign, identity.PermUsersDelete, identity.PermUsersApprove,
	} {
		if !perms.Has(want) {
			t.Errorf("the seeded administrator does not hold %q", want)
		}
	}
}

func TestTheSeedDoesNotOverwriteAPasswordSomebodyChanged(t *testing.T) {
	// AUTH-082: the condition is "no active administrator", which is exactly
	// what makes this safe. A seed that reapplied on every start would undo a
	// password change on the next restart, silently.
	cfg := seededConfig(t, func(c *config.Config) {
		c.Seed.Username = "root"
		c.Seed.Password = "the-seeded-password"
	})
	d, _ := wireFor(t, cfg)
	ctx := context.Background()

	// The administrator changes their password.
	if _, err := d.LocalAccounts.CreateOrUpdateAccount(ctx, "root", "the-chosen-password", "Root"); err != nil {
		t.Fatalf("CreateOrUpdateAccount: %v", err)
	}

	// A second start with the same seed block.
	res, err := applySeed(ctx, cfg, d, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("applySeed: %v", err)
	}
	if res.Applied {
		t.Fatal("the seed reapplied over a password that had been changed")
	}
	if _, err := d.LocalAccounts.Authenticate(ctx, "root", "the-chosen-password", ""); err != nil {
		t.Errorf("the chosen password stopped working: %v", err)
	}
}

func TestTheResetSwitchForcesTheSeed(t *testing.T) {
	// AUTH-083: the way back in after a forgotten password.
	cfg := seededConfig(t, func(c *config.Config) {
		c.Seed.Username = "root"
		c.Seed.Password = "the-seeded-password"
	})
	d, _ := wireFor(t, cfg)
	ctx := context.Background()
	if _, err := d.LocalAccounts.CreateOrUpdateAccount(ctx, "root", "the-forgotten-one", "Root"); err != nil {
		t.Fatalf("CreateOrUpdateAccount: %v", err)
	}

	cfg.Seed.ResetAdmin = true
	res, err := applySeed(ctx, cfg, d, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("applySeed: %v", err)
	}
	if !res.Applied {
		t.Fatal("the reset switch did not apply the seed")
	}
	if _, err := d.LocalAccounts.Authenticate(ctx, "root", "the-seeded-password", ""); err != nil {
		t.Errorf("the reset password does not work: %v", err)
	}
}

func TestTheResetIsAudited(t *testing.T) {
	// AUTH-083 requires it: the switch changes a credential without anybody
	// logging in first, so "who got in and how" needs the record.
	cfg := seededConfig(t, func(c *config.Config) {
		c.Seed.Username = "root"
		c.Seed.Password = "correct-horse-battery-staple"
	})
	d, _ := wireFor(t, cfg)
	ctx := context.Background()

	lines, err := d.Audit.Export(ctx, audit.ExportFilter{EventTypes: []string{auditSeedApplied}}, "test")
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if len(lines) == 0 {
		t.Fatalf("no %s event; the seed left no trace of where the administrator came from", auditSeedApplied)
	}
}

func TestNoSeedAndNoAdministratorStartsAnyway(t *testing.T) {
	// AUTH-084: the server comes up and says which keys to set. It does not
	// refuse to start, and it does not invent a password.
	cfg := seededConfig(t, nil)
	d, _ := wireFor(t, cfg)

	res, err := applySeed(context.Background(), cfg, d, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("applySeed: %v", err)
	}
	if res.Applied {
		t.Fatal("something was seeded with no seed block configured")
	}
	n, err := d.Permissions.CountPrincipalsWithPermission(
		context.Background(), identity.PermRolesAssign, identity.StatusActive)
	if err != nil {
		t.Fatalf("CountPrincipalsWithPermission: %v", err)
	}
	if n != 0 {
		t.Errorf("%d administrator(s) exist with no seed configured; a default password was invented", n)
	}
}

func TestHalfASeedIsRefused(t *testing.T) {
	// A username with no password cannot be applied, and ignoring it would
	// leave an operator waiting for an account that is never going to appear.
	cfg := seededConfig(t, nil)
	d, _ := wireFor(t, cfg)

	for name, seed := range map[string]config.SeedConfig{
		"no password": {Username: "root"},
		"no username": {Password: "correct-horse-battery-staple"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg.Seed = seed
			if _, err := applySeed(context.Background(), cfg, d, slog.New(slog.NewTextHandler(io.Discard, nil))); !errors.Is(err, ErrIncompleteSeed) {
				t.Fatalf("applySeed = %v, want ErrIncompleteSeed", err)
			}
		})
	}
}

// CN-028: the console refuses a short password, but the seed is how an
// operator gets back into a deployment nobody can sign in to. It still
// applies, and the log says the password needs changing.
func TestAShortSeedPasswordStillAppliesAndIsWarnedAbout(t *testing.T) {
	cfg := seededConfig(t, nil)
	d, _ := wireFor(t, cfg)
	cfg.Seed.Username = "root"
	cfg.Seed.Password = "short"
	var logs bytes.Buffer

	res, err := applySeed(context.Background(), cfg, d, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil || !res.Applied {
		t.Fatalf("applySeed = %+v, %v; a short seed password must still apply", res, err)
	}
	if _, err := d.LocalAccounts.Authenticate(context.Background(), "root", "short", ""); err != nil {
		t.Fatalf("the seeded account cannot log in: %v", err)
	}
	if !strings.Contains(logs.String(), "seed password is weaker than the console accepts") {
		t.Errorf("no warning about the short seed password; log:\n%s", logs.String())
	}
}
