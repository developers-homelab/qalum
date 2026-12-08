package console

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
)

const (
	maxUserQuery       = 128
	maxRoleName        = 64
	maxRoleDescription = 256
)

// --- Users ---

func (h *Handler) handleListUsers(w http.ResponseWriter, r *http.Request, _ *Actor) {
	if !onlyKnownParams(w, r, "status", "role", "q", "cursor", "limit") {
		return
	}
	var statusFilter accesscontracts.AccountStatus
	switch s := r.URL.Query().Get("status"); s {
	case "":
	case string(accesscontracts.StatusActive), string(accesscontracts.StatusSuspended), string(accesscontracts.StatusPendingApproval):
		statusFilter = accesscontracts.AccountStatus(s)
	default:
		badParam(w, r, "status", "expected active, suspended or pending_approval")
		return
	}
	roleFilter := strings.TrimSpace(r.URL.Query().Get("role"))
	if roleFilter != "" {
		canonical, ok := h.resolveRoleName(r.Context(), roleFilter)
		if !ok {
			badParam(w, r, "role", "no role named "+roleFilter)
			return
		}
		roleFilter = canonical
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(query) > maxUserQuery {
		badParam(w, r, "q", fmt.Sprintf("at most %d bytes", maxUserQuery))
		return
	}
	limit, ok := pageLimit(w, r)
	if !ok {
		return
	}
	if limit == 0 {
		limit = defaultPageSize
	}
	if limit > maxPageSize {
		limit = maxPageSize
	}

	all, err := h.Access.ListAccounts(r.Context(), statusFilter)
	if err != nil {
		h.internal(w, r, "list users", err)
		return
	}
	filtered := make([]accesscontracts.Account, 0, len(all))
	qLower := strings.ToLower(query)
	for _, acc := range all {
		if roleFilter != "" && !containsStringFold(acc.Roles, roleFilter) {
			continue
		}
		if qLower != "" {
			if !strings.Contains(strings.ToLower(acc.Username), qLower) &&
				!strings.Contains(strings.ToLower(acc.DisplayName), qLower) &&
				!strings.Contains(strings.ToLower(acc.Email), qLower) &&
				!strings.Contains(strings.ToLower(acc.ID), qLower) {
				continue
			}
		}
		filtered = append(filtered, acc)
	}
	page, next, err := pageOf(filtered, func(a accesscontracts.Account) sortKey {
		return sortKey{at: stampKey(a.CreatedAt), id: a.ID}
	}, true, pageRequest{cursor: r.URL.Query().Get("cursor"), limit: limit})
	if err != nil {
		badCursor(w, r)
		return
	}
	users := make([]principalView, 0, len(page))
	for _, acc := range page {
		users = append(users, h.viewOfAccount(r.Context(), acc, true))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"users":       users,
		"next_cursor": next,
	})
}

type userDetailView struct {
	Principal       principalView `json:"principal"`
	Devices         int           `json:"devices"`
	RevokedDevices  int           `json:"revoked_devices"`
	APIKeys         int           `json:"api_keys"`
	RevokedAPIKeys  int           `json:"revoked_api_keys"`
	LiveConnections int           `json:"live_connections"`
	Sessions        int           `json:"sessions"`
}

func (h *Handler) handleShowUser(w http.ResponseWriter, r *http.Request, actor *Actor) {
	acc, ok := h.requireAccount(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	h.auditForeignRead(r.Context(), actor, acc.ID, "user_detail")
	detail := userDetailView{
		Principal: h.viewOfAccount(r.Context(), acc, true),
	}
	if h.Live != nil {
		detail.LiveConnections = h.Live.CountByPrincipal(acc.ID)
	}
	if d, rd, a, ra, err := h.Access.AccountCredentialCounts(r.Context(), actor.Account.ID, acc.ID); err == nil {
		detail.Devices = d
		detail.RevokedDevices = rd
		detail.APIKeys = a
		detail.RevokedAPIKeys = ra
	}
	if h.Telemetry != nil {
		if n, err := h.Telemetry.CountSessionsByPrincipal(r.Context(), acc.ID); err == nil {
			detail.Sessions = n
		}
	}
	writeJSON(w, http.StatusOK, detail)
}

type createUserRequest struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name"`
	IsAdmin     bool   `json:"is_admin"`
}

