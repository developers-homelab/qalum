package console

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
)

const (
	maxDisplayName = 128
)

type principalView struct {
	ID          string         `json:"id"`
	Issuer      string         `json:"issuer"`
	Subject     string         `json:"subject"`
	DisplayName string         `json:"display_name"`
	Email       string         `json:"email,omitempty"`
	Status      string         `json:"status"`
	Roles       []string       `json:"roles"`
	Identities  []identityView `json:"identities,omitempty"`
}

func (h *Handler) viewOfAccount(ctx context.Context, acc accesscontracts.Account, includeIdentities bool) principalView {
	issuer := ""
	subject := ""
	if acc.HasPassword {
		issuer = "local"
		subject = acc.Username
	}
	email := ""
	if acc.Email != "" && (acc.EmailVerified || acc.HasPassword) {
		email = acc.Email
	}
	roles := append([]string(nil), acc.Roles...)
	if roles == nil {
		roles = []string{}
	}
	v := principalView{
		ID:          acc.ID,
		Issuer:      issuer,
		Subject:     subject,
		DisplayName: accountDisplayName(acc),
		Email:       email,
		Status:      string(acc.Status),
		Roles:       roles,
	}
	if includeIdentities && h.Access != nil {
		if links, err := h.Access.ListAccountOIDCLinks(ctx, acc.ID, acc.ID); err == nil && len(links) > 0 {
			provMap := h.providerMetaMap(ctx)
			v.Identities = make([]identityView, 0, len(links))
			for _, l := range links {
				pm := provMap[l.ProviderID]
				linkIssuer := l.Issuer
				if linkIssuer == "" {
					linkIssuer = pm.Issuer
				}
				linkEmail := ""
				if l.EmailVerified {
					linkEmail = l.Email
				}
				v.Identities = append(v.Identities, identityView{
					ID:        l.ProviderID + ":" + l.ExternalSubject,
					Issuer:    linkIssuer,
					Provider:  pm.DisplayName,
					Subject:   l.ExternalSubject,
					Email:     linkEmail,
					CreatedAt: l.LinkedAt.UTC().Format(time.RFC3339),
				})
			}
		}
	}
	return v
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type sessionResponse struct {
	AccessToken  string        `json:"access_token"`
	TokenType    string        `json:"token_type"`
	ExpiresIn    int           `json:"expires_in"`
	Principal    principalView `json:"principal"`
	PollInterval int           `json:"poll_interval_seconds,omitempty"`
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if h.Access == nil || !h.Access.LocalAccountsEnabled() {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"local accounts are disabled on this deployment")
		return
	}
	var req loginRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Username == "" || req.Password == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "username and password are required")
		return
	}
	addr, _ := h.clientInfo(r)
	tokens, err := h.Access.LoginPassword(r.Context(), req.Username, req.Password, addr, r.UserAgent())
	if err != nil {
		var thr *accesscontracts.ThrottledError
		switch {
		case errors.As(err, &thr):
			secs := int((thr.RetryAfter + time.Second - 1) / time.Second)
			if secs < 1 {
				secs = 1
			}
			srverrors.WriteJSONWithRetry(w, r, http.StatusTooManyRequests, srverrors.CodeRateLimited, "", strconv.Itoa(secs))
		case errors.Is(err, accesscontracts.ErrUnavailable):
			srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
		case errors.Is(err, accesscontracts.ErrLocalAccountsDisabled):
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "local accounts are disabled on this deployment")
		default:
			srverrors.WriteJSON(w, r, http.StatusUnauthorized, srverrors.CodeUnauthorized, "")
		}
		return
	}
	h.setRefreshCookie(w, r.Context(), tokens.RefreshToken)
	h.writeSessionResponse(w, r.Context(), tokens)
}

