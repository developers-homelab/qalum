package console

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/developers-homelab/qalum/internal/identity"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
)

// roles.go serves the two administrative screens the new design adds: the
// queue of accounts waiting for approval (AUTH-054) and role assignment
// (AUTH-070).
//
// Both are behind permissions, not role names (AUTH-072): whoever holds
// `users:approve` clears the queue and whoever holds `roles:assign` grants
// roles, whatever their own role happens to be called.

// --- the approval queue (AUTH-054) ---

type pendingUserView struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email,omitempty"`
	CreatedAt   string `json:"created_at"`
	// Identities names where the sign-in came from, which is the whole basis
	// on which an administrator decides. A queue row without it would be a
	// name and a timestamp and nothing to judge.
	Identities []identityView `json:"identities"`
}

func (h *Handler) handlePendingUsers(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Directory == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	// Paged in the database like the user list it is part of (CN-042), and
	// oldest first: a queue is worked from the front. Registration through a
	// provider can fill it without any administrator doing anything, which is
	// why it is not read whole.
	page, err := h.Directory.ListPrincipals(r.Context(), identity.PrincipalFilter{
		Status: identity.StatusPendingApproval, OldestFirst: true,
		Cursor: req.cursor, Limit: req.limit,
	})
	if err != nil {
		if errors.Is(err, identity.ErrInvalidCursor) {
			badCursor(w, r)
			return
		}
		h.internal(w, r, "list pending users", err)
		return
	}
	total, err := h.Directory.CountPrincipalsByStatus(r.Context(), identity.StatusPendingApproval)
	if err != nil {
		h.internal(w, r, "count pending users", err)
		return
	}
	provider := h.providerNamer(r.Context())
	out := make([]pendingUserView, 0, len(page.Principals))
	for _, p := range page.Principals {
		v := pendingUserView{
			ID: p.ID, DisplayName: p.DisplayName,
			CreatedAt:  p.CreatedAt.UTC().Format(time.RFC3339),
			Identities: []identityView{},
		}
		// ID-011: an address the provider did not verify grants nothing and is
		// not displayed as if it did.
		if p.EmailVerified {
			v.Email = p.Email
		}
		if h.Identities != nil {
			bound, err := h.Identities.IdentitiesByPrincipal(r.Context(), p.ID)
			if err != nil {
				h.internal(w, r, "list pending user identities", err)
				return
			}
			for _, e := range bound {
				v.Identities = append(v.Identities, identityView{
					ID: e.ID, Issuer: e.Issuer, Provider: provider(e.Issuer), Subject: e.Subject,
					CreatedAt: e.CreatedAt.UTC().Format(time.RFC3339),
				})
			}
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"pending": out, "total": total, "next_cursor": page.NextCursor})
}

func (h *Handler) handleApproveUser(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Users == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	p, err := h.Users.Approve(r.Context(), r.PathValue("id"))
	if err != nil {
		h.approvalError(w, r, "approve user", err)
		return
	}
	h.auditAction(r.Context(), actor, p, auditUserApproved, nil)
	writeJSON(w, http.StatusOK, map[string]interface{}{"principal": h.viewWithRoles(r.Context(), p)})
}

func (h *Handler) handleRejectUser(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Users == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	// Read the row first: after the rejection there is nothing left to name in
	// the audit event, and "who was turned away" is the point of recording it.
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if err := h.Users.Reject(r.Context(), p.ID); err != nil {
		h.approvalError(w, r, "reject user", err)
		return
	}
	h.auditAction(r.Context(), actor, p, auditUserRejected, map[string]interface{}{
		"display_name": p.DisplayName,
	})
	writeJSON(w, http.StatusOK, map[string]interface{}{"rejected": p.ID})
}

func (h *Handler) approvalError(w http.ResponseWriter, r *http.Request, what string, err error) {
	if errors.Is(err, identity.ErrNotFound) {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such user")
		return
	}
	// "That account is not awaiting approval" is a conflict the caller can
	// see and act on -- most likely somebody else cleared the queue first --
	// not a server fault.
	srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
}

// --- roles (AUTH-070, AUTH-072) ---

type roleView struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Builtin     bool     `json:"builtin"`
	Permissions []string `json:"permissions"`
	// UserCount is how many accounts hold the role, whatever their status.
	UserCount int `json:"user_count"`
}