func (h *Handler) handleCreateUser(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if !h.Access.LocalAccountsEnabled() {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"local accounts are disabled on this deployment")
		return
	}
	var req createUserRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Username) == "" || req.Password == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "username and password are required")
		return
	}
	display := strings.TrimSpace(req.Username)
	if strings.TrimSpace(req.DisplayName) != "" {
		name, problem := normaliseDisplayName(req.DisplayName)
		if problem != "" {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, problem)
			return
		}
		display = name
	}
	roles := []string{foundation.RoleUser}
	if req.IsAdmin {
		roles = append(roles, foundation.RoleAdmin)
	}
	created, err := h.Access.CreateAccount(r.Context(), actor.Account.ID, accesscontracts.CreateAccountRequest{
		Username:    strings.TrimSpace(req.Username),
		DisplayName: display,
		Password:    req.Password,
		Roles:       roles,
		Status:      accesscontracts.StatusActive,
	})
	if err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrForbidden):
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "assigning roles requires the roles:assign permission")
		case errors.Is(err, accesscontracts.ErrConflict):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, "that username already exists")
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		default:
			h.internal(w, r, "create user", err)
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"principal": h.viewOfAccount(r.Context(), created, false)})
}

type patchUserRequest struct {
	DisplayName *string `json:"display_name"`
	IsAdmin     *bool   `json:"is_admin"`
	Issuer      *string `json:"issuer"`
	Subject     *string `json:"subject"`
}

func (h *Handler) handlePatchUser(w http.ResponseWriter, r *http.Request, actor *Actor) {
	acc, ok := h.requireAccount(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	var req patchUserRequest
	if !decodeBody(w, r, &req) {
		return
	}
	for name, present := range map[string]bool{"issuer": req.Issuer != nil, "subject": req.Subject != nil} {
		if present {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
				"field "+name+" is immutable (ID-056): it is the identity key, and changing it would reassign every owned resource and audit record")
			return
		}
	}
	if req.DisplayName == nil && req.IsAdmin == nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "nothing to change: send display_name")
		return
	}
	if req.DisplayName != nil {
		name, problem := normaliseDisplayName(*req.DisplayName)
		if problem != "" {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, problem)
			return
		}
		if name != acc.DisplayName {
			updated, err := h.Access.UpdateAccount(r.Context(), actor.Account.ID, acc.ID, name, nil)
			if err != nil {
				switch {
				case errors.Is(err, accesscontracts.ErrForbidden):
					srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "this action requires the users:write permission")
				case errors.Is(err, accesscontracts.ErrInvalid):
					srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
				case errors.Is(err, accesscontracts.ErrConflict):
					srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
				case errors.Is(err, accesscontracts.ErrNotFound):
					srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such user")
				default:
					h.internal(w, r, "modify user", err)
				}
				return
			}
			acc = updated
		}
	}
	if req.IsAdmin != nil {
		hasRole := containsStringFold(acc.Roles, foundation.RoleAdmin)
		if *req.IsAdmin && !hasRole {
			if err := h.Access.GrantRole(r.Context(), actor.Account.ID, acc.ID, foundation.RoleAdmin); err != nil {
				switch {
				case errors.Is(err, accesscontracts.ErrForbidden):
					srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "changing administrator role requires the roles:assign permission")
				case errors.Is(err, accesscontracts.ErrInvalid):
					srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
				case errors.Is(err, accesscontracts.ErrConflict):
					srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
				case errors.Is(err, accesscontracts.ErrNotFound):
					srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such user")
				default:
					h.internal(w, r, "grant admin role", err)
				}
				return
			}
		} else if !*req.IsAdmin && hasRole {
			if err := h.Access.RevokeRole(r.Context(), actor.Account.ID, acc.ID, foundation.RoleAdmin); err != nil {
				switch {
				case errors.Is(err, accesscontracts.ErrForbidden):
					srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "changing administrator role requires the roles:assign permission")
				case errors.Is(err, accesscontracts.ErrLastAdmin), errors.Is(err, accesscontracts.ErrConflict):
					srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
				case errors.Is(err, accesscontracts.ErrInvalid):
					srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
				case errors.Is(err, accesscontracts.ErrNotFound):
					srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such user")
				default:
					h.internal(w, r, "revoke admin role", err)
				}
				return
			}
		}
		if refreshed, err := h.Access.GetAccount(r.Context(), acc.ID); err == nil {
			acc = refreshed
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"principal": h.viewOfAccount(r.Context(), acc, true)})
}

