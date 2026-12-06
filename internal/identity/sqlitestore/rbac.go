package sqlitestore

import (
	"context"
	"fmt"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/permissiongrant"
	"github.com/developers-homelab/qalum/internal/db/ent/predicate"
	"github.com/developers-homelab/qalum/internal/db/ent/principal"
	"github.com/developers-homelab/qalum/internal/db/ent/principalrole"
	"github.com/developers-homelab/qalum/internal/db/ent/role"
	"github.com/developers-homelab/qalum/internal/identity"
)

// RoleStore is the database-backed record of who holds which role
// (AUTH-070, AUTH-071). What a role may do is its grants under the role
// provider (PermissionGrantStore), not this store's concern.
//
// principal_role carries no foreign key onto principal, the discipline ID-016
// sets for every table naming a principal. Grants are removed explicitly by
// DeletePrincipal (ID-052) rather than by a cascade that no reader of the
// delete path would see.
type RoleStore struct {
	c *ent.Client
}

// NewRoleStore wraps c.
func NewRoleStore(c *ent.Client) *RoleStore { return &RoleStore{c: c} }

// RolesOf lists the roles granted to a principal, in name order.
func (s *RoleStore) RolesOf(ctx context.Context, principalID string) ([]string, error) {
	names, err := s.c.PrincipalRole.Query().
		Where(principalrole.PrincipalID(principalID)).
		Order(ent.Asc(principalrole.FieldRoleName)).
		Select(principalrole.FieldRoleName).
		Strings(ctx)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, nil
	}
	return names, nil
}

// roleDefined reports whether a role of that name exists; a grant of an
// undefined role would otherwise be accepted now that no foreign key refuses it.
func (s *RoleStore) roleDefined(ctx context.Context, roleName string) error {
	exists, err := s.c.Role.Query().Where(role.ID(roleName)).Exist(ctx)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: role %q", identity.ErrNotFound, roleName)
	}
	return nil
}

