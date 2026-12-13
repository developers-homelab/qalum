package application

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/access/domain"
)

func newRandomRoleID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "role_" + hex.EncodeToString(b[:]), nil
}

// ListRoles returns all built-in and custom roles with their holder counts in a single aggregation query.
func (s *Service) ListRoles(ctx context.Context) ([]contracts.Role, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var out []contracts.Role
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		roles, err := s.stack.PolicyStore.ListRoles(work, foundation.HostScopeRef)
		if err != nil {
			return err
		}
		counts, err := s.stack.PolicyStore.RoleHolderCounts(work, foundation.HostScopeRef)
		if err != nil {
			return err
		}
		out = make([]contracts.Role, 0, len(roles))
		for _, r := range roles {
			out = append(out, contracts.Role{
				ID:          r.ID,
				Name:        r.Name,
				Description: r.Description,
				Builtin:     r.IsStatic,
				HolderCount: counts[r.ID],
				Version:     r.Version,
				CreatedAt:   r.CreatedAt,
				UpdatedAt:   r.UpdatedAt,
			})
		}
		return nil
	})
	return out, err
}

// CreateRole creates a custom role (requires roles:write).
func (s *Service) CreateRole(ctx context.Context, actorID, name, description string) (contracts.Role, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermRolesWrite)
	if err != nil {
		return contracts.Role{}, err
	}
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if name == "" {
		return contracts.Role{}, fmt.Errorf("%w: role name is required", contracts.ErrInvalid)
	}
	var out contracts.Role
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if _, err := s.stack.PolicyStore.GetRoleByName(work, foundation.HostScopeRef, name); err == nil {
			return contracts.ErrConflict
		} else if !errors.Is(err, policy.ErrNotFound) {
			return err
		}
		roleID, err := newRandomRoleID()
		if err != nil {
			return err
		}
		created, err := s.stack.PolicyStore.CreateRole(work, policy.Role{
			Scope:       foundation.HostScopeRef,
			ID:          roleID,
			Name:        name,
			Description: description,
			IsStatic:    false,
		})
		if err != nil {
			return mapPolicyErr(err)
		}
		if err := s.recordAuditInUOW(work, actorID, "", "role_created", map[string]any{
			"actor_id": actorID,
			"role":     created.Name,
		}); err != nil {
			return err
		}
		out = contracts.Role{
			ID:          created.ID,
			Name:        created.Name,
			Description: created.Description,
			Builtin:     created.IsStatic,
			Version:     created.Version,
			CreatedAt:   created.CreatedAt,
			UpdatedAt:   created.UpdatedAt,
		}
		return nil
	})
	return out, err
}

// UpdateRole renames or updates a custom role's description (refuses built-in roles).
// When description is nil, the role's existing description is preserved.
func (s *Service) UpdateRole(ctx context.Context, actorID, currentName, newName string, description *string) (contracts.Role, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermRolesWrite)
	if err != nil {
		return contracts.Role{}, err
	}
	currentName = strings.TrimSpace(currentName)
	newName = strings.TrimSpace(newName)
	if newName == "" {
		newName = currentName
	}
	var out contracts.Role
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		existing, err := s.stack.PolicyStore.GetRoleByName(work, foundation.HostScopeRef, currentName)
		if err != nil {
			return mapPolicyErr(err)
		}
		if existing.IsStatic {
			return contracts.ErrBuiltinRole
		}
		if !strings.EqualFold(newName, existing.Name) {
			if other, err := s.stack.PolicyStore.GetRoleByName(work, foundation.HostScopeRef, newName); err == nil && other.ID != existing.ID {
				return contracts.ErrConflict
			} else if err != nil && !errors.Is(err, policy.ErrNotFound) {
				return err
			}
		}
		existing.Name = newName
		if description != nil {
			existing.Description = strings.TrimSpace(*description)
		}
		updated, err := s.stack.PolicyStore.UpdateRole(work, existing, existing.Version)
		if err != nil {
			return mapPolicyErr(err)
		}
		counts, err := s.stack.PolicyStore.RoleHolderCounts(work, foundation.HostScopeRef)
		if err != nil {
			return err
		}
		if err := s.recordAuditInUOW(work, actorID, "", "role_updated", map[string]any{
			"actor_id": actorID,
			"role":     updated.Name,
		}); err != nil {
			return err
		}
		out = contracts.Role{
			ID:          updated.ID,
			Name:        updated.Name,
			Description: updated.Description,
			Builtin:     updated.IsStatic,
			HolderCount: counts[updated.ID],
			Version:     updated.Version,
			CreatedAt:   updated.CreatedAt,
			UpdatedAt:   updated.UpdatedAt,
		}
		return nil
	})
	return out, err
}