type resetPasswordRequest struct {
	NewPassword string `json:"new_password"`
}

func (h *Handler) handleResetPassword(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if !h.Access.LocalAccountsEnabled() {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"local accounts are disabled on this deployment")
		return
	}
	acc, ok := h.requireAccount(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	var req resetPasswordRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.NewPassword == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "new_password is required")
		return
	}
	if !acc.HasPassword {
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"this account signs in through an identity provider and has no password to set")
		return
	}
	activeBefore := 0
	if sessions, err := h.Access.ListMySessions(r.Context(), acc.ID); err == nil {
		now := h.now()
		for _, s := range sessions {
			if !s.Revoked && s.ExpiresAt.After(now) {
				activeBefore++
			}
		}
	}
	if err := h.Access.AdminResetPassword(r.Context(), actor.Account.ID, acc.ID, req.NewPassword); err != nil {
		if errors.Is(err, accesscontracts.ErrInvalid) {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
			return
		}
		h.internal(w, r, "reset password", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked_sessions": activeBefore})
}

func (h *Handler) handleSuspend(w http.ResponseWriter, r *http.Request, actor *Actor) {
	acc, ok := h.requireAccount(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if acc.Status == accesscontracts.StatusSuspended {
		writeJSON(w, http.StatusOK, map[string]any{"principal": h.viewOfAccount(r.Context(), acc, true), "closed_tunnels": 0})
		return
	}
	if acc.Status == accesscontracts.StatusPendingApproval {
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"this account is awaiting approval; approve or reject it instead")
		return
	}
	liveBefore := 0
	if h.Live != nil {
		liveBefore = h.Live.CountByPrincipal(acc.ID)
	}
	updated, err := h.Access.SuspendAccount(r.Context(), actor.Account.ID, acc.ID, "suspended from console")
	if err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrLastAdmin):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, "this account cannot be suspended in its current state")
		case errors.Is(err, accesscontracts.ErrForbidden):
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "this action requires the users:suspend permission")
		case errors.Is(err, accesscontracts.ErrNotFound):
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such user")
		default:
			h.internal(w, r, "suspend user", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"principal":      h.viewOfAccount(r.Context(), updated, true),
		"closed_tunnels": liveBefore,
	})
}

func (h *Handler) handleResume(w http.ResponseWriter, r *http.Request, actor *Actor) {
	acc, ok := h.requireAccount(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if acc.Status == accesscontracts.StatusActive {
		writeJSON(w, http.StatusOK, map[string]any{"principal": h.viewOfAccount(r.Context(), acc, true)})
		return
	}
	if acc.Status == accesscontracts.StatusPendingApproval {
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"this account is awaiting approval; approve or reject it instead")
		return
	}
	updated, err := h.Access.ResumeAccount(r.Context(), actor.Account.ID, acc.ID)
	if err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, "this account cannot be resumed in its current state")
		case errors.Is(err, accesscontracts.ErrForbidden):
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "this action requires the users:suspend permission")
		case errors.Is(err, accesscontracts.ErrNotFound):
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such user")
		default:
			h.internal(w, r, "resume user", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"principal": h.viewOfAccount(r.Context(), updated, true)})
}

