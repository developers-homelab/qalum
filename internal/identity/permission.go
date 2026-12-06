package identity

import (
	"context"
	"errors"
	"fmt"
)

// permission.go is the permission side of AUTH-070, modelled on ABP's
// permission system: what can be granted (the definitions), what has been
// granted (one flat grant shape), how a caller's grants are found (value
// providers), and how grants are changed (SetGrants, ABP's PermissionManager).
//
// A grant is (permission, provider, key). A provider names a kind of thing a
// permission can be granted to; the key names one of them. Two providers ship:
// role, whose keys are role names, and user, whose key is the principal ID.
// Checking is two steps: every provider works out the caller's keys, then one
// query reads the grants of all of them. The permission side never learns who
// holds a role: that stays in identity (principal_role), behind the role
// provider. A new kind of grantee is a new provider, not a new join table.

// PermissionScope says whose resources a permission reaches (資源範圍).
type PermissionScope string

const (
	// ScopeOwn reaches the caller's own resources only (僅自己).
	ScopeOwn PermissionScope = "own"
	// ScopeAny reaches every user's resources (所有使用者).
	ScopeAny PermissionScope = "any"
	// ScopeSystem reaches the server as a whole (系統管理).
	ScopeSystem PermissionScope = "system"
)

// The permission groups (功能分類), in the order the console lists them.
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

// The grant providers (授予來源, AUTH-070).
const (
	// ProviderRole is the provider whose keys are role names.
	ProviderRole = "role"
	// ProviderUser is the provider whose key is a principal ID: a permission
	// granted straight to one account.
	ProviderUser = "user"
)

// PermissionDefinition is one permission the server knows (AUTH-074).
// Definitions live in code and are read-only: a permission no code checks
// would be a grant nothing consumes. The fields follow ABP's
// PermissionDefinition.
type PermissionDefinition struct {
	Name  Permission
	Group string
	Scope PermissionScope
	// Parent, when set, is the permission this one sits under. As in ABP the
	// server does not require the parent at check time; the console grants
	// the parent along with a child and withdraws the children with a parent.
	Parent Permission
	// Providers lists the grant providers this permission may be granted
	// through. Empty means every provider. A grant under another provider is
	// ignored when checking and refused when granting.
	Providers []string
	// Disabled turns the permission off for everybody: checking it answers
	// no, and it cannot be granted (ABP's IsEnabled = false).
	Disabled bool
	// UserRole says whether the built-in user role holds it. The built-in
	// admin role holds every definition, so there is nothing to say for it.
	UserRole bool
}

// Enabled is ABP's IsEnabled.
func (d PermissionDefinition) Enabled() bool { return !d.Disabled }

// AllowsProvider reports whether the permission may be granted through a
// provider.
func (d PermissionDefinition) AllowsProvider(provider string) bool {
	if len(d.Providers) == 0 {
		return true
	}
	for _, p := range d.Providers {
		if p == provider {
			return true
		}
	}
	return false
}