// DeleteRole cascade-deletes a custom role together with its assignments and grants.
func (s *Service) DeleteRole(ctx context.Context, actorID, name string) error {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermRolesWrite)
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		existing, err := s.stack.PolicyStore.GetRoleByName(work, foundation.HostScopeRef, strings.TrimSpace(name))
		if err != nil {
			return mapPolicyErr(err)
		}
		if existing.IsStatic {
			return contracts.ErrBuiltinRole
		}
		beforeAssign, err := s.activeHoldersOfPerm(work, foundation.PermRolesAssign)
		if err != nil {
			return err
		}
		beforePermWrite, err := s.activeHoldersOfPerm(work, foundation.PermRolesPermissionsWrite)
		if err != nil {
			return err
		}
		// Delete atomically via panGOlin DeleteRoleCascade, then verify CN-024 last-admin guard before commit.
		if err := s.stack.PolicyStore.DeleteRoleCascade(work, foundation.HostScopeRef, existing.ID); err != nil {
			return mapPolicyErr(err)
		}
		if err := s.meta.DeleteRoleAllGrantSources(work, existing.ID); err != nil {
			return err
		}
		if len(beforeAssign) > 0 {
			afterAssign, err := s.activeHoldersOfPerm(work, foundation.PermRolesAssign)
			if err != nil {
				return err
			}
			if len(afterAssign) == 0 {
				return contracts.ErrLastAdmin
			}
		}
		if len(beforePermWrite) > 0 {
			afterPermWrite, err := s.activeHoldersOfPerm(work, foundation.PermRolesPermissionsWrite)
			if err != nil {
				return err
			}
			if len(afterPermWrite) == 0 {
				return contracts.ErrLastAdmin
			}
		}
		return s.recordAuditInUOW(work, actorID, "", "role_deleted", map[string]any{
			"actor_id": actorID,
			"role":     existing.Name,
		})
	})
}

// GrantRole assigns roleName to targetID with source="manual" (requires roles:assign).
func (s *Service) GrantRole(ctx context.Context, actorID, targetID, roleName string) error {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermRolesAssign)
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if _, err := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, targetID); err != nil {
			return mapIdentityErr(err)
		}
		roleObj, err := s.stack.PolicyStore.GetRoleByName(work, foundation.HostScopeRef, strings.TrimSpace(roleName))
		if err != nil {
			return mapPolicyErr(err)
		}
		if err := s.stack.PolicyStore.AssignRole(work, policy.RoleAssignment{
			Scope:     foundation.HostScopeRef,
			Principal: scope.PrincipalRef{Kind: "user", ID: targetID},
			RoleID:    roleObj.ID,
		}); err != nil {
			return err
		}
		if err := s.meta.SetRoleGrantSource(work, targetID, roleObj.ID, contracts.GrantSourceManual, s.now()); err != nil {
			return err
		}
		return s.recordAuditInUOW(work, targetID, "", "role_granted", map[string]any{
			"actor_id": actorID,
			"role":     roleObj.Name,
			"source":   contracts.GrantSourceManual,
		})
	})
}

