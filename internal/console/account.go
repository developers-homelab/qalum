package console

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/developers-homelab/qalum/internal/identity"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
)

// account.go is what an account can change about itself, and the password an
// administrator can set for somebody else:
//
//	PATCH /v1/console/me                          own display name
//	POST  /v1/console/me/password                 own password, given the current one
//	PUT   /v1/console/admin/users/{id}/password   somebody's password (users:write)
//
// A password exists only on a local account (ID-020): issuer "local", whose
// subject is the username it signs in with. An account made through an
// identity provider has neither, and both password paths refuse it by name
// rather than inventing a username for it.

// maxDisplayName bounds a display name, in characters. It is shown in the
// navigation, the user list and every audit reader; a name longer than this is
// not one.
const maxDisplayName = 128

// passwordChangeReason is the revoke reason a password change writes on the
// sessions it ends, so the session history says why they ended.
const passwordChangeReason = "password_changed"

// normaliseDisplayName trims a display name and reports what is wrong with it.
// An empty one is refused because the console shows the display name in place
// of the account, and an account made through an identity provider has no
// subject to fall back to: it would be shown as nobody.
func normaliseDisplayName(raw string) (string, string) {
	name := strings.TrimSpace(raw)
	switch {
	case name == "":
		return "", "display_name must not be empty"
	case utf8.RuneCountInString(name) > maxDisplayName:
		return "", "display_name must be at most " + strconv.Itoa(maxDisplayName) + " characters"
	}
	return name, ""
}

// --- own display name ---

type patchMeRequest struct {
	DisplayName *string `json:"display_name"`
}

// handlePatchMe changes the caller's own display name. A session is enough: it
// is the caller's own label, and AUTH-074 has no permission for it because
// taking it away would leave an account unable to fix its own name.
//
// Only the display name is accepted. decodeBody refuses every other field, so
// a request that tries to grant a role or the admin flag here is a 400, not a
// no-op.
func (h *Handler) handlePatchMe(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Admin == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	var req patchMeRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.DisplayName == nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"nothing to change: send display_name")
		return
	}
	name, problem := normaliseDisplayName(*req.DisplayName)
	if problem != "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, problem)
		return
	}
	// Read the row again rather than writing the one the request resolved:
	// UpdatePrincipal writes every column, and the copy on the actor is as old
	// as the start of this request.
	p, err := h.Admin.PrincipalByID(r.Context(), actor.Principal.ID)
	if err != nil {
		h.internal(w, r, "read principal", err)
		return
	}
	if p.DisplayName != name {
		p.DisplayName = name
		if err := h.Admin.UpdatePrincipal(r.Context(), p); err != nil {
			h.internal(w, r, "modify own display name", err)
			return
		}
		h.auditAction(r.Context(), actor, p, auditPrincipalModified, map[string]interface{}{
			"display_name": name,
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"principal": h.viewWithRoles(r.Context(), p)})
}

