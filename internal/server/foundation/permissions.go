package foundation

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// PermissionScope describes whose resources a Qalum permission reaches.
type PermissionScope string

const (
	ScopeOwn    PermissionScope = "own"
	ScopeAny    PermissionScope = "any"
	ScopeSystem PermissionScope = "system"
)

// Permission groups in the canonical order displayed by the console.
const (
	GroupTunnels    = "tunnels"
	GroupAPIKeys    = "apikeys"
	GroupDeviceKeys = "devicekeys"
	GroupUsers      = "users"
	GroupRoles      = "roles"
	GroupIdentities = "identities"
	GroupRemote     = "remote"
	GroupAudit      = "audit"
	GroupSettings   = "settings"
)

// Built-in static role identifiers and names (AUTH-071).
// Role IDs equal their canonical names so panGOlin policy.Role.ID and Qalum
// console role names stay 1:1 for built-in roles.
const (
	RoleAdmin = "admin"
	RoleUser  = "user"
	// RoleOriginClaim owns Qalum's aggregate OIDC admin-claim assignment.
	// Manual and seed assignments retain policy.OriginManual independently.
	RoleOriginClaim = "qalum:claim"
)

// Shipped Qalum permission codes (AUTH-073, AUTH-074; 33 total).
const (
	PermDeviceKeysRead     = "devicekeys:read"
	PermDeviceKeysRevoke   = "devicekeys:revoke"
	PermDeviceKeysCreate   = "devicekeys:create"
	PermAPIKeysCreate      = "apikeys:create"
	PermAPIKeysRead        = "apikeys:read"
	PermAPIKeysRevoke      = "apikeys:revoke"
	PermTunnelsRead        = "tunnels:read"
	PermTunnelsClose       = "tunnels:close"
	PermIdentitiesBind     = "identities:bind"
	PermDeviceKeysSettings = "devicekeys:settings"

	PermDeviceKeysReadAny   = "devicekeys:read.any"
	PermDeviceKeysRevokeAny = "devicekeys:revoke.any"
	PermAPIKeysReadAny      = "apikeys:read.any"
	PermAPIKeysRevokeAny    = "apikeys:revoke.any"
	PermTunnelsReadAny      = "tunnels:read.any"
	PermTunnelsCloseAny     = "tunnels:close.any"

	PermUsersCreate           = "users:create"
	PermUsersRead             = "users:read"
	PermUsersWrite            = "users:write"
	PermUsersSuspend          = "users:suspend"
	PermUsersDelete           = "users:delete"
	PermUsersApprove          = "users:approve"
	PermRolesAssign           = "roles:assign"
	PermRolesWrite            = "roles:write"
	PermRolesPermissionsWrite = "roles.permissions:write"
	PermUsersPermissionsWrite = "users.permissions:write"
	PermAuditRead             = "audit:read"
	PermAuditExport           = "audit:export"
	PermSettingsWrite         = "settings:write"

	PermRemoteEnable    = "remote:enable"
	PermRemoteUse       = "remote:use"
	PermRemoteConfigure = "remote:configure"
	PermRemoteManage    = "remote:manage"
)

// PermissionDefinition describes one shipped Qalum permission in code.
type PermissionDefinition struct {
	Code     string
	Group    string
	Scope    PermissionScope
	Parent   string
	UserRole bool
}