// RevokeRole removes roleName from targetID (enforcing CN-024 last-admin guard).
func (s *Service) RevokeRole(ctx context.Context, actorID, targetID, roleName string) error {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermRolesAssign)
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		roleObj, err := s.stack.PolicyStore.GetRoleByName(work, foundation.HostScopeRef, strings.TrimSpace(roleName))
		if err != nil {
			return mapPolicyErr(err)
		}
		beforeAssign, err := s.activeHoldersOfPerm(work, foundation.PermRolesAssign)
		if err != nil {
			return err
		}
		beforePermWrite, err := s.activeHoldersOfPerm(work, foundation.PermRolesPermissionsWrite)
		if err != nil {
			return err
		}
		if err := s.stack.PolicyStore.UnassignRole(work, foundation.HostScopeRef, scope.PrincipalRef{Kind: "user", ID: targetID}, roleObj.ID); err != nil {
			return err
		}
		if err := s.refreshRoleSourceInUOW(work, targetID, roleObj.ID); err != nil {
			return err
		}
		if len(beforeAssign) > 0 {
			afterAssign, err := s.activeHoldersOfPerm(work, foundation.PermRolesAssign)
			if err != nil {
				return err
			}
			if len(afterAssign) == 0 {
				return contracts.ErrLastAdmin
			}
		}
		if len(beforePermWrite) > 0 {
			afterPermWrite, err := s.activeHoldersOfPerm(work, foundation.PermRolesPermissionsWrite)
			if err != nil {
				return err
			}
			if len(afterPermWrite) == 0 {
				return contracts.ErrLastAdmin
			}
		}
		return s.recordAuditInUOW(work, targetID, "", "role_revoked", map[string]any{
			"actor_id": actorID,
			"role":     roleObj.Name,
			"source":   contracts.GrantSourceManual,
		})
	})
}

// ListRoleGrants lists all 33 shipped permissions and whether roleName holds each.
func (s *Service) ListRoleGrants(ctx context.Context, roleName string) ([]contracts.GrantInfo, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var out []contracts.GrantInfo
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		roleObj, err := s.stack.PolicyStore.GetRoleByName(work, foundation.HostScopeRef, strings.TrimSpace(roleName))
		if err != nil {
			return mapPolicyErr(err)
		}
		grants, err := s.stack.PolicyStore.ListGrants(work, foundation.HostScopeRef, policy.ProviderRole, roleObj.ID)
		if err != nil {
			return err
		}
		granted := map[string]bool{}
		for _, g := range grants {
			if g.Decision == policy.Allow {
				granted[g.Permission] = true
			}
		}
		defs := foundation.PermissionDefinitions()
		out = make([]contracts.GrantInfo, 0, len(defs))
		for _, d := range defs {
			by := []contracts.GrantedBy{}
			if granted[d.Code] {
				by = append(by, contracts.GrantedBy{Provider: "role", ProviderKey: roleObj.Name})
			}
			out = append(out, contracts.GrantInfo{
				Permission: d.Code,
				Group:      d.Group,
				Scope:      string(d.Scope),
				Parent:     d.Parent,
				Granted:    granted[d.Code],
				GrantedBy:  by,
			})
		}
		return nil
	})
	return out, err
}