func (h *Handler) handleDeleteUser(w http.ResponseWriter, r *http.Request, actor *Actor) {
	acc, ok := h.requireAccount(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	liveBefore := 0
	if h.Live != nil {
		liveBefore = h.Live.CountByPrincipal(acc.ID)
	}
	if err := h.Access.DeleteAccount(r.Context(), actor.Account.ID, acc.ID); err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrLastAdmin):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
		case errors.Is(err, accesscontracts.ErrNotFound):
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such user")
		default:
			h.internal(w, r, "delete user", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":        acc.ID,
		"closed_tunnels": liveBefore,
	})
}

// --- Approval Queue ---

type pendingUserView struct {
	ID          string         `json:"id"`
	DisplayName string         `json:"display_name"`
	Email       string         `json:"email,omitempty"`
	CreatedAt   string         `json:"created_at"`
	Identities  []identityView `json:"identities"`
}

func (h *Handler) handlePendingUsers(w http.ResponseWriter, r *http.Request, _ *Actor) {
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	all, err := h.Access.ListAccounts(r.Context(), accesscontracts.StatusPendingApproval)
	if err != nil {
		h.internal(w, r, "list pending users", err)
		return
	}
	page, next, err := pageOf(all, func(a accesscontracts.Account) sortKey {
		return sortKey{at: stampKey(a.CreatedAt), id: a.ID}
	}, false, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	provMap := h.providerMetaMap(r.Context())
	out := make([]pendingUserView, 0, len(page))
	for _, acc := range page {
		email := ""
		if acc.Email != "" && (acc.EmailVerified || acc.HasPassword) {
			email = acc.Email
		}
		v := pendingUserView{
			ID:          acc.ID,
			DisplayName: accountDisplayName(acc),
			Email:       email,
			CreatedAt:   acc.CreatedAt.UTC().Format(time.RFC3339),
			Identities:  []identityView{},
		}
		if links, err := h.Access.ListAccountOIDCLinks(r.Context(), acc.ID, acc.ID); err == nil {
			for _, l := range links {
				pm := provMap[l.ProviderID]
				issuer := l.Issuer
				if issuer == "" {
					issuer = pm.Issuer
				}
				linkEmail := ""
				if l.EmailVerified {
					linkEmail = l.Email
				}
				v.Identities = append(v.Identities, identityView{
					ID:        l.ProviderID + ":" + l.ExternalSubject,
					Issuer:    issuer,
					Provider:  pm.DisplayName,
					Subject:   l.ExternalSubject,
					Email:     linkEmail,
					CreatedAt: l.LinkedAt.UTC().Format(time.RFC3339),
				})
			}
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pending":     out,
		"total":       len(all),
		"next_cursor": next,
	})
}

func (h *Handler) handleApproveUser(w http.ResponseWriter, r *http.Request, actor *Actor) {
	acc, err := h.Access.ApproveAccount(r.Context(), actor.Account.ID, r.PathValue("id"))
	if err != nil {
		h.approvalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"principal": h.viewOfAccount(r.Context(), acc, true)})
}

func (h *Handler) handleRejectUser(w http.ResponseWriter, r *http.Request, actor *Actor) {
	id := r.PathValue("id")
	if _, err := h.Access.RejectAccount(r.Context(), actor.Account.ID, id); err != nil {
		h.approvalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rejected": id})
}

func (h *Handler) approvalError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, accesscontracts.ErrNotFound):
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such user")
	case errors.Is(err, accesscontracts.ErrForbidden):
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "this action requires the users:approve permission")
	case errors.Is(err, accesscontracts.ErrInvalid), errors.Is(err, accesscontracts.ErrConflict):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, "this account is not waiting for approval")
	default:
		h.internal(w, r, "update pending user", err)
	}
}

// --- Roles & Permission Catalog ---

type permissionView struct {
	Name             string   `json:"name"`
	Group            string   `json:"group"`
	Scope            string   `json:"scope"`
	Parent           string   `json:"parent,omitempty"`
	AllowedProviders []string `json:"allowed_providers,omitempty"`
	Enabled          bool     `json:"enabled"`
}