var qalumPermissionDefinitions = []PermissionDefinition{
	{Code: PermTunnelsRead, Group: GroupTunnels, Scope: ScopeOwn, UserRole: true},
	{Code: PermTunnelsClose, Group: GroupTunnels, Scope: ScopeOwn, Parent: PermTunnelsRead, UserRole: true},
	{Code: PermTunnelsReadAny, Group: GroupTunnels, Scope: ScopeAny},
	{Code: PermTunnelsCloseAny, Group: GroupTunnels, Scope: ScopeAny, Parent: PermTunnelsReadAny},

	{Code: PermAPIKeysRead, Group: GroupAPIKeys, Scope: ScopeOwn, UserRole: true},
	{Code: PermAPIKeysCreate, Group: GroupAPIKeys, Scope: ScopeOwn, Parent: PermAPIKeysRead, UserRole: true},
	{Code: PermAPIKeysRevoke, Group: GroupAPIKeys, Scope: ScopeOwn, Parent: PermAPIKeysRead, UserRole: true},
	{Code: PermAPIKeysReadAny, Group: GroupAPIKeys, Scope: ScopeAny},
	{Code: PermAPIKeysRevokeAny, Group: GroupAPIKeys, Scope: ScopeAny, Parent: PermAPIKeysReadAny},

	{Code: PermDeviceKeysRead, Group: GroupDeviceKeys, Scope: ScopeOwn, UserRole: true},
	{Code: PermDeviceKeysCreate, Group: GroupDeviceKeys, Scope: ScopeOwn, Parent: PermDeviceKeysRead, UserRole: true},
	{Code: PermDeviceKeysRevoke, Group: GroupDeviceKeys, Scope: ScopeOwn, Parent: PermDeviceKeysRead, UserRole: true},
	{Code: PermDeviceKeysSettings, Group: GroupDeviceKeys, Scope: ScopeOwn, Parent: PermDeviceKeysRead, UserRole: true},
	{Code: PermDeviceKeysReadAny, Group: GroupDeviceKeys, Scope: ScopeAny},
	{Code: PermDeviceKeysRevokeAny, Group: GroupDeviceKeys, Scope: ScopeAny, Parent: PermDeviceKeysReadAny},

	{Code: PermUsersRead, Group: GroupUsers, Scope: ScopeAny},
	{Code: PermUsersCreate, Group: GroupUsers, Scope: ScopeAny, Parent: PermUsersRead},
	{Code: PermUsersWrite, Group: GroupUsers, Scope: ScopeAny, Parent: PermUsersRead},
	{Code: PermUsersSuspend, Group: GroupUsers, Scope: ScopeAny, Parent: PermUsersRead},
	{Code: PermUsersDelete, Group: GroupUsers, Scope: ScopeAny, Parent: PermUsersRead},
	{Code: PermUsersApprove, Group: GroupUsers, Scope: ScopeAny, Parent: PermUsersRead},
	{Code: PermUsersPermissionsWrite, Group: GroupUsers, Scope: ScopeAny, Parent: PermUsersRead},

	{Code: PermRolesAssign, Group: GroupRoles, Scope: ScopeAny},
	{Code: PermRolesPermissionsWrite, Group: GroupRoles, Scope: ScopeSystem},
	{Code: PermRolesWrite, Group: GroupRoles, Scope: ScopeSystem},

	{Code: PermIdentitiesBind, Group: GroupIdentities, Scope: ScopeOwn, UserRole: true},

	{Code: PermRemoteEnable, Group: GroupRemote, Scope: ScopeOwn, UserRole: true},
	{Code: PermRemoteUse, Group: GroupRemote, Scope: ScopeOwn, UserRole: true},
	{Code: PermRemoteConfigure, Group: GroupRemote, Scope: ScopeOwn, Parent: PermRemoteUse},
	{Code: PermRemoteManage, Group: GroupRemote, Scope: ScopeSystem},

	{Code: PermAuditRead, Group: GroupAudit, Scope: ScopeSystem},
	{Code: PermAuditExport, Group: GroupAudit, Scope: ScopeSystem, Parent: PermAuditRead},

	{Code: PermSettingsWrite, Group: GroupSettings, Scope: ScopeSystem},
}

var qalumPermissionGroups = []policy.PermissionGroup{
	{Name: GroupTunnels, DisplayName: "Tunnels"},
	{Name: GroupAPIKeys, DisplayName: "API Keys"},
	{Name: GroupDeviceKeys, DisplayName: "Device Keys"},
	{Name: GroupUsers, DisplayName: "Users"},
	{Name: GroupRoles, DisplayName: "Roles"},
	{Name: GroupIdentities, DisplayName: "Identities"},
	{Name: GroupRemote, DisplayName: "Remote"},
	{Name: GroupAudit, DisplayName: "Audit"},
	{Name: GroupSettings, DisplayName: "Settings"},
}

// PermissionDefinitions returns a defensive copy of all 33 shipped Qalum
// permissions in canonical console display order.
func PermissionDefinitions() []PermissionDefinition {
	return append([]PermissionDefinition(nil), qalumPermissionDefinitions...)
}