// --- own password ---

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// handleChangeMyPassword sets the caller's password after it proves the
// current one.
//
// The current password is checked through the same throttled path a login
// takes (ID-022): a stolen session must not become a way to guess the password
// at full speed. Every other console session of the account ends (the one
// making the change stays), because whoever held the old password may hold
// one of them. Device keys and API keys are left alone: a password never
// opened a channel (AUTH-001), so changing it says nothing about them.
func (h *Handler) handleChangeMyPassword(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Local == nil || h.Accounts == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"local accounts are disabled on this deployment")
		return
	}
	var req changePasswordRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.CurrentPassword == "" || req.NewPassword == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"current_password and new_password are required")
		return
	}
	p := actor.Principal
	if !hasLocalPassword(p) {
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"this account signs in through an identity provider and has no password to change")
		return
	}
	// Checked before the current password, so a new password that would be
	// refused anyway does not spend an attempt on the throttle.
	if err := identity.CheckPassword(req.NewPassword); err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		return
	}

	addr, _ := h.clientInfo(r)
	if _, err := h.Local.Authenticate(r.Context(), p.Subject, req.CurrentPassword, addr); err != nil {
		h.auditAction(r.Context(), actor, p, auditPasswordChangeFailure, map[string]interface{}{
			"reason": loginFailureReason(err),
		})
		switch {
		case errors.Is(err, identity.ErrUnavailable):
			srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
		case errors.Is(err, identity.ErrRateLimited):
			srverrors.WriteWithRetry(w, r, http.StatusTooManyRequests, srverrors.CodeRateLimited, "",
				strconv.Itoa(identity.RetryAfterSeconds(err)))
		default:
			// 403, not 401: the session is fine, and a 401 would send the
			// console off to refresh it and then sign the user out.
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
				"the current password is not correct")
		}
		return
	}
	if req.NewPassword == req.CurrentPassword {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"the new password is the same as the current one")
		return
	}
	keep := ""
	if actor.Session != nil {
		keep = actor.Session.ID
	}
	h.setPassword(w, r, actor, p, req.NewPassword, keep)
}

// --- somebody else's password ---

type resetPasswordRequest struct {
	NewPassword string `json:"new_password"`
}

// handleResetPassword sets a user's password without the current one. It is
// the users:write path for an account that cannot sign in any more; every
// console session of that account ends. An administrator resetting their own
// password through it keeps the session that did it, like the self path.
func (h *Handler) handleResetPassword(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Accounts == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"local accounts are disabled on this deployment")
		return
	}
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	var req resetPasswordRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.NewPassword == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"new_password is required")
		return
	}
	if !hasLocalPassword(p) {
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"this account signs in through an identity provider and has no password to set")
		return
	}
	if err := identity.CheckPassword(req.NewPassword); err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		return
	}
	keep := ""
	if actor.Session != nil && actor.Principal != nil && actor.Principal.ID == p.ID {
		keep = actor.Session.ID
	}
	h.setPassword(w, r, actor, p, req.NewPassword, keep)
}

// setPassword is the half both paths share: write the hash, end the sessions,
// record it. The audit detail says how many sessions ended and nothing about
// either password (CN-081).
func (h *Handler) setPassword(w http.ResponseWriter, r *http.Request, actor *Actor, p *identity.Principal, password, keepSessionID string) {
	if err := h.Accounts.SetPassword(r.Context(), p.ID, password); err != nil {
		h.internal(w, r, "set password", err)
		return
	}
	revoked := 0
	if h.Console != nil {
		n, err := h.Console.RevokeOtherSessions(r.Context(), p.ID, keepSessionID, passwordChangeReason)
		if err != nil {
			// The password is already changed. Saying the change failed would
			// have the user retry with a "current" password that is no longer
			// current; saying it worked while old sessions live on would be
			// worse. Report the fault, and log what is left behind.
			h.logger().ErrorContext(r.Context(), "password changed but sessions not revoked",
				"principal_id", p.ID, "error", err)
			srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal,
				"the password was changed, but other sessions could not be ended; sign them out or try again")
			return
		}
		revoked = n
	}
	h.auditAction(r.Context(), actor, p, auditPasswordChanged, map[string]interface{}{
		"revoked_sessions": revoked,
	})
	writeJSON(w, http.StatusOK, map[string]interface{}{"revoked_sessions": revoked})
}

// hasLocalPassword reports whether an account signs in with a username and a
// password (ID-012: issuer "local", subject the username).
func hasLocalPassword(p *identity.Principal) bool {
	return p != nil && p.Issuer == "local" && p.Subject != ""
}

// canChangePassword is what /me reports, so the account page offers a password
// form only to an account that has one, on a deployment that has local
// accounts at all.
func (h *Handler) canChangePassword(p *identity.Principal) bool {
	return hasLocalPassword(p) && h.Local != nil && h.Accounts != nil
}