// permissionDefinitions is the shipped set. Adding a permission is one entry
// here, its console text, and a SchemaVersion bump so that the seed grants it
// to the built-in roles of an existing database.
var permissionDefinitions = []PermissionDefinition{
	{Name: PermTunnelsRead, Group: GroupTunnels, Scope: ScopeOwn, UserRole: true},
	{Name: PermTunnelsClose, Group: GroupTunnels, Scope: ScopeOwn, Parent: PermTunnelsRead, UserRole: true},
	{Name: PermTunnelsReadAny, Group: GroupTunnels, Scope: ScopeAny},
	{Name: PermTunnelsCloseAny, Group: GroupTunnels, Scope: ScopeAny, Parent: PermTunnelsReadAny},

	{Name: PermAPIKeysRead, Group: GroupAPIKeys, Scope: ScopeOwn, UserRole: true},
	{Name: PermAPIKeysCreate, Group: GroupAPIKeys, Scope: ScopeOwn, Parent: PermAPIKeysRead, UserRole: true},
	{Name: PermAPIKeysRevoke, Group: GroupAPIKeys, Scope: ScopeOwn, Parent: PermAPIKeysRead, UserRole: true},
	{Name: PermAPIKeysReadAny, Group: GroupAPIKeys, Scope: ScopeAny},
	{Name: PermAPIKeysRevokeAny, Group: GroupAPIKeys, Scope: ScopeAny, Parent: PermAPIKeysReadAny},

	{Name: PermDeviceKeysRead, Group: GroupDeviceKeys, Scope: ScopeOwn, UserRole: true},
	{Name: PermDeviceKeysCreate, Group: GroupDeviceKeys, Scope: ScopeOwn, Parent: PermDeviceKeysRead, UserRole: true},
	{Name: PermDeviceKeysRevoke, Group: GroupDeviceKeys, Scope: ScopeOwn, Parent: PermDeviceKeysRead, UserRole: true},
	{Name: PermDeviceKeysSettings, Group: GroupDeviceKeys, Scope: ScopeOwn, Parent: PermDeviceKeysRead, UserRole: true},
	{Name: PermDeviceKeysReadAny, Group: GroupDeviceKeys, Scope: ScopeAny},
	{Name: PermDeviceKeysRevokeAny, Group: GroupDeviceKeys, Scope: ScopeAny, Parent: PermDeviceKeysReadAny},

	{Name: PermUsersRead, Group: GroupUsers, Scope: ScopeAny},
	{Name: PermUsersCreate, Group: GroupUsers, Scope: ScopeAny, Parent: PermUsersRead},
	{Name: PermUsersWrite, Group: GroupUsers, Scope: ScopeAny, Parent: PermUsersRead},
	{Name: PermUsersSuspend, Group: GroupUsers, Scope: ScopeAny, Parent: PermUsersRead},
	{Name: PermUsersDelete, Group: GroupUsers, Scope: ScopeAny, Parent: PermUsersRead},
	{Name: PermUsersApprove, Group: GroupUsers, Scope: ScopeAny, Parent: PermUsersRead},
	{Name: PermUsersPermissionsWrite, Group: GroupUsers, Scope: ScopeAny, Parent: PermUsersRead},

	{Name: PermRolesAssign, Group: GroupRoles, Scope: ScopeAny},
	{Name: PermRolesPermissionsWrite, Group: GroupRoles, Scope: ScopeSystem},
	{Name: PermRolesWrite, Group: GroupRoles, Scope: ScopeSystem},

	{Name: PermIdentitiesBind, Group: GroupIdentities, Scope: ScopeOwn, UserRole: true},

	{Name: PermRemoteEnable, Group: GroupRemote, Scope: ScopeOwn, UserRole: true},
	{Name: PermRemoteUse, Group: GroupRemote, Scope: ScopeOwn, UserRole: true},
	{Name: PermRemoteConfigure, Group: GroupRemote, Scope: ScopeOwn, Parent: PermRemoteUse},
	{Name: PermRemoteManage, Group: GroupRemote, Scope: ScopeSystem},

	{Name: PermAuditRead, Group: GroupAudit, Scope: ScopeSystem},
	{Name: PermAuditExport, Group: GroupAudit, Scope: ScopeSystem, Parent: PermAuditRead},

	{Name: PermSettingsWrite, Group: GroupSettings, Scope: ScopeSystem},
}

// PermissionDefinitions returns the shipped set, grouped, in the order the
// console lists it.
func PermissionDefinitions() []PermissionDefinition {
	return append([]PermissionDefinition(nil), permissionDefinitions...)
}

// PermissionDefinitionOf finds a definition by name.
func PermissionDefinitionOf(name Permission) (PermissionDefinition, bool) {
	for _, d := range permissionDefinitions {
		if d.Name == name {
			return d, true
		}
	}
	return PermissionDefinition{}, false
}

// PermissionGrant is one grant: Permission given to the thing ProviderKey
// names under Provider.
type PermissionGrant struct {
	Permission  Permission
	Provider    string
	ProviderKey string
}

// BuiltinRoleGrants are the grants the built-in roles hold out of the box:
// admin every definition, user the ones marked for it (AUTH-071, AUTH-074).
// The seed adds the missing ones on a schema upgrade, as ABP's permission data
// seeder does: it never takes a grant away.
func BuiltinRoleGrants() []PermissionGrant {
	var out []PermissionGrant
	for _, d := range permissionDefinitions {
		out = append(out, PermissionGrant{Permission: d.Name, Provider: ProviderRole, ProviderKey: RoleAdmin})
		if d.UserRole {
			out = append(out, PermissionGrant{Permission: d.Name, Provider: ProviderRole, ProviderKey: RoleUser})
		}
	}
	return out
}