// SetRoleGrants mutates permissions granted to roleName (requires roles.permissions:write).
func (s *Service) SetRoleGrants(ctx context.Context, actorID, roleName string, changes []contracts.GrantChange) ([]contracts.GrantChange, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermRolesPermissionsWrite)
	if err != nil {
		return nil, err
	}
	var applied []contracts.GrantChange
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		roleObj, err := s.stack.PolicyStore.GetRoleByName(work, foundation.HostScopeRef, strings.TrimSpace(roleName))
		if err != nil {
			return mapPolicyErr(err)
		}
		beforeAssign, err := s.activeHoldersOfPerm(work, foundation.PermRolesAssign)
		if err != nil {
			return err
		}
		beforePermWrite, err := s.activeHoldersOfPerm(work, foundation.PermRolesPermissionsWrite)
		if err != nil {
			return err
		}
		existing, err := s.stack.PolicyStore.ListGrants(work, foundation.HostScopeRef, policy.ProviderRole, roleObj.ID)
		if err != nil {
			return err
		}
		has := map[string]bool{}
		for _, g := range existing {
			if g.Decision == policy.Allow {
				has[g.Permission] = true
			}
		}
		for _, ch := range changes {
			if _, ok := foundation.PermissionDefinitionOf(ch.Permission); !ok {
				return fmt.Errorf("%w: unknown permission %q", contracts.ErrInvalid, ch.Permission)
			}
		}
		actorPerms, err := s.effectivePermMap(work, actorID)
		if err != nil {
			return err
		}
		for _, ch := range changes {
			if !actorPerms[ch.Permission] {
				return contracts.ErrForbidden
			}
		}
		for _, ch := range changes {
			if has[ch.Permission] == ch.Granted {
				continue
			}
			dec := policy.Abstain
			if ch.Granted {
				dec = policy.Allow
			}
			if err := s.stack.PolicyStore.SetGrant(work, policy.Grant{
				Scope:       foundation.HostScopeRef,
				Provider:    policy.ProviderRole,
				ProviderKey: roleObj.ID,
				Permission:  ch.Permission,
				Decision:    dec,
			}); err != nil {
				return err
			}
			has[ch.Permission] = ch.Granted
			applied = append(applied, ch)
		}
		if len(applied) > 0 {
			if len(beforeAssign) > 0 {
				afterAssign, err := s.activeHoldersOfPerm(work, foundation.PermRolesAssign)
				if err != nil {
					return err
				}
				if len(afterAssign) == 0 {
					return contracts.ErrLastAdmin
				}
			}
			if len(beforePermWrite) > 0 {
				afterPermWrite, err := s.activeHoldersOfPerm(work, foundation.PermRolesPermissionsWrite)
				if err != nil {
					return err
				}
				if len(afterPermWrite) == 0 {
					return contracts.ErrLastAdmin
				}
			}
			for _, ch := range applied {
				ev := "permission_revoked"
				if ch.Granted {
					ev = "permission_granted"
				}
				if err := s.recordAuditInUOW(work, actorID, "", ev, map[string]any{
					"actor_id":     actorID,
					"permission":   ch.Permission,
					"provider":     "role",
					"provider_key": roleObj.Name,
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return applied, err
}

// ListUserGrants lists all 33 permissions with both direct user grants and inherited role grants.
func (s *Service) ListUserGrants(ctx context.Context, targetID string) ([]contracts.GrantInfo, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var out []contracts.GrantInfo
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		if _, err := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, targetID); err != nil {
			return mapIdentityErr(err)
		}
		pRef := scope.PrincipalRef{Kind: "user", ID: targetID}
		byPerm := map[string][]contracts.GrantedBy{}

		// Direct user grants
		uGrants, err := s.stack.PolicyStore.ListGrants(work, foundation.HostScopeRef, policy.ProviderUser, policy.PrincipalKey(pRef))
		if err != nil {
			return err
		}
		for _, g := range uGrants {
			if g.Decision == policy.Allow {
				byPerm[g.Permission] = append(byPerm[g.Permission], contracts.GrantedBy{
					Provider:    "user",
					ProviderKey: targetID,
				})
			}
		}
		// Role-inherited grants
		roleIDs, err := s.stack.PolicyStore.PrincipalRoleIDs(work, foundation.HostScopeRef, pRef)
		if err != nil {
			return err
		}
		for _, rid := range roleIDs {
			rName := rid
			if r, rerr := s.stack.PolicyStore.GetRole(work, foundation.HostScopeRef, rid); rerr == nil {
				rName = r.Name
			}
			rGrants, err := s.stack.PolicyStore.ListGrants(work, foundation.HostScopeRef, policy.ProviderRole, rid)
			if err != nil {
				return err
			}
			for _, g := range rGrants {
				if g.Decision == policy.Allow {
					byPerm[g.Permission] = append(byPerm[g.Permission], contracts.GrantedBy{
						Provider:    "role",
						ProviderKey: rName,
					})
				}
			}
		}
		defs := foundation.PermissionDefinitions()
		out = make([]contracts.GrantInfo, 0, len(defs))
		for _, d := range defs {
			by := byPerm[d.Code]
			if by == nil {
				by = []contracts.GrantedBy{}
			}
			out = append(out, contracts.GrantInfo{
				Permission: d.Code,
				Group:      d.Group,
				Scope:      string(d.Scope),
				Parent:     d.Parent,
				Granted:    len(by) > 0,
				GrantedBy:  by,
			})
		}
		return nil
	})
	return out, err
}