func (h *Handler) handleListPermissions(w http.ResponseWriter, r *http.Request, _ *Actor) {
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	defs := foundation.PermissionDefinitions()
	order := make(map[string]int, len(defs))
	for i, d := range defs {
		order[d.Code] = i
	}
	page, next, err := pageOf(defs, func(d foundation.PermissionDefinition) sortKey {
		return sortKey{at: fmt.Sprintf("%06d", order[d.Code]), id: d.Code}
	}, false, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	out := make([]permissionView, 0, len(page))
	for _, d := range page {
		out = append(out, permissionView{
			Name:             d.Code,
			Group:            d.Group,
			Scope:            string(d.Scope),
			Parent:           d.Parent,
			AllowedProviders: []string{"role", "user"},
			Enabled:          true,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"permissions": out, "next_cursor": next})
}

type roleView struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Builtin     bool     `json:"builtin"`
	Permissions []string `json:"permissions"`
	UserCount   int      `json:"user_count"`
}

func (h *Handler) buildRoleView(ctx context.Context, r accesscontracts.Role) (roleView, error) {
	grants, err := h.Access.ListRoleGrants(ctx, r.Name)
	if err != nil {
		return roleView{}, err
	}
	perms := []string{}
	for _, g := range grants {
		if g.Granted {
			perms = append(perms, g.Permission)
		}
	}
	return roleView{
		Name:        r.Name,
		Description: r.Description,
		Builtin:     r.Builtin,
		Permissions: perms,
		UserCount:   r.HolderCount,
	}, nil
}

func (h *Handler) handleListRoles(w http.ResponseWriter, r *http.Request, _ *Actor) {
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	all, err := h.Access.ListRoles(r.Context())
	if err != nil {
		h.internal(w, r, "list roles", err)
		return
	}
	page, next, err := pageOf(all, func(role accesscontracts.Role) sortKey {
		return sortKey{at: role.Name, id: role.Name}
	}, false, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	out := make([]roleView, 0, len(page))
	for _, role := range page {
		rv, err := h.buildRoleView(r.Context(), role)
		if err != nil {
			h.internal(w, r, "read role grants", err)
			return
		}
		out = append(out, rv)
	}
	writeJSON(w, http.StatusOK, map[string]any{"roles": out, "next_cursor": next})
}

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

func (h *Handler) handleCreateRole(w http.ResponseWriter, r *http.Request, actor *Actor) {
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
	desc := ""
	if req.Description != nil {
		if desc, problem = normaliseRoleDescription(*req.Description); problem != "" {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, problem)
			return
		}
	}
	created, err := h.Access.CreateRole(r.Context(), actor.Account.ID, name, desc)
	if err != nil {
		h.roleWriteError(w, r, "create role", name, err)
		return
	}
	rv, err := h.buildRoleView(r.Context(), created)
	if err != nil {
		h.internal(w, r, "read role grants", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"role": rv})
}

func (h *Handler) handleUpdateRole(w http.ResponseWriter, r *http.Request, actor *Actor) {
	current := r.PathValue("role")
	var req roleWriteRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Name == nil && req.Description == nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "nothing to change: send name or description")
		return
	}
	newName := current
	if req.Name != nil {
		n, problem := normaliseRoleName(*req.Name)
		if problem != "" {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, problem)
			return
		}
		newName = n
	}
	var descPtr *string
	if req.Description != nil {
		d, problem := normaliseRoleDescription(*req.Description)
		if problem != "" {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, problem)
			return
		}
		descPtr = &d
	}
	updated, err := h.Access.UpdateRole(r.Context(), actor.Account.ID, current, newName, descPtr)
	if err != nil {
		errName := current
		if errors.Is(err, accesscontracts.ErrConflict) {
			errName = newName
		}
		h.roleWriteError(w, r, "update role", errName, err)
		return
	}
	rv, err := h.buildRoleView(r.Context(), updated)
	if err != nil {
		h.internal(w, r, "read role grants", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"role": rv})
}