// ProviderKeys is a caller's keys, by provider name.
type ProviderKeys map[string][]string

// PermissionValueProvider maps an authenticated principal to its keys under
// one provider.
type PermissionValueProvider interface {
	// Name is the provider name grants are stored under.
	Name() string
	// Keys lists the principal's keys under this provider.
	Keys(ctx context.Context, principalID string) ([]string, error)
	// Principals lists the principals at a status that any of keys covers.
	// The last-administrator guard asks it who still holds a permission.
	Principals(ctx context.Context, keys []string, status Status) ([]string, error)
	// KeyExists reports whether a key names something that exists, so that a
	// grant is never made to a role or account that is not there.
	KeyExists(ctx context.Context, key string) (bool, error)
}

// PermissionGrantStore holds the grants, in the one shape whatever they are
// granted to.
type PermissionGrantStore interface {
	// GrantedTo reads every grant made to any of keys, in one query.
	GrantedTo(ctx context.Context, keys ProviderKeys) ([]PermissionGrant, error)
	// GrantsOf lists the grants under one provider, by key then permission.
	GrantsOf(ctx context.Context, provider string) ([]PermissionGrant, error)
	// HoldersOf lists the grants of one permission.
	HoldersOf(ctx context.Context, perm Permission) ([]PermissionGrant, error)
	// SetGrants grants and revokes permissions for one provider key in one
	// transaction. Granting one held, or revoking one not held, is a no-op.
	SetGrants(ctx context.Context, provider, key string, grant, revoke []Permission) error
}

// Permissions resolves what a principal may do: each provider works out the
// principal's keys, then the grants of all of them are read at once.
type Permissions struct {
	Grants    PermissionGrantStore
	Providers []PermissionValueProvider
}

// The errors SetGrants reports, after ABP's PermissionManager.
var (
	// ErrPermissionDisabled refuses a grant of a disabled permission.
	ErrPermissionDisabled = errors.New("identity: the permission is disabled")
	// ErrProviderNotAllowed refuses a grant through a provider the
	// permission's definition does not list.
	ErrProviderNotAllowed = errors.New("identity: the permission cannot be granted through this provider")
	// ErrUnknownProvider names a provider the server does not have.
	ErrUnknownProvider = errors.New("identity: unknown permission provider")
)

// provider finds a registered provider by name.
func (p *Permissions) provider(name string) PermissionValueProvider {
	for _, prov := range p.Providers {
		if prov.Name() == name {
			return prov
		}
	}
	return nil
}

// HasProvider reports whether a provider is registered.
func (p *Permissions) HasProvider(name string) bool { return p.provider(name) != nil }

// KeyExists reports whether key names something under a registered provider.
func (p *Permissions) KeyExists(ctx context.Context, provider, key string) (bool, error) {
	prov := p.provider(provider)
	if prov == nil {
		return false, ErrUnknownProvider
	}
	return prov.KeyExists(ctx, key)
}

// KeysOf is the principal's keys under every provider.
func (p *Permissions) KeysOf(ctx context.Context, principalID string) (ProviderKeys, error) {
	keys := ProviderKeys{}
	for _, prov := range p.Providers {
		ks, err := prov.Keys(ctx, principalID)
		if err != nil {
			return nil, fmt.Errorf("%s keys: %w", prov.Name(), err)
		}
		if len(ks) > 0 {
			keys[prov.Name()] = ks
		}
	}
	return keys, nil
}

// PermissionsOf is what the principal may do. Every authenticated request
// runs it.
func (p *Permissions) PermissionsOf(ctx context.Context, principalID string) (PermissionSet, error) {
	keys, err := p.KeysOf(ctx, principalID)
	if err != nil {
		return nil, err
	}
	return p.PermissionsOfKeys(ctx, keys)
}

// counts is ABP's PermissionChecker rule for one grant: the permission must be
// defined and enabled, and its definition must allow the grant's provider.
func counts(g PermissionGrant) bool {
	d, ok := PermissionDefinitionOf(g.Permission)
	return ok && d.Enabled() && d.AllowsProvider(g.Provider)
}