// GrantRole records a grant. It is idempotent, so a console that re-sends a
// role list does not have to diff it first. A grant that exists is left alone
// unless a claim made it, in which case the administrator takes it over.
func (s *RoleStore) GrantRole(ctx context.Context, principalID, roleName, grantedBy string) error {
	if err := s.roleDefined(ctx, roleName); err != nil {
		return err
	}
	now := nowStamp(time.Now().UTC())
	return withTx(ctx, s.c, func(tx *ent.Tx) error {
		up := tx.PrincipalRole.Update().
			Where(
				principalrole.PrincipalID(principalID),
				principalrole.RoleName(roleName),
				principalrole.Source("claim"),
			).
			SetSource("manual").
			SetGrantedAt(now)
		if grantedBy != "" {
			up.SetGrantedBy(grantedBy)
		} else {
			up.ClearGrantedBy()
		}
		n, err := up.Save(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		cr := tx.PrincipalRole.Create().
			SetPrincipalID(principalID).
			SetRoleName(roleName).
			SetGrantedAt(now).
			SetSource("manual")
		if grantedBy != "" {
			cr.SetGrantedBy(grantedBy)
		}
		return ignoreNoInsert(cr.
			OnConflictColumns(principalrole.FieldPrincipalID, principalrole.FieldRoleName).
			DoNothing().
			Exec(ctx))
	})
}

// GrantRoleFromClaim records a grant the OIDC admin claim made. An existing
// grant is never overwritten, so a claim cannot take ownership of a role an
// administrator gave.
func (s *RoleStore) GrantRoleFromClaim(ctx context.Context, principalID, roleName string) (bool, error) {
	if err := s.roleDefined(ctx, roleName); err != nil {
		return false, err
	}
	// A plain insert, with the unique key as the answer: "already granted" is a
	// constraint error on every database, whereas the report of an insert that
	// did nothing differs between them.
	err := s.c.PrincipalRole.Create().
		SetPrincipalID(principalID).
		SetRoleName(roleName).
		SetGrantedAt(nowStamp(time.Now().UTC())).
		SetSource("claim").
		Exec(ctx)
	if ent.IsConstraintError(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// RevokeRoleFromClaim removes a grant only if a claim made it.
func (s *RoleStore) RevokeRoleFromClaim(ctx context.Context, principalID, roleName string) (bool, error) {
	n, err := s.c.PrincipalRole.Delete().
		Where(
			principalrole.PrincipalID(principalID),
			principalrole.RoleName(roleName),
			principalrole.Source("claim"),
		).Exec(ctx)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// RevokeRole removes a grant. Removing one that is not held is not an error:
// the caller asked for a state, and that state already holds.
func (s *RoleStore) RevokeRole(ctx context.Context, principalID, roleName string) error {
	_, err := s.c.PrincipalRole.Delete().
		Where(principalrole.PrincipalID(principalID), principalrole.RoleName(roleName)).
		Exec(ctx)
	return err
}

// Roles lists the defined roles.
func (s *RoleStore) Roles(ctx context.Context) ([]identity.Role, error) {
	rows, err := s.c.Role.Query().Order(ent.Asc(role.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]identity.Role, 0, len(rows))
	for _, r := range rows {
		out = append(out, identity.Role{Name: r.ID, Description: r.Description, Builtin: r.Builtin})
	}
	return out, nil
}

// HolderCounts is how many principals hold each role, in one query.
func (s *RoleStore) HolderCounts(ctx context.Context) (map[string]int, error) {
	var rows []struct {
		RoleName string `json:"role_name"`
		Count    int    `json:"count"`
	}
	if err := s.c.PrincipalRole.Query().
		GroupBy(principalrole.FieldRoleName).
		Aggregate(ent.Count()).
		Scan(ctx, &rows); err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.RoleName] = r.Count
	}
	return out, nil
}

// PrincipalsHolding lists the principals at a status that hold any of the
// roles, each once.
func (s *RoleStore) PrincipalsHolding(ctx context.Context, roles []string, status identity.Status) ([]string, error) {
	if len(roles) == 0 {
		return nil, nil
	}
	names := make([]any, len(roles))
	for i, r := range roles {
		names[i] = r
	}
	return s.c.Principal.Query().
		Where(
			principal.Status(string(status)),
			predicate.Principal(func(sel *entsql.Selector) {
				pr := entsql.Table(principalrole.Table)
				holders := entsql.Select(pr.C(principalrole.FieldPrincipalID)).From(pr).
					Where(entsql.In(pr.C(principalrole.FieldRoleName), names...))
				sel.Where(entsql.In(sel.C(principal.FieldID), holders))
			}),
		).
		Order(ent.Asc(principal.FieldID)).
		IDs(ctx)
}

// nameTaken reports whether a role other than except already has name,
// ignoring case: "Ops" and "ops" would read as one role everywhere a person
// sees them.
func nameTaken(ctx context.Context, tx *ent.Tx, name, except string) (bool, error) {
	names, err := tx.Role.Query().IDs(ctx)
	if err != nil {
		return false, err
	}
	for _, n := range names {
		if n != except && strings.EqualFold(n, name) {
			return true, nil
		}
	}
	return false, nil
}

// customRole reads a role that may be changed: it exists and is not built in.
func customRole(ctx context.Context, tx *ent.Tx, name string) (*ent.Role, error) {
	r, err := tx.Role.Get(ctx, name)
	if ent.IsNotFound(err) {
		return nil, fmt.Errorf("%w: role %q", identity.ErrNotFound, name)
	}
	if err != nil {
		return nil, err
	}
	if r.Builtin {
		return nil, fmt.Errorf("%w: %q", identity.ErrBuiltinRole, name)
	}
	return r, nil
}

// CreateRole adds a custom role with no grants and no holders.
func (s *RoleStore) CreateRole(ctx context.Context, name, description string) error {
	return withTx(ctx, s.c, func(tx *ent.Tx) error {
		taken, err := nameTaken(ctx, tx, name, "")
		if err != nil {
			return err
		}
		if taken {
			return fmt.Errorf("%w: role %q", identity.ErrAlreadyExists, name)
		}
		err = tx.Role.Create().SetID(name).SetDescription(description).SetBuiltin(false).Exec(ctx)
		if ent.IsConstraintError(err) {
			return fmt.Errorf("%w: role %q", identity.ErrAlreadyExists, name)
		}
		return err
	})
}

// UpdateRole sets a custom role's description and, when newName differs,
// renames it. The name is the role's key in principal_role and, under the
// role provider, in permission_grant, so a rename moves both in the same
// transaction: nobody loses the role and the role loses no permission.
func (s *RoleStore) UpdateRole(ctx context.Context, name, newName, description string) error {
	return withTx(ctx, s.c, func(tx *ent.Tx) error {
		if _, err := customRole(ctx, tx, name); err != nil {
			return err
		}
		if newName == name {
			return tx.Role.UpdateOneID(name).SetDescription(description).Exec(ctx)
		}
		taken, err := nameTaken(ctx, tx, newName, name)
		if err != nil {
			return err
		}
		if taken {
			return fmt.Errorf("%w: role %q", identity.ErrAlreadyExists, newName)
		}
		if err := tx.Role.Create().SetID(newName).SetDescription(description).SetBuiltin(false).Exec(ctx); err != nil {
			if ent.IsConstraintError(err) {
				return fmt.Errorf("%w: role %q", identity.ErrAlreadyExists, newName)
			}
			return err
		}
		if _, err := tx.PrincipalRole.Update().
			Where(principalrole.RoleName(name)).
			SetRoleName(newName).Save(ctx); err != nil {
			return err
		}
		if _, err := tx.PermissionGrant.Update().
			Where(permissiongrant.Provider(identity.ProviderRole), permissiongrant.ProviderKey(name)).
			SetProviderKey(newName).Save(ctx); err != nil {
			return err
		}
		return tx.Role.DeleteOneID(name).Exec(ctx)
	})
}

// DeleteRole removes a custom role, every account's hold on it and every
// permission granted to it, in one transaction. Nothing refers to the role
// by a foreign key (ID-016), so each is removed by name here.
func (s *RoleStore) DeleteRole(ctx context.Context, name string) error {
	return withTx(ctx, s.c, func(tx *ent.Tx) error {
		if _, err := customRole(ctx, tx, name); err != nil {
			return err
		}
		if _, err := tx.PrincipalRole.Delete().Where(principalrole.RoleName(name)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.PermissionGrant.Delete().
			Where(permissiongrant.Provider(identity.ProviderRole), permissiongrant.ProviderKey(name)).
			Exec(ctx); err != nil {
			return err
		}
		return tx.Role.DeleteOneID(name).Exec(ctx)
	})
}
