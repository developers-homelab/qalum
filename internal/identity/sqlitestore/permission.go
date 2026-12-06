package sqlitestore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/permissiongrant"
	"github.com/developers-homelab/qalum/internal/db/ent/predicate"
	"github.com/developers-homelab/qalum/internal/db/ent/principal"
	"github.com/developers-homelab/qalum/internal/identity"
)

// PermissionGrantStore is the database-backed grant table (AUTH-070): one row
// per (permission, provider, provider_key), whatever the provider is.
type PermissionGrantStore struct {
	c *ent.Client
}

// NewPermissionGrantStore wraps c.
func NewPermissionGrantStore(c *ent.Client) *PermissionGrantStore {
	return &PermissionGrantStore{c: c}
}

// NewPermissions is the permission resolver over c, with every provider the
// server has: role and user.
func NewPermissions(c *ent.Client) *identity.Permissions {
	return &identity.Permissions{
		Grants: NewPermissionGrantStore(c),
		Providers: []identity.PermissionValueProvider{
			identity.RolePermissionProvider{Roles: NewRoleStore(c)},
			identity.UserPermissionProvider{Lookup: principalLookup{c: c}},
		},
	}
}

// GrantedTo reads every grant made to any of keys in one query.
func (s *PermissionGrantStore) GrantedTo(ctx context.Context, keys identity.ProviderKeys) ([]identity.PermissionGrant, error) {
	var matches []predicate.PermissionGrant
	for provider, ks := range keys {
		if len(ks) == 0 {
			continue
		}
		matches = append(matches, permissiongrant.And(
			permissiongrant.Provider(provider),
			permissiongrant.ProviderKeyIn(ks...),
		))
	}
	if len(matches) == 0 {
		return nil, nil
	}
	rows, err := s.c.PermissionGrant.Query().
		Where(permissiongrant.Or(matches...)).
		Order(ent.Asc(permissiongrant.FieldPermission), ent.Asc(permissiongrant.FieldProvider), ent.Asc(permissiongrant.FieldProviderKey)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return grantsOf(rows), nil
}

// GrantsOf lists the grants under one provider, by key then permission.
func (s *PermissionGrantStore) GrantsOf(ctx context.Context, provider string) ([]identity.PermissionGrant, error) {
	rows, err := s.c.PermissionGrant.Query().
		Where(permissiongrant.Provider(provider)).
		Order(ent.Asc(permissiongrant.FieldProviderKey), ent.Asc(permissiongrant.FieldPermission)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return grantsOf(rows), nil
}

// HoldersOf lists the grants of one permission.
func (s *PermissionGrantStore) HoldersOf(ctx context.Context, perm identity.Permission) ([]identity.PermissionGrant, error) {
	rows, err := s.c.PermissionGrant.Query().
		Where(permissiongrant.Permission(string(perm))).
		Order(ent.Asc(permissiongrant.FieldProvider), ent.Asc(permissiongrant.FieldProviderKey)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return grantsOf(rows), nil
}

// SetGrants grants and revokes permissions for one provider key in one
// transaction. An insert that meets an existing grant is not an error.
func (s *PermissionGrantStore) SetGrants(ctx context.Context, provider, key string, grant, revoke []identity.Permission) error {
	tx, err := s.c.Tx(ctx)
	if err != nil {
		return err
	}
	if len(revoke) > 0 {
		names := make([]string, len(revoke))
		for i, p := range revoke {
			names[i] = string(p)
		}
		if _, err := tx.PermissionGrant.Delete().Where(
			permissiongrant.Provider(provider),
			permissiongrant.ProviderKey(key),
			permissiongrant.PermissionIn(names...),
		).Exec(ctx); err != nil {
			return rollback(tx, err)
		}
	}
	for _, p := range grant {
		err := tx.PermissionGrant.Create().
			SetPermission(string(p)).SetProvider(provider).SetProviderKey(key).
			OnConflictColumns(permissiongrant.FieldPermission, permissiongrant.FieldProvider, permissiongrant.FieldProviderKey).
			DoNothing().Exec(ctx)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return rollback(tx, err)
		}
	}
	return tx.Commit()
}

// DeleteGrantsOf removes every grant under one provider key: a deleted
// account's own grants go with it (ABP's identity integration does the same).
func (s *PermissionGrantStore) DeleteGrantsOf(ctx context.Context, provider, key string) error {
	_, err := s.c.PermissionGrant.Delete().Where(
		permissiongrant.Provider(provider), permissiongrant.ProviderKey(key),
	).Exec(ctx)
	return err
}

func grantsOf(rows []*ent.PermissionGrant) []identity.PermissionGrant {
	out := make([]identity.PermissionGrant, len(rows))
	for i, r := range rows {
		out[i] = identity.PermissionGrant{
			Permission:  identity.Permission(r.Permission),
			Provider:    r.Provider,
			ProviderKey: r.ProviderKey,
		}
	}
	return out
}

func rollback(tx *ent.Tx, err error) error {
	if rerr := tx.Rollback(); rerr != nil {
		return fmt.Errorf("%w (rollback: %v)", err, rerr)
	}
	return err
}

// principalLookup answers the user provider's questions from the principal
// table.
type principalLookup struct{ c *ent.Client }

func (l principalLookup) PrincipalsAt(ctx context.Context, ids []string, status identity.Status) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return l.c.Principal.Query().
		Where(principal.IDIn(ids...), principal.Status(string(status))).
		Order(ent.Asc(principal.FieldID)).
		IDs(ctx)
}

func (l principalLookup) PrincipalExists(ctx context.Context, id string) (bool, error) {
	return l.c.Principal.Query().Where(principal.ID(id)).Exist(ctx)
}
