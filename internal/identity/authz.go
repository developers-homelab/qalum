package identity

import (
	"context"
	"errors"
	"sort"
	"strings"
)

// authz.go carries the authorisation model of AUTH-070..AUTH-074: users hold
// roles, permissions are granted to roles (permission.go), and code checks
// permissions.
//
// The rule that shapes everything here is AUTH-072 -- no call site may ask
// "is this an admin". A role check spreads a policy decision across every
// handler that makes one, so adding a third role means finding and editing all
// of them. A permission check keeps the policy in one table.

// Permission names a single thing a caller may do. The naming is `資源:動作`
// after Grafana's RBAC (AUTH-073); the `.any` suffix marks the version of an
// operation that reaches other people's rows, so a bare name is always the
// narrower of the pair.
type Permission string

// The shipped permission set (AUTH-074). Each one is defined, with its group
// and scope, in permissionDefinitions (permission.go).
const (
	PermDeviceKeysRead   Permission = "devicekeys:read"
	PermDeviceKeysRevoke Permission = "devicekeys:revoke"
	// PermDeviceKeysCreate brings a device key into being for this account:
	// approving a `qalum login` (AUTH-023) or pasting a public key in
	// (AUTH-014). It is the device-key counterpart of apikeys:create.
	PermDeviceKeysCreate Permission = "devicekeys:create"
	PermAPIKeysCreate    Permission = "apikeys:create"
	PermAPIKeysRead      Permission = "apikeys:read"
	PermAPIKeysRevoke    Permission = "apikeys:revoke"
	PermTunnelsRead      Permission = "tunnels:read"
	PermTunnelsClose     Permission = "tunnels:close"
	PermIdentitiesBind   Permission = "identities:bind"
	// PermDeviceKeysSettings changes how this account approves device keys:
	// whether it asks for a confirmation code (AUTH-026).
	PermDeviceKeysSettings Permission = "devicekeys:settings"

	PermDeviceKeysReadAny   Permission = "devicekeys:read.any"
	PermDeviceKeysRevokeAny Permission = "devicekeys:revoke.any"
	PermAPIKeysReadAny      Permission = "apikeys:read.any"
	PermAPIKeysRevokeAny    Permission = "apikeys:revoke.any"
	PermTunnelsReadAny      Permission = "tunnels:read.any"
	PermTunnelsCloseAny     Permission = "tunnels:close.any"

	PermUsersCreate  Permission = "users:create"
	PermUsersRead    Permission = "users:read"
	PermUsersWrite   Permission = "users:write"
	PermUsersSuspend Permission = "users:suspend"
	PermUsersDelete  Permission = "users:delete"
	PermUsersApprove Permission = "users:approve"
	PermRolesAssign  Permission = "roles:assign"
	// PermRolesWrite creates, changes and deletes custom roles. A built-in
	// role cannot be changed or deleted.
	PermRolesWrite Permission = "roles:write"
	// PermRolesPermissionsWrite reads and changes the permissions granted to
	// a role (ABP's AbpIdentity.Roles.ManagePermissions).
	PermRolesPermissionsWrite Permission = "roles.permissions:write"
	// PermUsersPermissionsWrite reads and changes the permissions granted
	// straight to an account (ABP's AbpIdentity.Users.ManagePermissions).
	PermUsersPermissionsWrite Permission = "users.permissions:write"
	PermAuditRead             Permission = "audit:read"
	PermAuditExport           Permission = "audit:export"
	PermSettingsWrite         Permission = "settings:write"

	// PermRemoteEnable lets one's own machines pair for Qalum Remote and
	// hold a Remote channel open (RM-003). The channel re-checks it on every
	// ping and operation. It is not enough on its own: the account's
	// effective Remote setting has to allow it too (RM-001).
	PermRemoteEnable Permission = "remote:enable"
	// PermRemoteUse operates one's own paired devices from the console:
	// opening and closing their connections and reading the results (RM-003).
	// The device's channel still needs remote:enable and the Remote setting.
	PermRemoteUse Permission = "remote:use"
	// PermRemoteConfigure adds, changes and removes connections of the user
	// config on one's own paired devices from the console (RM-080). The
	// device must allow it too (its manage_connections switch), and the
	// operation is re-checked as an open is. The user role does not hold it.
	PermRemoteConfigure Permission = "remote:configure"
	// PermRemoteManage changes the Remote system default and per-account
	// settings, and lists and deletes every paired device (RM-003). It is not
	// the `.any` form of remote:use: v1 lets nobody operate another person's
	// device.
	PermRemoteManage Permission = "remote:manage"
)