// PermissionDefinitionOf looks up a Qalum permission definition by code.
func PermissionDefinitionOf(code string) (PermissionDefinition, bool) {
	for _, d := range qalumPermissionDefinitions {
		if d.Code == code {
			return d, true
		}
	}
	return PermissionDefinition{}, false
}

// AnyPermission returns the ".any" counterpart of a permission code.
func AnyPermission(code string) string {
	if strings.HasSuffix(code, ".any") {
		return code
	}
	return code + ".any"
}

// Allows checks whether effective grants permit actorID to perform perm on a
// resource owned by ownerID (AUTH-073: own resource accepts perm or perm.any;
// foreign resource requires perm.any).
func Allows(effective map[string]bool, perm, actorID, ownerID string) bool {
	if actorID != "" && actorID == ownerID {
		return effective[perm] || effective[AnyPermission(perm)]
	}
	return effective[AnyPermission(perm)]
}

// RegisterQalumPermissions registers all 33 Qalum permissions into a panGOlin
// policy.DefinitionBuilder.
func RegisterQalumPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return policy.ErrInvalid
	}
	for _, g := range qalumPermissionGroups {
		b.AddGroup(g)
	}
	for _, d := range qalumPermissionDefinitions {
		b.Add(policy.PermissionDefinition{
			Code:        d.Code,
			Group:       d.Group,
			Parent:      d.Parent,
			DisplayName: d.Code,
		})
	}
	return nil
}

// NewPolicyRegistry constructs the immutable panGOlin permission registry for Qalum.
func NewPolicyRegistry() (*policy.Registry, error) {
	return policy.NewRegistry(policy.DefinitionProviderFunc(RegisterQalumPermissions))
}

// DefinedPermissionCodes returns all registered Qalum permission codes for
// tools/archguard static validation.
func DefinedPermissionCodes() []string {
	reg, err := NewPolicyRegistry()
	if err != nil {
		panic(fmt.Sprintf("foundation: build policy registry: %v", err))
	}
	return reg.Codes()
}

// SeedBuiltinRoles idempotently creates the shipped static roles ("admin" and
// "user") and grants any missing built-in role permissions without revoking
// operator-added custom grants.
func SeedBuiltinRoles(ctx context.Context, store policy.GrantStore, target scope.ScopeRef) error {
	if store == nil {
		return policy.ErrInvalid
	}
	builtinRoles := []struct {
		id          string
		name        string
		description string
		allPerms    bool
	}{
		{id: RoleAdmin, name: RoleAdmin, description: "Built-in administrator role", allPerms: true},
		{id: RoleUser, name: RoleUser, description: "Built-in user role", allPerms: false},
	}

	for _, br := range builtinRoles {
		if _, err := store.GetRole(ctx, target, br.id); err != nil {
			if !errors.Is(err, policy.ErrNotFound) {
				return fmt.Errorf("foundation: lookup built-in role %s: %w", br.id, err)
			}
			_, createErr := store.CreateRole(ctx, policy.Role{
				Scope:       target,
				ID:          br.id,
				Name:        br.name,
				Description: br.description,
				IsStatic:    true,
			})
			if createErr != nil && !errors.Is(createErr, policy.ErrConflict) {
				return fmt.Errorf("foundation: create built-in role %s: %w", br.id, createErr)
			}
		}

		existing, err := store.ListGrants(ctx, target, policy.ProviderRole, br.id)
		if err != nil {
			return fmt.Errorf("foundation: list grants for %s: %w", br.id, err)
		}
		present := make(map[string]bool, len(existing))
		for _, g := range existing {
			present[g.Permission] = true
		}

		for _, def := range qalumPermissionDefinitions {
			if !br.allPerms && !def.UserRole {
				continue
			}
			if present[def.Code] {
				continue
			}
			if err := store.SetGrant(ctx, policy.Grant{
				Scope:       target,
				Provider:    policy.ProviderRole,
				ProviderKey: br.id,
				Permission:  def.Code,
				Decision:    policy.Allow,
			}); err != nil {
				return fmt.Errorf("foundation: grant %s to %s: %w", def.Code, br.id, err)
			}
		}
	}
	return nil
}