func (h *Handler) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if h.Access == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	cookie, err := r.Cookie(refreshCookieName)
	if err != nil || cookie.Value == "" {
		srverrors.WriteJSON(w, r, http.StatusUnauthorized, srverrors.CodeUnauthorized, "")
		return
	}
	addr, _ := h.clientInfo(r)
	tokens, err := h.Access.RefreshSession(r.Context(), cookie.Value, addr, r.UserAgent())
	if err != nil {
		h.clearRefreshCookie(w)
		srverrors.WriteJSON(w, r, http.StatusUnauthorized, srverrors.CodeUnauthorized, "")
		return
	}
	h.setRefreshCookie(w, r.Context(), tokens.RefreshToken)
	h.writeSessionResponse(w, r.Context(), tokens)
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if h.Access == nil {
		h.clearRefreshCookie(w)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	revoked := false
	if tok := bearerToken(r); tok != "" {
		if _, sid, err := h.Access.VerifyAccessToken(r.Context(), tok); err == nil && sid != "" {
			if err := h.Access.LogoutSession(r.Context(), sid); err != nil {
				h.clearRefreshCookie(w)
				h.internal(w, r, "logout", err)
				return
			}
			revoked = true
		}
	}
	if !revoked {
		if cookie, err := r.Cookie(refreshCookieName); err == nil && cookie.Value != "" {
			_ = h.Access.LogoutByRefreshToken(r.Context(), cookie.Value)
		}
	}
	h.clearRefreshCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleMe(w http.ResponseWriter, r *http.Request, actor *Actor) {
	perms := make([]string, 0, len(actor.Permissions))
	for p, ok := range actor.Permissions {
		if ok {
			perms = append(perms, p)
		}
	}
	sort.Strings(perms)

	roles := append([]string(nil), actor.Account.Roles...)
	if roles == nil {
		roles = []string{}
	}
	body := map[string]any{
		"principal":             h.viewOfAccount(r.Context(), actor.Account, true),
		"roles":                 roles,
		"permissions":           perms,
		"poll_interval_seconds": h.pollSeconds(r.Context()),
		"has_password":          actor.Account.HasPassword && h.Access.LocalAccountsEnabled(),
	}
	if h.Version != "" {
		body["server_version"] = h.Version
	}
	if actor.SessionID != "" {
		body["session_id"] = actor.SessionID
		if sessions, err := h.Access.ListMySessions(r.Context(), actor.Account.ID); err == nil {
			for _, s := range sessions {
				if s.ID == actor.SessionID {
					body["session_expires_at"] = s.ExpiresAt.UTC().Format(time.RFC3339)
					break
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, body)
}

type patchMeRequest struct {
	DisplayName *string `json:"display_name"`
}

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

func (h *Handler) handlePatchMe(w http.ResponseWriter, r *http.Request, actor *Actor) {
	var req patchMeRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.DisplayName == nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "nothing to change: send display_name")
		return
	}
	name, problem := normaliseDisplayName(*req.DisplayName)
	if problem != "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, problem)
		return
	}
	updated, err := h.Access.UpdateOwnProfile(r.Context(), actor.Account.ID, name, nil)
	if err != nil {
		h.internal(w, r, "modify own display name", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"principal": h.viewOfAccount(r.Context(), updated, true)})
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (h *Handler) handleChangeMyPassword(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if !h.Access.LocalAccountsEnabled() {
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
	if !actor.Account.HasPassword {
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"this account signs in through an identity provider and has no password to change")
		return
	}
	if req.NewPassword == req.CurrentPassword {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"the new password is the same as the current one")
		return
	}
	addr, _ := h.clientInfo(r)
	revoked, err := h.Access.ChangePassword(r.Context(), actor.Account.ID, req.CurrentPassword, req.NewPassword, actor.SessionID, addr)
	if err != nil {
		var thr *accesscontracts.ThrottledError
		switch {
		case errors.As(err, &thr):
			secs := int((thr.RetryAfter + time.Second - 1) / time.Second)
			if secs < 1 {
				secs = 1
			}
			srverrors.WriteJSONWithRetry(w, r, http.StatusTooManyRequests, srverrors.CodeRateLimited, "", strconv.Itoa(secs))
		case errors.Is(err, accesscontracts.ErrUnavailable):
			srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		case errors.Is(err, accesscontracts.ErrUnauthorized):
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "the current password is not correct")
		default:
			h.internal(w, r, "change password", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked_sessions": revoked})
}

func (h *Handler) writeSessionResponse(w http.ResponseWriter, ctx context.Context, tokens accesscontracts.AuthTokens) {
	expIn := int(time.Until(tokens.ExpiresAt).Seconds())
	if expIn < 1 {
		expIn = 1
	}
	writeJSON(w, http.StatusOK, sessionResponse{
		AccessToken:  tokens.AccessToken,
		TokenType:    "Bearer",
		ExpiresIn:    expIn,
		Principal:    h.viewOfAccount(ctx, tokens.Account, false),
		PollInterval: h.pollSeconds(ctx),
	})
}

func (h *Handler) setRefreshCookie(w http.ResponseWriter, ctx context.Context, refreshToken string) {
	maxAge := int((7 * 24 * time.Hour).Seconds())
	if h.Settings != nil {
		if d := h.Settings.Duration(ctx, "console.sessionTTL"); d > 0 {
			maxAge = int(d.Seconds())
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    refreshToken,
		Path:     refreshCookiePath,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.SecureCookies,
		SameSite: http.SameSiteStrictMode,
	})
}

func (h *Handler) clearRefreshCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    "",
		Path:     refreshCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.SecureCookies,
		SameSite: http.SameSiteStrictMode,
	})
}