// SetUserGrants mutates direct user-provider grants on targetID (requires users.permissions:write).
func (s *Service) SetUserGrants(ctx context.Context, actorID, targetID string, changes []contracts.GrantChange) ([]contracts.GrantChange, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermUsersPermissionsWrite)
	if err != nil {
		return nil, err
	}
	var applied []contracts.GrantChange
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if _, err := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, targetID); err != nil {
			return mapIdentityErr(err)
		}
		beforeAssign, err := s.activeHoldersOfPerm(work, foundation.PermRolesAssign)
		if err != nil {
			return err
		}
		beforePermWrite, err := s.activeHoldersOfPerm(work, foundation.PermRolesPermissionsWrite)
		if err != nil {
			return err
		}
		pKey := policy.PrincipalKey(scope.PrincipalRef{Kind: "user", ID: targetID})
		existing, err := s.stack.PolicyStore.ListGrants(work, foundation.HostScopeRef, policy.ProviderUser, pKey)
		if err != nil {
			return err
		}
		has := map[string]bool{}
		for _, g := range existing {
			if g.Decision == policy.Allow {
				has[g.Permission] = true
			}
		}
		for _, ch := range changes {
			if _, ok := foundation.PermissionDefinitionOf(ch.Permission); !ok {
				return fmt.Errorf("%w: unknown permission %q", contracts.ErrInvalid, ch.Permission)
			}
		}
		actorPerms, err := s.effectivePermMap(work, actorID)
		if err != nil {
			return err
		}
		for _, ch := range changes {
			if !actorPerms[ch.Permission] {
				return contracts.ErrForbidden
			}
		}
		for _, ch := range changes {
			if has[ch.Permission] == ch.Granted {
				continue
			}
			dec := policy.Abstain
			if ch.Granted {
				dec = policy.Allow
			}
			if err := s.stack.PolicyStore.SetGrant(work, policy.Grant{
				Scope:       foundation.HostScopeRef,
				Provider:    policy.ProviderUser,
				ProviderKey: pKey,
				Permission:  ch.Permission,
				Decision:    dec,
			}); err != nil {
				return err
			}
			has[ch.Permission] = ch.Granted
			applied = append(applied, ch)
		}
		if len(applied) > 0 {
			if len(beforeAssign) > 0 {
				afterAssign, err := s.activeHoldersOfPerm(work, foundation.PermRolesAssign)
				if err != nil {
					return err
				}
				if len(afterAssign) == 0 {
					return contracts.ErrLastAdmin
				}
			}
			if len(beforePermWrite) > 0 {
				afterPermWrite, err := s.activeHoldersOfPerm(work, foundation.PermRolesPermissionsWrite)
				if err != nil {
					return err
				}
				if len(afterPermWrite) == 0 {
					return contracts.ErrLastAdmin
				}
			}
		}
		if len(applied) > 0 {
			for _, ch := range applied {
				ev := "permission_revoked"
				if ch.Granted {
					ev = "permission_granted"
				}
				if err := s.recordAuditInUOW(work, targetID, "", ev, map[string]any{
					"actor_id":     actorID,
					"permission":   ch.Permission,
					"provider":     "user",
					"provider_key": targetID,
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return applied, err
}

// syncClaimRoleInUOW grants or revokes roleID for principalID based on an OIDC
// group claim while respecting manual/seed grants (never overwriting or revoking
// a grant that was made manually or by seed).
func (s *Service) syncClaimRoleInUOW(work context.Context, principalID, roleID string, shouldHold bool) error {
	pRef := scope.PrincipalRef{Kind: "user", ID: principalID}
	heldRoles, err := s.stack.PolicyStore.PrincipalRoleIDs(work, foundation.HostScopeRef, pRef)
	if err != nil {
		return err
	}
	held := false
	for _, r := range heldRoles {
		if r == roleID {
			held = true
			break
		}
	}
	sources, err := s.meta.GetRoleGrantSources(work, principalID)
	if err != nil {
		return err
	}
	src := sources[roleID]

	if shouldHold {
		if err := s.stack.PolicyStore.AssignRole(work, policy.RoleAssignment{
			Scope:     foundation.HostScopeRef,
			Principal: pRef,
			RoleID:    roleID,
			Origin:    foundation.RoleOriginClaim,
		}); err != nil {
			return err
		}
		if src != contracts.GrantSourceManual && src != contracts.GrantSourceSeed {
			if err := s.meta.SetRoleGrantSource(work, principalID, roleID, contracts.GrantSourceClaim, s.now()); err != nil {
				return err
			}
		}
		if held {
			return nil
		}
		return s.recordAuditInUOW(work, principalID, "", "role_granted", map[string]any{
			"actor_id": foundation.SystemPrincipalID,
			"role":     roleID,
			"source":   contracts.GrantSourceClaim,
		})
	}

	// Revoke ONLY if the role was granted by an OIDC claim (never touch manual/seed grants).
	if !held {
		return nil
	}
	assignments, err := s.stack.PolicyStore.ListRoleAssignments(work, foundation.HostScopeRef)
	if err != nil {
		return err
	}
	claimHeld, otherHeld := false, false
	for _, a := range assignments {
		if a.Principal == pRef && a.RoleID == roleID {
			if a.Origin == foundation.RoleOriginClaim {
				claimHeld = true
			} else {
				otherHeld = true
			}
		}
	}
	if !claimHeld {
		return nil
	}
	beforeHolders, err := s.activeHoldersOfPerm(work, foundation.PermRolesAssign)
	if err != nil {
		return err
	}
	if !otherHeld && domain.RemainingActiveHolders(beforeHolders, principalID) == 0 {
		for _, h := range beforeHolders {
			if h == principalID {
				return nil // Never strip the last active administrator via OIDC claim drop.
			}
		}
	}
	if err := s.stack.PolicyStore.UnassignRoleByOrigin(work, foundation.HostScopeRef, pRef, roleID, foundation.RoleOriginClaim); err != nil {
		return err
	}
	if err := s.refreshRoleSourceInUOW(work, principalID, roleID); err != nil {
		return err
	}
	return s.recordAuditInUOW(work, principalID, "", "role_revoked", map[string]any{
		"actor_id": foundation.SystemPrincipalID,
		"role":     roleID,
		"source":   contracts.GrantSourceClaim,
	})
}

// refreshRoleSourceInUOW keeps the console's source label aligned with the
// effective assignment after removing one v0.8.0 ownership origin.
func (s *Service) refreshRoleSourceInUOW(work context.Context, principalID, roleID string) error {
	assignments, err := s.stack.PolicyStore.ListRoleAssignments(work, foundation.HostScopeRef)
	if err != nil {
		return err
	}
	source := ""
	for _, a := range assignments {
		if a.Principal != (scope.PrincipalRef{Kind: "user", ID: principalID}) || a.RoleID != roleID {
			continue
		}
		if a.Origin == policy.OriginManual {
			source = contracts.GrantSourceManual
			break
		}
		source = contracts.GrantSourceClaim
	}
	if source == "" {
		return s.meta.DeleteRoleGrantSource(work, principalID, roleID)
	}
	return s.meta.SetRoleGrantSource(work, principalID, roleID, source, s.now())
}

func (s *Service) removeAllRolesInUOW(work context.Context, principal scope.PrincipalRef) error {
	assignments, err := s.stack.PolicyStore.ListRoleAssignments(work, foundation.HostScopeRef)
	if err != nil {
		return err
	}
	for _, a := range assignments {
		if a.Principal == principal {
			if err := s.stack.PolicyStore.UnassignRoleByOrigin(work, foundation.HostScopeRef, principal, a.RoleID, a.Origin); err != nil {
				return err
			}
		}
	}
	return nil
}

func mapPolicyErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, policy.ErrNotFound):
		return contracts.ErrNotFound
	case errors.Is(err, policy.ErrConflict):
		return contracts.ErrConflict
	case errors.Is(err, policy.ErrStaticRole):
		return contracts.ErrBuiltinRole
	case errors.Is(err, policy.ErrInvalid):
		return fmt.Errorf("%w: %v", contracts.ErrInvalid, err)
	case errors.Is(err, scope.ErrDenied):
		return contracts.ErrForbidden
	default:
		return err
	}
}
