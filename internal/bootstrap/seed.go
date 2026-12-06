package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/identity"
)

// seed.go applies the first administrator from deployment configuration
// (AUTH-080..AUTH-084).
//
// It replaces `seedadmin`, which needed filesystem access to the server host
// and the server stopped. The value it provided -- a way in on a fresh
// deployment -- belongs in the configuration the deployment already has, and
// where a container platform can supply it as an environment variable
// (`QALUM__SEED__USERNAME`) rather than as a second manual step.

// SeedResult reports what the seed did, so the caller can log it and a test
// can assert on it without reading the database.
type SeedResult struct {
	// Applied is true when the account was created or its password reset.
	Applied bool
	// PrincipalID names the account when Applied.
	PrincipalID string
	// Reason says why nothing happened, when nothing did.
	Reason string
}

// ErrIncompleteSeed is returned when a seed block names a username without a
// password, or the other way round. Half a credential cannot be applied and
// silently ignoring it would leave an operator waiting for an account that is
// never going to appear.
var ErrIncompleteSeed = errors.New("bootstrap: seed needs both username and password")

// applySeed creates the first administrator when there is not one.
//
// AUTH-082 makes the condition "no active administrator" rather than "empty
// database". That covers the two cases that matter with one rule: a fresh
// deployment, and one where the last administrator locked themselves out. It
// also means the seed cannot overwrite a password somebody has changed --
// in that situation there is an active administrator, so the condition does
// not hold.
func applySeed(ctx context.Context, cfg *config.Config, d *Deps, logger *slog.Logger) (SeedResult, error) {
	seed := cfg.Seed
	username := strings.TrimSpace(seed.Username)

	if username == "" && seed.Password == "" {
		if !seed.ResetAdmin {
			return seedWarnIfNoAdmin(ctx, d, logger)
		}
		return SeedResult{}, ErrIncompleteSeed
	}
	if username == "" || seed.Password == "" {
		return SeedResult{}, ErrIncompleteSeed
	}
	if d.LocalAccounts == nil {
		return SeedResult{Reason: "local accounts are disabled"}, nil
	}

	// AUTH-083: the explicit reset switch forces the seed for this start,
	// which is the way back in when a password is forgotten. It is audited,
	// because it changes a credential without anybody logging in first.
	if !seed.ResetAdmin {
		n, err := d.Permissions.CountPrincipalsWithPermission(ctx, identity.PermRolesAssign, identity.StatusActive)
		if err != nil {
			return SeedResult{}, fmt.Errorf("bootstrap: count administrators: %w", err)
		}
		if n > 0 {
			return SeedResult{Reason: "an active administrator already exists"}, nil
		}
	}

	p, err := d.LocalAccounts.CreateOrUpdateAccount(ctx, username, seed.Password, seed.DisplayName())
	if err != nil {
		return SeedResult{}, fmt.Errorf("bootstrap: seed administrator: %w", err)
	}
	if err := d.Roles.GrantRole(ctx, p.ID, identity.RoleAdmin, ""); err != nil {
		return SeedResult{}, fmt.Errorf("bootstrap: grant admin role: %w", err)
	}
	if err := d.Roles.GrantRole(ctx, p.ID, identity.RoleUser, ""); err != nil {
		return SeedResult{}, fmt.Errorf("bootstrap: grant user role: %w", err)
	}

	if d.Audit != nil {
		detail := map[string]interface{}{
			"username": username,
			"reset":    seed.ResetAdmin,
		}
		if err := d.Audit.Record(ctx, p.ID, "", auditSeedApplied, detail); err != nil {
			logger.Error("seed not audited", "error", err)
		}
	}
	logger.Warn("seed administrator applied from configuration",
		"username", username, "reset", seed.ResetAdmin,
		"note", "change this password after the first login")
	// The console refuses to set a password like this one (CN-028), but the
	// seed is the way back into a deployment that has nobody who can sign in;
	// refusing to start over it would lock the operator out instead. Say so,
	// and let the first login change it.
	if err := identity.CheckPassword(seed.Password); err != nil {
		logger.Warn("seed password is weaker than the console accepts",
			"username", username, "problem", err.Error(),
			"note", "change it on the console's account page after signing in")
	}
	return SeedResult{Applied: true, PrincipalID: p.ID}, nil
}

// auditSeedApplied names the event. AUTH-083 requires the reset path to be in
// the record; recording both paths costs one row per applied seed and means
// "where did this administrator come from" always has an answer.
const auditSeedApplied = "seed_admin_applied"

// seedWarnIfNoAdmin is AUTH-084: with no seed configured and no administrator,
// the server starts and says exactly which keys to set. It does not invent a
// default password.
func seedWarnIfNoAdmin(ctx context.Context, d *Deps, logger *slog.Logger) (SeedResult, error) {
	if d.Permissions == nil {
		return SeedResult{Reason: "no permission resolver"}, nil
	}
	n, err := d.Permissions.CountPrincipalsWithPermission(ctx, identity.PermRolesAssign, identity.StatusActive)
	if err != nil {
		return SeedResult{}, fmt.Errorf("bootstrap: count administrators: %w", err)
	}
	if n > 0 {
		return SeedResult{Reason: "an active administrator already exists"}, nil
	}
	logger.Warn("this deployment has no administrator and no seed configured",
		"set", "seed.username and seed.password",
		"or", "QALUM__SEED__USERNAME and QALUM__SEED__PASSWORD",
		"note", "nobody can administer this server until one of those is set")
	return SeedResult{Reason: "no seed configured and no administrator exists"}, nil
}