func (h *Handler) handleListRoles(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Roles == nil || h.Permissions == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	all, err := h.Roles.Roles(r.Context())
	if err != nil {
		h.internal(w, r, "list roles", err)
		return
	}
	// What each role may do is its grants under the role provider.
	grants, err := h.Permissions.Grants.GrantsOf(r.Context(), identity.ProviderRole)
	if err != nil {
		h.internal(w, r, "list role grants", err)
		return
	}
	granted := map[string][]string{}
	for _, g := range grants {
		granted[g.ProviderKey] = append(granted[g.ProviderKey], string(g.Permission))
	}
	holders, err := h.Roles.HolderCounts(r.Context())
	if err != nil {
		h.internal(w, r, "count role holders", err)
		return
	}
	roles, next, err := pageOf(all, func(role identity.Role) sortKey {
		return sortKey{at: role.Name, id: role.Name}
	}, false, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	out := make([]roleView, 0, len(roles))
	for _, role := range roles {
		perms := granted[role.Name]
		if perms == nil {
			perms = []string{}
		}
		out = append(out, roleView{
			Name: role.Name, Description: role.Description,
			Builtin: role.Builtin, Permissions: perms, UserCount: holders[role.Name],
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"roles": out, "next_cursor": next})
}

// --- custom roles (roles:write) ---

// Role names and descriptions follow the display name's rule (CN-025): trimmed,
// not blank, bounded.
const (
	maxRoleName        = 64
	maxRoleDescription = 256
)

type roleWriteRequest struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
}

func normaliseRoleName(raw string) (string, string) {
	name := strings.TrimSpace(raw)
	switch {
	case name == "":
		return "", "name must not be empty"
	case utf8.RuneCountInString(name) > maxRoleName:
		return "", "name must be at most " + strconv.Itoa(maxRoleName) + " characters"
	}
	return name, ""
}

func normaliseRoleDescription(raw string) (string, string) {
	d := strings.TrimSpace(raw)
	if utf8.RuneCountInString(d) > maxRoleDescription {
		return "", "description must be at most " + strconv.Itoa(maxRoleDescription) + " characters"
	}
	return d, ""
}

// writeRole answers with one role as the role list shows it.
func (h *Handler) writeRole(w http.ResponseWriter, r *http.Request, status int, name string) {
	all, err := h.Roles.Roles(r.Context())
	if err != nil {
		h.internal(w, r, "read role", err)
		return
	}
	holders, err := h.Roles.HolderCounts(r.Context())
	if err != nil {
		h.internal(w, r, "count role holders", err)
		return
	}
	perms := []string{}
	if h.Permissions != nil {
		grants, err := h.Permissions.Grants.GrantsOf(r.Context(), identity.ProviderRole)
		if err != nil {
			h.internal(w, r, "list role grants", err)
			return
		}
		for _, g := range grants {
			if g.ProviderKey == name {
				perms = append(perms, string(g.Permission))
			}
		}
	}
	for _, role := range all {
		if role.Name == name {
			writeJSON(w, status, map[string]interface{}{"role": roleView{
				Name: role.Name, Description: role.Description, Builtin: role.Builtin,
				Permissions: perms, UserCount: holders[role.Name],
			}})
			return
		}
	}
	srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no role named "+name)
}

// roleWriteError maps the role store's refusals onto answers the console can
// show as they are.
func (h *Handler) roleWriteError(w http.ResponseWriter, r *http.Request, what, name string, err error) {
	switch {
	case errors.Is(err, identity.ErrNotFound):
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no role named "+name)
	case errors.Is(err, identity.ErrBuiltinRole):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"the built-in role "+name+" cannot be changed or deleted")
	case errors.Is(err, identity.ErrAlreadyExists):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"a role named "+name+" already exists")
	default:
		h.internal(w, r, what, err)
	}
}

// handleCreateRole adds a custom role. It starts with no permissions and no
// holders: both are given the way any role's are (AUTH-075, AUTH-070).
func (h *Handler) handleCreateRole(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Roles == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	var req roleWriteRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Name == nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "name is required")
		return
	}
	name, problem := normaliseRoleName(*req.Name)
	if problem != "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, problem)
		return
	}
	description := ""
	if req.Description != nil {
		if description, problem = normaliseRoleDescription(*req.Description); problem != "" {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, problem)
			return
		}
	}
	if err := h.Roles.CreateRole(r.Context(), name, description); err != nil {
		h.roleWriteError(w, r, "create role", name, err)
		return
	}
	h.auditAction(r.Context(), actor, nil, auditRoleCreated, map[string]interface{}{
		"role": name, "description": description,
	})
	h.writeRole(w, r, http.StatusCreated, name)
}

