package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/developers-homelab/qalum/internal/db/ent/permissiongrant"
	"github.com/developers-homelab/qalum/internal/db/ent/role"
	"github.com/developers-homelab/qalum/internal/identity"
)

// The shipped roles and their grants (AUTH-071, AUTH-074). The permissions
// themselves are defined in code (identity.PermissionDefinitions), and so are
// the grants the built-in roles hold; seed inserts whatever of them is
// missing and never touches a row that exists.

type roleSeed struct{ name, description string }

var seedRoles = []roleSeed{
	{identity.RoleAdmin, "Full administration of users, credentials, tunnels and audit"},
	{identity.RoleUser, "Manages only its own credentials and tunnels"},
}

// seed inserts the shipped roles and their grants where missing.
func (s *Store) seed(ctx context.Context) error {
	c := s.Ent
	for _, r := range seedRoles {
		if err := ignoreConflict(c.Role.Create().SetID(r.name).SetDescription(r.description).SetBuiltin(true).
			OnConflictColumns(role.FieldID).DoNothing().Exec(ctx)); err != nil {
			return fmt.Errorf("role %s: %w", r.name, err)
		}
	}
	for _, g := range identity.BuiltinRoleGrants() {
		if err := s.insertGrant(ctx, g); err != nil {
			return fmt.Errorf("grant %s to %s %s: %w", g.Permission, g.Provider, g.ProviderKey, err)
		}
	}
	return nil
}

// insertGrant records one grant unless it is already there.
func (s *Store) insertGrant(ctx context.Context, g identity.PermissionGrant) error {
	return ignoreConflict(s.Ent.PermissionGrant.Create().
		SetPermission(string(g.Permission)).SetProvider(g.Provider).SetProviderKey(g.ProviderKey).
		OnConflictColumns(permissiongrant.FieldPermission, permissiongrant.FieldProvider, permissiongrant.FieldProviderKey).
		DoNothing().Exec(ctx))
}

// ignoreConflict treats Ent's "nothing inserted" signal from DoNothing as
// success.
func ignoreConflict(err error) error {
	if err == nil || errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