func (h *Handler) handleDeleteRole(w http.ResponseWriter, r *http.Request, actor *Actor) {
	name := r.PathValue("role")
	if err := h.Access.DeleteRole(r.Context(), actor.Account.ID, name); err != nil {
		h.roleWriteError(w, r, "delete role", name, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": name})
}

func (h *Handler) roleWriteError(w http.ResponseWriter, r *http.Request, what, name string, err error) {
	switch {
	case errors.Is(err, accesscontracts.ErrInvalid):
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
	case errors.Is(err, accesscontracts.ErrForbidden):
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "this action requires the roles:write permission")
	case errors.Is(err, accesscontracts.ErrNotFound):
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no role named "+name)
	case errors.Is(err, accesscontracts.ErrBuiltinRole):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, "the built-in role "+name+" cannot be changed or deleted")
	case errors.Is(err, accesscontracts.ErrConflict):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, "a role named "+name+" already exists")
	case errors.Is(err, accesscontracts.ErrLastAdmin):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
	default:
		h.internal(w, r, what, err)
	}
}

type grantRoleRequest struct {
	Role string `json:"role"`
}

func (h *Handler) handleGrantRole(w http.ResponseWriter, r *http.Request, actor *Actor) {
	acc, ok := h.requireAccount(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	var req grantRoleRequest
	if !decodeBody(w, r, &req) {
		return
	}
	role := strings.TrimSpace(req.Role)
	if role == "" {
		badParam(w, r, "role", "missing")
		return
	}
	if err := h.Access.GrantRole(r.Context(), actor.Account.ID, acc.ID, role); err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrNotFound):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "no role named "+role)
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		case errors.Is(err, accesscontracts.ErrForbidden):
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "this action requires the roles:assign permission")
		default:
			h.internal(w, r, "grant role", err)
		}
		return
	}
	updated, err := h.Access.GetAccount(r.Context(), acc.ID)
	if err != nil {
		h.internal(w, r, "reload user after role grant", err)
		return
	}
	roles := append([]string(nil), updated.Roles...)
	if roles == nil {
		roles = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"principal": h.viewOfAccount(r.Context(), updated, true),
		"roles":     roles,
	})
}

func (h *Handler) handleRevokeRole(w http.ResponseWriter, r *http.Request, actor *Actor) {
	acc, ok := h.requireAccount(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	role := strings.TrimSpace(r.PathValue("role"))
	if role == "" {
		badParam(w, r, "role", "missing")
		return
	}
	if err := h.Access.RevokeRole(r.Context(), actor.Account.ID, acc.ID, role); err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrLastAdmin):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
		case errors.Is(err, accesscontracts.ErrNotFound):
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no role named "+role)
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		case errors.Is(err, accesscontracts.ErrForbidden):
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "this action requires the roles:assign permission")
		default:
			h.internal(w, r, "revoke role", err)
		}
		return
	}
	updated, err := h.Access.GetAccount(r.Context(), acc.ID)
	if err != nil {
		h.internal(w, r, "reload user after role revoke", err)
		return
	}
	roles := append([]string(nil), updated.Roles...)
	if roles == nil {
		roles = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"principal": h.viewOfAccount(r.Context(), updated, true),
		"roles":     roles,
	})
}

// --- Permission Grants ---

type setGrantsRequest struct {
	Permissions []accesscontracts.GrantChange `json:"permissions"`
}

func (h *Handler) handleGrants(w http.ResponseWriter, r *http.Request, actor *Actor) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		provider, key, ok := h.grantTarget(w, r, actor)
		if !ok {
			return
		}
		h.writeGrants(w, r, actor, provider, key)
	case http.MethodPut:
		provider, key, ok := h.grantTarget(w, r, actor)
		if !ok {
			return
		}
		var req setGrantsRequest
		if !decodeBody(w, r, &req) {
			return
		}
		for _, c := range req.Permissions {
			if _, ok := foundation.PermissionDefinitionOf(c.Permission); !ok {
				srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "unknown permission: "+c.Permission)
				return
			}
		}
		for _, c := range req.Permissions {
			if !actor.Can(c.Permission) {
				srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
					"you cannot change a permission you do not hold: "+c.Permission)
				return
			}
		}
		var err error
		if provider == "role" {
			_, err = h.Access.SetRoleGrants(r.Context(), actor.Account.ID, key, req.Permissions)
		} else {
			_, err = h.Access.SetUserGrants(r.Context(), actor.Account.ID, key, req.Permissions)
		}
		if err != nil {
			switch {
			case errors.Is(err, accesscontracts.ErrInvalid):
				srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
			case errors.Is(err, accesscontracts.ErrForbidden):
				srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, err.Error())
			case errors.Is(err, accesscontracts.ErrLastAdmin):
				srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
			case errors.Is(err, accesscontracts.ErrNotFound):
				srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, err.Error())
			default:
				h.internal(w, r, "set grants", err)
			}
			return
		}
		h.writeGrants(w, r, actor, provider, key)
	default:
		h.methodNotAllowed(w, r, http.MethodGet, http.MethodHead, http.MethodPut)
	}
}