// The shipped roles (AUTH-071).
const (
	RoleAdmin = "admin"
	RoleUser  = "user"
)

// Any returns the `.any` counterpart of a permission -- the one that reaches
// rows belonging to somebody else. It returns the permission unchanged if it
// already is the wider form.
func (p Permission) Any() Permission {
	if strings.HasSuffix(string(p), ".any") {
		return p
	}
	return p + ".any"
}

// Role is a named role. What it may do is the permissions granted to it under
// the role provider (permission.go), not a field of its own.
type Role struct {
	Name        string
	Description string
	Builtin     bool
}

// PermissionSet is what one principal may do, resolved from its grants.
type PermissionSet map[Permission]bool

// Has reports whether the set carries a permission outright.
func (s PermissionSet) Has(p Permission) bool { return s[p] }

// Allows answers the question a handler actually has: may this caller do
// `perm` to the rows owned by `ownerID`?
//
// Acting on your own rows needs the bare permission; acting on somebody
// else's needs the `.any` form (AUTH-073). Holding `.any` is also sufficient
// for your own rows, so an administrator never has to be granted both.
func (s PermissionSet) Allows(perm Permission, actorID, ownerID string) bool {
	if actorID != "" && actorID == ownerID {
		return s[perm] || s[perm.Any()]
	}
	return s[perm.Any()]
}

// Sorted returns the permissions in a stable order, for responses and logs.
func (s PermissionSet) Sorted() []Permission {
	out := make([]Permission, 0, len(s))
	for p := range s {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// RoleStore persists who holds which role. What a role permits is not its
// concern: that is the grants under the role provider (permission.go).
type RoleStore interface {
	// RolesOf lists the roles granted to a principal.
	RolesOf(ctx context.Context, principalID string) ([]string, error)
	// GrantRole is idempotent: granting a role already held is not an error.
	// It is an explicit grant: if the role is held only because an OIDC claim
	// granted it, the grant becomes this one's and stops following the claim.
	GrantRole(ctx context.Context, principalID, role, grantedBy string) error
	// GrantRoleFromClaim grants a role on the strength of an OIDC claim. It
	// never overwrites a grant already held, whatever its source, and reports
	// whether it changed anything.
	GrantRoleFromClaim(ctx context.Context, principalID, role string) (changed bool, err error)
	// RevokeRoleFromClaim withdraws a role only if a claim granted it. A grant
	// made by an administrator or the seed is left alone.
	RevokeRoleFromClaim(ctx context.Context, principalID, role string) (changed bool, err error)
	// RevokeRole removes a grant. Removing one not held is not an error.
	RevokeRole(ctx context.Context, principalID, role string) error
	// Roles lists the defined roles.
	Roles(ctx context.Context) ([]Role, error)
	// PrincipalsHolding lists the principals at a status that hold any of the
	// roles. The role provider answers the last-administrator guard with it.
	PrincipalsHolding(ctx context.Context, roles []string, status Status) ([]string, error)
	// HolderCounts is how many principals hold each role, whatever their
	// status. A role nobody holds is absent.
	HolderCounts(ctx context.Context) (map[string]int, error)
	// CreateRole adds a custom role. A name already taken, ignoring case, is
	// ErrAlreadyExists.
	CreateRole(ctx context.Context, name, description string) error
	// UpdateRole renames a custom role and sets its description. A rename
	// carries the role's holders and grants over to the new name. A built-in
	// role is ErrBuiltinRole, an unknown one ErrNotFound, and a new name
	// another role holds, ignoring case, ErrAlreadyExists.
	UpdateRole(ctx context.Context, name, newName, description string) error
	// DeleteRole deletes a custom role together with who held it and what was
	// granted to it. A built-in role is ErrBuiltinRole, an unknown one
	// ErrNotFound.
	DeleteRole(ctx context.Context, name string) error
}

// ErrBuiltinRole refuses to change or delete a role the server ships.
var ErrBuiltinRole = errors.New("identity: a built-in role cannot be changed or deleted")