// PermissionsOfKeys is what a holder of exactly these keys may do. It lets a
// caller ask "and without this role?" before taking the role away.
func (p *Permissions) PermissionsOfKeys(ctx context.Context, keys ProviderKeys) (PermissionSet, error) {
	set := PermissionSet{}
	if len(keys) == 0 {
		return set, nil
	}
	grants, err := p.Grants.GrantedTo(ctx, keys)
	if err != nil {
		return nil, err
	}
	for _, g := range grants {
		if counts(g) {
			set[g.Permission] = true
		}
	}
	return set, nil
}

// CountPrincipalsWithPermission counts the principals at a status that hold a
// permission through any grant. The last-administrator guard and the seed
// (AUTH-082) ask it whether anybody can still get back in.
//
// It counts permission holders rather than admins because that is the question
// the guard has, and the answer must stay right when a deployment defines a
// third role that also carries the permission (AUTH-072). A principal holding
// the permission through two grants is one person.
func (p *Permissions) CountPrincipalsWithPermission(ctx context.Context, perm Permission, status Status) (int, error) {
	return p.CountPrincipalsWithPermissionExcept(ctx, perm, status, nil)
}

// CountPrincipalsWithPermissionExcept is CountPrincipalsWithPermission as it
// would be without the listed grants: the guard asks it before revoking them.
func (p *Permissions) CountPrincipalsWithPermissionExcept(ctx context.Context, perm Permission, status Status, without []PermissionGrant) (int, error) {
	if d, ok := PermissionDefinitionOf(perm); ok && !d.Enabled() {
		return 0, nil
	}
	grants, err := p.Grants.HoldersOf(ctx, perm)
	if err != nil {
		return 0, err
	}
	dropped := map[PermissionGrant]bool{}
	for _, g := range without {
		dropped[g] = true
	}
	keys := ProviderKeys{}
	for _, g := range grants {
		if dropped[g] || !counts(g) {
			continue
		}
		keys[g.Provider] = append(keys[g.Provider], g.ProviderKey)
	}
	holders := map[string]bool{}
	for _, prov := range p.Providers {
		ks := keys[prov.Name()]
		if len(ks) == 0 {
			continue
		}
		ids, err := prov.Principals(ctx, ks, status)
		if err != nil {
			return 0, fmt.Errorf("%s holders: %w", prov.Name(), err)
		}
		for _, id := range ids {
			holders[id] = true
		}
	}
	return len(holders), nil
}

// GrantChange is one requested change: grant (true) or revoke (false).
type GrantChange struct {
	Permission Permission
	Granted    bool
}

// GrantedBy names one grant through which a permission is held.
type GrantedBy struct {
	Provider    string
	ProviderKey string
}

// GrantInfo is one permission as seen from one provider key, ABP's
// PermissionWithGrantedProviders: whether it is granted, and through which
// grants.
type GrantInfo struct {
	Definition PermissionDefinition
	Granted    bool
	GrantedBy  []GrantedBy
}

// GrantInfoOf lists the enabled definitions the provider may grant, each with
// whether the key holds it and through which grants. For the user provider the
// account's roles count too, as ABP's role management provider reports them
// for a user: the console shows that a permission comes from a role.
func (p *Permissions) GrantInfoOf(ctx context.Context, provider, key string) ([]GrantInfo, error) {
	if p.provider(provider) == nil {
		return nil, ErrUnknownProvider
	}
	keys := ProviderKeys{provider: {key}}
	if provider == ProviderUser {
		all, err := p.KeysOf(ctx, key)
		if err != nil {
			return nil, err
		}
		keys = all
	}
	grants, err := p.Grants.GrantedTo(ctx, keys)
	if err != nil {
		return nil, err
	}
	by := map[Permission][]GrantedBy{}
	for _, g := range grants {
		if counts(g) {
			by[g.Permission] = append(by[g.Permission], GrantedBy{Provider: g.Provider, ProviderKey: g.ProviderKey})
		}
	}
	var out []GrantInfo
	for _, d := range permissionDefinitions {
		if !d.Enabled() || !d.AllowsProvider(provider) {
			continue
		}
		out = append(out, GrantInfo{Definition: d, Granted: len(by[d.Name]) > 0, GrantedBy: by[d.Name]})
	}
	return out, nil
}