// handleUpdateRole renames a custom role and/or changes its description. A
// field left out keeps its value. A built-in role is refused.
func (h *Handler) handleUpdateRole(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Roles == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	current := r.PathValue("role")
	var req roleWriteRequest
	if !decodeBody(w, r, &req) {
		return
	}
	all, err := h.Roles.Roles(r.Context())
	if err != nil {
		h.internal(w, r, "read role", err)
		return
	}
	var existing *identity.Role
	for i := range all {
		if all[i].Name == current {
			existing = &all[i]
		}
	}
	if existing == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no role named "+current)
		return
	}
	name, description := existing.Name, existing.Description
	var problem string
	if req.Name != nil {
		if name, problem = normaliseRoleName(*req.Name); problem != "" {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, problem)
			return
		}
	}
	if req.Description != nil {
		if description, problem = normaliseRoleDescription(*req.Description); problem != "" {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, problem)
			return
		}
	}
	if err := h.Roles.UpdateRole(r.Context(), current, name, description); err != nil {
		shown := current
		if errors.Is(err, identity.ErrAlreadyExists) {
			shown = name
		}
		h.roleWriteError(w, r, "update role", shown, err)
		return
	}
	detail := map[string]interface{}{"role": current, "description": description}
	if name != current {
		detail["new_name"] = name
	}
	h.auditAction(r.Context(), actor, nil, auditRoleUpdated, detail)
	h.writeRole(w, r, http.StatusOK, name)
}

// handleDeleteRole deletes a custom role with its holders and grants. Deleting
// the role that is the last active holder's only way to roles:assign or
// roles.permissions:write is refused, as revoking that grant is (CN-024).
func (h *Handler) handleDeleteRole(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Roles == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	name := r.PathValue("role")
	if h.Permissions != nil {
		for _, guarded := range guardedPermissions {
			grant := identity.PermissionGrant{Permission: guarded, Provider: identity.ProviderRole, ProviderKey: name}
			before, err := h.Permissions.CountPrincipalsWithPermission(r.Context(), guarded, identity.StatusActive)
			if err != nil {
				h.internal(w, r, "count holders", err)
				return
			}
			after, err := h.Permissions.CountPrincipalsWithPermissionExcept(r.Context(), guarded, identity.StatusActive, []identity.PermissionGrant{grant})
			if err != nil {
				h.internal(w, r, "count holders", err)
				return
			}
			if before > 0 && after == 0 {
				srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
					"refusing to delete role "+name+": no other active account would hold "+string(guarded)+
						", and nobody could undo this")
				return
			}
		}
	}
	if err := h.Roles.DeleteRole(r.Context(), name); err != nil {
		h.roleWriteError(w, r, "delete role", name, err)
		return
	}
	h.auditAction(r.Context(), actor, nil, auditRoleDeleted, map[string]interface{}{"role": name})
	writeJSON(w, http.StatusOK, map[string]interface{}{"deleted": name})
}

// permissionView is one permission definition (AUTH-074) as the console
// shows it: its group and whose resources it reaches. What it is called and
// what it does in words is the console's text, in the reader's language.
type permissionView struct {
	Name  string `json:"name"`
	Group string `json:"group"`
	Scope string `json:"scope"`
	// Parent is the permission this one sits under, "" for none.
	Parent string `json:"parent"`
	// AllowedProviders lists the grant providers it may be granted through;
	// empty means all of them.
	AllowedProviders []string `json:"allowed_providers"`
	Enabled          bool     `json:"enabled"`
}

func permissionViewOf(d identity.PermissionDefinition) permissionView {
	providers := d.Providers
	if providers == nil {
		providers = []string{}
	}
	return permissionView{
		Name: string(d.Name), Group: d.Group, Scope: string(d.Scope),
		Parent: string(d.Parent), AllowedProviders: providers, Enabled: d.Enabled(),
	}
}

// handleListPermissions lists the permission definitions in their order:
// grouped, each group's in the order the console shows them. They are defined
// in code and read-only.
func (h *Handler) handleListPermissions(w http.ResponseWriter, r *http.Request, _ *Actor) {
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	defs := identity.PermissionDefinitions()
	order := make(map[identity.Permission]int, len(defs))
	for i, d := range defs {
		order[d.Name] = i
	}
	page, next, err := pageOf(defs, func(d identity.PermissionDefinition) sortKey {
		return sortKey{at: fmt.Sprintf("%06d", order[d.Name]), id: string(d.Name)}
	}, false, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	out := make([]permissionView, 0, len(page))
	for _, d := range page {
		out = append(out, permissionViewOf(d))
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"permissions": out, "next_cursor": next})
}

type grantRoleRequest struct {
	Role string `json:"role"`
}