func (h *Handler) grantTarget(w http.ResponseWriter, r *http.Request, actor *Actor) (string, string, bool) {
	if !onlyKnownParams(w, r, "provider", "key") {
		return "", "", false
	}
	provider := r.URL.Query().Get("provider")
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		badParam(w, r, "key", "missing")
		return "", "", false
	}
	switch provider {
	case "role":
		if !actor.Can(foundation.PermRolesPermissionsWrite) {
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
				"this endpoint requires the "+foundation.PermRolesPermissionsWrite+" permission")
			return "", "", false
		}
		canonical, ok := h.resolveRoleName(r.Context(), key)
		if !ok {
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no role named "+key)
			return "", "", false
		}
		return "role", canonical, true
	case "user":
		if !actor.Can(foundation.PermUsersPermissionsWrite) {
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
				"this endpoint requires the "+foundation.PermUsersPermissionsWrite+" permission")
			return "", "", false
		}
		if _, err := h.Access.GetAccount(r.Context(), key); err != nil {
			if errors.Is(err, accesscontracts.ErrNotFound) {
				srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such user")
				return "", "", false
			}
			h.internal(w, r, "read user for grants", err)
			return "", "", false
		}
		return "user", key, true
	default:
		badParam(w, r, "provider", "expected role or user")
		return "", "", false
	}
}

func (h *Handler) writeGrants(w http.ResponseWriter, r *http.Request, actor *Actor, provider, key string) {
	var (
		grants []accesscontracts.GrantInfo
		err    error
	)
	if provider == "role" {
		grants, err = h.Access.ListRoleGrants(r.Context(), key)
	} else {
		grants, err = h.Access.ListUserGrants(r.Context(), key)
	}
	if err != nil {
		h.internal(w, r, "list grants", err)
		return
	}
	for i := range grants {
		grants[i].Editable = actor.Can(grants[i].Permission)
		if grants[i].GrantedBy == nil {
			grants[i].GrantedBy = []accesscontracts.GrantedBy{}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider":    provider,
		"key":         key,
		"permissions": grants,
	})
}

func (h *Handler) resolveRoleName(ctx context.Context, name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", false
	}
	roles, err := h.Access.ListRoles(ctx)
	if err != nil {
		return "", false
	}
	for _, r := range roles {
		if strings.EqualFold(r.Name, name) {
			return r.Name, true
		}
	}
	return "", false
}

func (h *Handler) roleDefined(ctx context.Context, name string) bool {
	_, ok := h.resolveRoleName(ctx, name)
	return ok
}

func (h *Handler) requireAccount(w http.ResponseWriter, r *http.Request, id string) (accesscontracts.Account, bool) {
	if id == "" {
		badParam(w, r, "id", "missing")
		return accesscontracts.Account{}, false
	}
	acc, err := h.Access.GetAccount(r.Context(), id)
	if err != nil {
		if errors.Is(err, accesscontracts.ErrNotFound) {
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such user")
			return accesscontracts.Account{}, false
		}
		h.internal(w, r, "read user", err)
		return accesscontracts.Account{}, false
	}
	return acc, true
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func containsStringFold(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(s, target) {
			return true
		}
	}
	return false
}

var _ = sort.Strings