// SetGrants is ABP's PermissionManager.SetAsync for one provider key: an
// undefined permission is skipped, a disabled one or one the provider may not
// grant is refused, and only what differs from the stored grants is written.
// It returns the changes it made.
func (p *Permissions) SetGrants(ctx context.Context, provider, key string, changes []GrantChange) ([]GrantChange, error) {
	if p.provider(provider) == nil {
		return nil, ErrUnknownProvider
	}
	wanted := map[Permission]bool{}
	var order []Permission
	for _, c := range changes {
		d, ok := PermissionDefinitionOf(c.Permission)
		if !ok {
			continue
		}
		if !d.Enabled() {
			return nil, fmt.Errorf("%w: %s", ErrPermissionDisabled, c.Permission)
		}
		if !d.AllowsProvider(provider) {
			return nil, fmt.Errorf("%w: %s through %s", ErrProviderNotAllowed, c.Permission, provider)
		}
		if _, seen := wanted[c.Permission]; !seen {
			order = append(order, c.Permission)
		}
		// The last state wins when the same permission is passed twice.
		wanted[c.Permission] = c.Granted
	}
	held, err := p.Grants.GrantedTo(ctx, ProviderKeys{provider: {key}})
	if err != nil {
		return nil, err
	}
	has := map[Permission]bool{}
	for _, g := range held {
		has[g.Permission] = true
	}
	var grant, revoke []Permission
	var applied []GrantChange
	for _, perm := range order {
		if wanted[perm] == has[perm] {
			continue
		}
		if wanted[perm] {
			grant = append(grant, perm)
		} else {
			revoke = append(revoke, perm)
		}
		applied = append(applied, GrantChange{Permission: perm, Granted: wanted[perm]})
	}
	if len(applied) == 0 {
		return nil, nil
	}
	if err := p.Grants.SetGrants(ctx, provider, key, grant, revoke); err != nil {
		return nil, err
	}
	return applied, nil
}

// RolePermissionProvider is the role provider: a principal's keys are the
// roles it holds. Who holds which role is identity's record (principal_role);
// this is the one place the permission side reads it.
type RolePermissionProvider struct {
	Roles RoleStore
}

// Name is ProviderRole.
func (RolePermissionProvider) Name() string { return ProviderRole }

// Keys lists the roles the principal holds.
func (r RolePermissionProvider) Keys(ctx context.Context, principalID string) ([]string, error) {
	return r.Roles.RolesOf(ctx, principalID)
}

// Principals lists the principals at a status that hold any of the roles.
func (r RolePermissionProvider) Principals(ctx context.Context, roles []string, status Status) ([]string, error) {
	return r.Roles.PrincipalsHolding(ctx, roles, status)
}

// KeyExists reports whether a role of that name is defined.
func (r RolePermissionProvider) KeyExists(ctx context.Context, role string) (bool, error) {
	roles, err := r.Roles.Roles(ctx)
	if err != nil {
		return false, err
	}
	for _, x := range roles {
		if x.Name == role {
			return true, nil
		}
	}
	return false, nil
}

// PrincipalLookup answers the user provider's questions about principals.
type PrincipalLookup interface {
	// PrincipalsAt lists those of the IDs whose principal is at a status.
	PrincipalsAt(ctx context.Context, ids []string, status Status) ([]string, error)
	// PrincipalExists reports whether a principal exists, whatever its status.
	PrincipalExists(ctx context.Context, id string) (bool, error)
}

// UserPermissionProvider is the user provider: a principal's one key is its
// own ID (ABP's UserPermissionValueProvider).
type UserPermissionProvider struct {
	Lookup PrincipalLookup
}

// Name is ProviderUser.
func (UserPermissionProvider) Name() string { return ProviderUser }

// Keys is the principal's own ID.
func (UserPermissionProvider) Keys(_ context.Context, principalID string) ([]string, error) {
	if principalID == "" {
		return nil, nil
	}
	return []string{principalID}, nil
}

// Principals lists those of the IDs at a status.
func (u UserPermissionProvider) Principals(ctx context.Context, ids []string, status Status) ([]string, error) {
	return u.Lookup.PrincipalsAt(ctx, ids, status)
}

// KeyExists reports whether the principal exists.
func (u UserPermissionProvider) KeyExists(ctx context.Context, id string) (bool, error) {
	return u.Lookup.PrincipalExists(ctx, id)
}