func (h *Handler) handleGrantRole(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Roles == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	var req grantRoleRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Role == "" {
		badParam(w, r, "role", "missing")
		return
	}
	if err := h.Roles.GrantRole(r.Context(), p.ID, req.Role, actor.Principal.ID); err != nil {
		if errors.Is(err, identity.ErrNotFound) {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
				"no role named "+req.Role)
			return
		}
		h.internal(w, r, "grant role", err)
		return
	}
	h.auditAction(r.Context(), actor, p, auditRoleGranted, map[string]interface{}{"role": req.Role})
	h.writeRoles(w, r, p)
}

func (h *Handler) handleRevokeRole(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Roles == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	role := r.PathValue("role")
	// CN-024 through the permission lens: taking this role away must not leave
	// the deployment with nobody who can grant roles. guardLastAdmin asks
	// exactly that question, and it asks it before the change lands.
	if h.wouldLoseLastAdmin(r.Context(), p.ID, role) {
		if !h.guardLastAdmin(w, r, p, "remove the "+role+" role from") {
			return
		}
	}
	if err := h.Roles.RevokeRole(r.Context(), p.ID, role); err != nil {
		h.internal(w, r, "revoke role", err)
		return
	}
	h.auditAction(r.Context(), actor, p, auditRoleRevoked, map[string]interface{}{"role": role})
	h.writeRoles(w, r, p)
}

// wouldLoseLastAdmin reports whether removing one role would take
// `roles:assign` away from this principal. Only then is the last-administrator
// question worth asking; a role that does not carry it cannot lock anyone out,
// and neither does one whose permission the principal also holds some other
// way.
func (h *Handler) wouldLoseLastAdmin(ctx context.Context, principalID, role string) bool {
	if h.Permissions == nil {
		return false
	}
	keys, err := h.Permissions.KeysOf(ctx, principalID)
	if err != nil {
		// Ask the question rather than skip it: the guard fails closed, and
		// an unnecessary check costs a query.
		return true
	}
	before, err := h.Permissions.PermissionsOfKeys(ctx, keys)
	if err != nil {
		return true
	}
	if !before.Has(identity.PermRolesAssign) {
		return false
	}
	var rest []string
	for _, held := range keys[identity.ProviderRole] {
		if held != role {
			rest = append(rest, held)
		}
	}
	without := identity.ProviderKeys{}
	for provider, ks := range keys {
		without[provider] = ks
	}
	without[identity.ProviderRole] = rest
	after, err := h.Permissions.PermissionsOfKeys(ctx, without)
	if err != nil {
		return true
	}
	return !after.Has(identity.PermRolesAssign)
}

func (h *Handler) writeRoles(w http.ResponseWriter, r *http.Request, p *identity.Principal) {
	roles, err := h.Roles.RolesOf(r.Context(), p.ID)
	if err != nil {
		h.internal(w, r, "read roles", err)
		return
	}
	if roles == nil {
		roles = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"principal": viewOf(p),
		"roles":     roles,
	})
}

// --- permission grants (AUTH-070, after ABP's PermissionAppService) ---

// grantPolicy is the permission that opens the grants of one provider, ABP's
// ProviderPolicies: role grants need roles.permissions:write, an account's own
// grants users.permissions:write.
var grantPolicy = map[string]identity.Permission{
	identity.ProviderRole: identity.PermRolesPermissionsWrite,
	identity.ProviderUser: identity.PermUsersPermissionsWrite,
}

// grantedByView names one grant a permission is held through.
type grantedByView struct {
	Provider string `json:"provider"`
	Key      string `json:"key"`
}

// grantInfoView is one permission as seen from one provider key.
type grantInfoView struct {
	permissionView
	Granted   bool            `json:"granted"`
	GrantedBy []grantedByView `json:"granted_by"`
	// Editable is false for a permission the caller does not hold: nobody
	// hands out what they do not have themselves.
	Editable bool `json:"editable"`
}

// grantTarget reads ?provider= and ?key=, checks the caller may manage that
// provider's grants and that the key names something that exists.
func (h *Handler) grantTarget(w http.ResponseWriter, r *http.Request, actor *Actor) (provider, key string, ok bool) {
	if h.Permissions == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return "", "", false
	}
	provider = r.URL.Query().Get("provider")
	key = r.URL.Query().Get("key")
	policy, known := grantPolicy[provider]
	if !known || !h.Permissions.HasProvider(provider) {
		badParam(w, r, "provider", "unknown")
		return "", "", false
	}
	if key == "" {
		badParam(w, r, "key", "missing")
		return "", "", false
	}
	if !actor.Can(policy) {
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
			"this endpoint requires the "+string(policy)+" permission")
		return "", "", false
	}
	exists, err := h.Permissions.KeyExists(r.Context(), provider, key)
	if err != nil {
		h.internal(w, r, "find grant key", err)
		return "", "", false
	}
	if !exists {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no "+provider+" named "+key)
		return "", "", false
	}
	return provider, key, true
}

// handleGrants serves GET (list) and PUT (change) on one provider key.
func (h *Handler) handleGrants(w http.ResponseWriter, r *http.Request, actor *Actor) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		provider, key, ok := h.grantTarget(w, r, actor)
		if !ok {
			return
		}
		h.writeGrants(w, r, actor, provider, key)
	case http.MethodPut:
		h.handleSetGrants(w, r, actor)
	default:
		w.Header().Set("Allow", "GET, HEAD, PUT")
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest, "")
	}
}

func (h *Handler) writeGrants(w http.ResponseWriter, r *http.Request, actor *Actor, provider, key string) {
	infos, err := h.Permissions.GrantInfoOf(r.Context(), provider, key)
	if err != nil {
		h.internal(w, r, "read grants", err)
		return
	}
	out := make([]grantInfoView, 0, len(infos))
	for _, info := range infos {
		by := make([]grantedByView, 0, len(info.GrantedBy))
		for _, g := range info.GrantedBy {
			by = append(by, grantedByView{Provider: g.Provider, Key: g.ProviderKey})
		}
		out = append(out, grantInfoView{
			permissionView: permissionViewOf(info.Definition),
			Granted:        info.Granted,
			GrantedBy:      by,
			Editable:       actor.Can(info.Definition.Name),
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"provider": provider, "key": key, "permissions": out})
}

type grantChangeRequest struct {
	Name    string `json:"name"`
	Granted bool   `json:"granted"`
}

type setGrantsRequest struct {
	Permissions []grantChangeRequest `json:"permissions"`
}

// guardedPermissions are the two a deployment cannot lose its last holder of
// (CN-024): without roles:assign nobody can hand out a role, and without
// roles.permissions:write nobody can put a permission back on one.
var guardedPermissions = []identity.Permission{identity.PermRolesAssign, identity.PermRolesPermissionsWrite}

// handleSetGrants changes the listed permissions only, as ABP's update does.
// A permission the caller does not hold is left out, a disabled one or one
// the provider may not grant is refused, and taking the last active holder's
// roles:assign or roles.permissions:write away is refused (CN-024).
func (h *Handler) handleSetGrants(w http.ResponseWriter, r *http.Request, actor *Actor) {
	provider, key, ok := h.grantTarget(w, r, actor)
	if !ok {
		return
	}
	var req setGrantsRequest
	if !decodeBody(w, r, &req) {
		return
	}
	var changes []identity.GrantChange
	for _, c := range req.Permissions {
		perm := identity.Permission(c.Name)
		if !actor.Can(perm) {
			continue
		}
		changes = append(changes, identity.GrantChange{Permission: perm, Granted: c.Granted})
	}
	for _, guarded := range guardedPermissions {
		for _, c := range changes {
			if c.Permission != guarded || c.Granted {
				continue
			}
			grant := identity.PermissionGrant{Permission: guarded, Provider: provider, ProviderKey: key}
			before, err := h.Permissions.CountPrincipalsWithPermission(r.Context(), guarded, identity.StatusActive)
			if err != nil {
				h.internal(w, r, "count holders", err)
				return
			}
			after, err := h.Permissions.CountPrincipalsWithPermissionExcept(r.Context(), guarded, identity.StatusActive, []identity.PermissionGrant{grant})
			if err != nil {
				h.internal(w, r, "count holders", err)
				return
			}
			if before > 0 && after == 0 {
				srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
					"refusing to revoke "+string(guarded)+" from "+provider+" "+key+
						": no other active account would hold it, and nobody could undo this")
				return
			}
		}
	}
	applied, err := h.Permissions.SetGrants(r.Context(), provider, key, changes)
	if err != nil {
		switch {
		case errors.Is(err, identity.ErrPermissionDisabled), errors.Is(err, identity.ErrProviderNotAllowed):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		default:
			h.internal(w, r, "set grants", err)
		}
		return
	}
	var affected *identity.Principal
	if provider == identity.ProviderUser && h.Sessions != nil {
		affected, _ = h.Sessions.principals.PrincipalByID(r.Context(), key)
	}
	for _, c := range applied {
		event := auditPermissionRevoked
		if c.Granted {
			event = auditPermissionGranted
		}
		h.auditAction(r.Context(), actor, affected, event, map[string]interface{}{
			"permission": string(c.Permission), "provider": provider, "provider_key": key,
		})
	}
	h.writeGrants(w, r, actor, provider, key)
}
