package console

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
)

const (
	oidcTxnCookie  = "qalum_console_oidc"
	oidcLinkCookie = "qalum_console_oidc_link"
	oidcCookieTTL  = 10 * time.Minute
	linkPagePath   = PagePath + "link"
	maxReturnPath  = 1024
)

type oidcCookieTxn struct {
	Provider string `json:"p"`
	State    string `json:"s"`
	Return   string `json:"r,omitempty"`
	Expires  int64  `json:"e"`
}

type oidcCookieLink struct {
	Ticket   string `json:"t"`
	Provider string `json:"p,omitempty"`
	Return   string `json:"r,omitempty"`
	Expires  int64  `json:"e"`
}

// --- Discovery & Browser OIDC Sign-In ---

func (h *Handler) handleOIDCMethods(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	providers := []map[string]string{}
	localAccounts := false
	if h.Access != nil {
		localAccounts = h.Access.LocalAccountsEnabled()
		if all, err := h.Access.ListOIDCProviders(r.Context()); err == nil {
			for _, p := range all {
				if !p.Active || !p.Enabled {
					continue
				}
				lbl := p.DisplayName
				if lbl == "" {
					lbl = p.ID
				}
				providers = append(providers, map[string]string{"id": p.ID, "label": lbl})
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"local_accounts": localAccounts,
		"providers":      providers,
	})
}

func (h *Handler) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	retPath := consoleReturnPath(r.URL.Query().Get("return"))
	browserNav := strings.Contains(r.Header.Get("Accept"), "text/html")

	if h.Access == nil {
		if browserNav {
			h.loginFailedAt(w, r, retPath, "no identity provider is configured on this deployment")
			return
		}
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"no identity provider is configured on this deployment")
		return
	}
	all, err := h.Access.ListOIDCProviders(r.Context())
	if err != nil {
		h.logger().ErrorContext(r.Context(), "console oidc start: list providers failed", "error", err)
		h.loginFailedAt(w, r, retPath, "the identity provider could not be reached")
		return
	}
	var active []accesscontracts.OIDCProviderView
	for _, p := range all {
		if p.Active && p.Enabled {
			active = append(active, p)
		}
	}
	if len(active) == 0 {
		if browserNav {
			h.loginFailedAt(w, r, retPath, "no identity provider is configured on this deployment")
			return
		}
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"no identity provider is configured on this deployment")
		return
	}
	provider := r.URL.Query().Get("provider")
	if provider == "" && len(active) == 1 {
		provider = active[0].ID
	}
	if provider == "" {
		if browserNav {
			h.loginFailedAt(w, r, retPath, "choose an identity provider to sign in")
			return
		}
		badParam(w, r, "provider", "required when more than one provider is configured")
		return
	}
	found := false
	for _, p := range active {
		if p.ID == provider {
			found = true
			break
		}
	}
	if !found {
		if browserNav {
			h.loginFailedAt(w, r, retPath, "that identity provider is not available")
			return
		}
		badParam(w, r, "provider", "unknown provider")
		return
	}

	startRes, err := h.Access.BeginOIDCAuth(r.Context(), provider, h.oidcRedirectURL(r))
	if err != nil {
		h.logger().ErrorContext(r.Context(), "console oidc start failed", "provider", provider, "error", err)
		h.loginFailedAt(w, r, retPath, "the identity provider could not be reached")
		return
	}
	if !strings.HasPrefix(startRes.AuthURL, "http://") && !strings.HasPrefix(startRes.AuthURL, "https://") {
		h.loginFailedAt(w, r, retPath, "the identity provider could not be reached")
		return
	}
	sealed, err := h.sealCookiePayload(oidcCookieTxn{
		Provider: provider,
		State:    startRes.State,
		Return:   retPath,
		Expires:  h.now().Add(oidcCookieTTL).Unix(),
	})
	if err != nil {
		h.logger().ErrorContext(r.Context(), "console oidc start: seal txn failed", "provider", provider, "error", err)
		h.loginFailedAt(w, r, retPath, "the identity provider could not be reached")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     oidcTxnCookie,
		Value:    sealed,
		Path:     PathPrefix + "auth/oidc/",
		MaxAge:   int(oidcCookieTTL.Seconds()),
		HttpOnly: true,
		Secure:   h.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, startRes.AuthURL, http.StatusFound)
}

func (h *Handler) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	cookie, err := r.Cookie(oidcTxnCookie)
	h.clearOIDCCookie(w, oidcTxnCookie)
	if h.Access == nil {
		h.loginFailedAt(w, r, "", "this sign-in was not accepted")
		return
	}
	addr, _ := h.clientInfo(r)
	if err != nil || cookie.Value == "" {
		h.recordOIDCLoginFailure(r.Context(), "", "missing_txn_cookie", addr)
		h.loginFailedAt(w, r, "", "no login in progress")
		return
	}
	var txn oidcCookieTxn
	if err := h.openCookiePayload(cookie.Value, &txn); err != nil || txn.Provider == "" || txn.State == "" {
		h.recordOIDCLoginFailure(r.Context(), "", "invalid_txn_cookie", addr)
		h.loginFailedAt(w, r, "", "this login could not be verified")
		return
	}
	if h.now().Unix() > txn.Expires {
		h.recordOIDCLoginFailure(r.Context(), txn.Provider, "txn_expired", addr)
		h.loginFailedAt(w, r, txn.Return, "this login took too long; start again")
		return
	}
	q := r.URL.Query()
	if idpErr := q.Get("error"); idpErr != "" {
		if len(idpErr) > 64 {
			idpErr = idpErr[:64]
		}
		h.recordOIDCLoginFailure(r.Context(), txn.Provider, "idp_error:"+idpErr, addr)
		h.loginFailedAt(w, r, txn.Return, "the identity provider refused this sign-in")
		return
	}
	if !hmac.Equal([]byte(q.Get("state")), []byte(txn.State)) {
		h.recordOIDCLoginFailure(r.Context(), txn.Provider, "state_mismatch", addr)
		h.loginFailedAt(w, r, txn.Return, "this login could not be verified")
		return
	}
	code := q.Get("code")
	if code == "" {
		h.recordOIDCLoginFailure(r.Context(), txn.Provider, "missing_code", addr)
		h.loginFailedAt(w, r, txn.Return, "the identity provider returned no code")
		return
	}

	cbRes, err := h.Access.HandleOIDCCallback(r.Context(), txn.Provider, txn.State, code, h.oidcRedirectURL(r), addr, r.UserAgent())
	if err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrAccountPending):
			h.recordOIDCLoginFailure(r.Context(), txn.Provider, "account_pending", addr)
			h.loginFailedAt(w, r, txn.Return, "this account is waiting for an administrator to approve it")
		case errors.Is(err, accesscontracts.ErrAccountSuspended):
			h.recordOIDCLoginFailure(r.Context(), txn.Provider, "account_suspended", addr)
			h.loginFailedAt(w, r, txn.Return, "this account is suspended")
		case errors.Is(err, accesscontracts.ErrOIDCGroupDenied):
			h.recordOIDCLoginFailure(r.Context(), txn.Provider, "group_denied", addr)
			h.loginFailedAt(w, r, txn.Return, "this account does not belong to an allowed group")
		case errors.Is(err, accesscontracts.ErrUnavailable):
			h.recordOIDCLoginFailure(r.Context(), txn.Provider, "unavailable", addr)
			h.loginFailedAt(w, r, txn.Return, "the sign-in service is temporarily unavailable; try again shortly")
		default:
			h.recordOIDCLoginFailure(r.Context(), txn.Provider, "callback_rejected", addr)
			h.logger().WarnContext(r.Context(), "console oidc login refused", "provider", txn.Provider, "error", err)
			h.loginFailedAt(w, r, txn.Return, "this sign-in was not accepted")
		}
		return
	}

	if cbRes.Status == "unbound" {
		sealed, serr := h.sealCookiePayload(oidcCookieLink{
			Ticket:   cbRes.LinkTicket,
			Provider: txn.Provider,
			Return:   txn.Return,
			Expires:  h.now().Add(oidcCookieTTL).Unix(),
		})
		if serr != nil {
			h.logger().ErrorContext(r.Context(), "console oidc callback: seal link cookie failed", "provider", txn.Provider, "error", serr)
			h.loginFailedAt(w, r, txn.Return, "this sign-in was not accepted")
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     oidcLinkCookie,
			Value:    sealed,
			Path:     PathPrefix + "auth/oidc/",
			MaxAge:   int(oidcCookieTTL.Seconds()),
			HttpOnly: true,
			Secure:   h.SecureCookies,
			SameSite: http.SameSiteLaxMode,
		})
		http.Redirect(w, r, linkPagePath, http.StatusFound)
		return
	}

	if cbRes.Tokens == nil {
		h.recordOIDCLoginFailure(r.Context(), txn.Provider, "no_tokens", addr)
		h.loginFailedAt(w, r, txn.Return, "this sign-in was not accepted")
		return
	}
	h.setRefreshCookie(w, r.Context(), cbRes.Tokens.RefreshToken)
	http.Redirect(w, r, consolePage(txn.Return), http.StatusFound)
}

func (h *Handler) recordOIDCLoginFailure(ctx context.Context, provider, reason, clientIP string) {
	if h.Access == nil {
		return
	}
	detail := map[string]any{
		"method":    "oidc",
		"reason":    reason,
		"client_ip": clientIP,
	}
	if provider != "" {
		detail["provider_id"] = provider
	}
	_ = h.Access.RecordAudit(ctx, "", "", "console_login_failure", detail)
}

func (h *Handler) handleOIDCPending(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	if h.Access == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no sign-in is waiting to be linked")
		return
	}
	cookie, err := r.Cookie(oidcLinkCookie)
	if err != nil || cookie.Value == "" {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no sign-in is waiting to be linked")
		return
	}
	var link oidcCookieLink
	if err := h.openCookiePayload(cookie.Value, &link); err != nil || link.Ticket == "" || h.now().Unix() > link.Expires {
		h.clearOIDCCookie(w, oidcLinkCookie)
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no sign-in is waiting to be linked")
		return
	}
	preview, err := h.Access.PeekOIDCLinkTicket(r.Context(), link.Ticket)
	if err != nil {
		if errors.Is(err, accesscontracts.ErrUnavailable) {
			srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
			return
		}
		h.clearOIDCCookie(w, oidcLinkCookie)
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no sign-in is waiting to be linked")
		return
	}
	body := map[string]any{
		"issuer":         preview.Issuer,
		"subject":        preview.Subject,
		"email":          preview.Email,
		"display_name":   preview.DisplayName,
		"can_create":     preview.Registration != "disabled",
		"local_accounts": h.Access.LocalAccountsEnabled(),
	}
	provMap := h.providerMetaMap(r.Context())
	if pm, ok := provMap[preview.ProviderID]; ok && pm.DisplayName != "" {
		body["provider"] = pm.DisplayName
	}
	writeJSON(w, http.StatusOK, body)
}

func (h *Handler) handleOIDCCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if h.Access == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	link, ok := h.peekOIDCLinkCookie(w, r)
	if !ok {
		return
	}
	addr, _ := h.clientInfo(r)
	tokens, acc, err := h.Access.CompleteOIDCUnboundCreate(r.Context(), link.Ticket, "", addr, r.UserAgent())
	switch {
	case errors.Is(err, accesscontracts.ErrAccountPending):
		h.clearOIDCCookie(w, oidcLinkCookie)
		writeJSON(w, http.StatusAccepted, map[string]any{
			"status":  "pending_approval",
			"message": "your account was created and is waiting for an administrator to approve it",
		})
		return
	case errors.Is(err, accesscontracts.ErrOIDCRegistrationDisabled):
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, err.Error())
		return
	case errors.Is(err, accesscontracts.ErrConflict):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
		return
	case errors.Is(err, accesscontracts.ErrInvalid):
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		return
	case errors.Is(err, accesscontracts.ErrUnauthorized):
		h.clearOIDCCookie(w, oidcLinkCookie)
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"that sign-in is no longer valid; start again")
		return
	case errors.Is(err, accesscontracts.ErrUnavailable):
		srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
		return
	case err != nil:
		h.internal(w, r, "create account from sign-in", err)
		return
	}
	h.clearOIDCCookie(w, oidcLinkCookie)
	h.setRefreshCookie(w, r.Context(), tokens.RefreshToken)
	body := map[string]any{
		"status":    "created",
		"principal": h.viewOfAccount(r.Context(), acc, false),
	}
	if link.Return != "" {
		body["return_to"] = link.Return
	}
	writeJSON(w, http.StatusOK, body)
}

type oidcBindRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h *Handler) handleOIDCBind(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if h.Access == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	link, ok := h.peekOIDCLinkCookie(w, r)
	if !ok {
		return
	}
	var req oidcBindRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Username) == "" || req.Password == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"username and password are required to claim an existing account")
		return
	}
	addr, _ := h.clientInfo(r)
	tokens, err := h.Access.CompleteOIDCUnboundBindPassword(r.Context(), link.Ticket, req.Username, req.Password, addr, r.UserAgent())
	if err != nil {
		var thr *accesscontracts.ThrottledError
		switch {
		case errors.As(err, &thr):
			secs := int((thr.RetryAfter + time.Second - 1) / time.Second)
			if secs < 1 {
				secs = 1
			}
			srverrors.WriteJSONWithRetry(w, r, http.StatusTooManyRequests, srverrors.CodeRateLimited, "", strconv.Itoa(secs))
		case errors.Is(err, accesscontracts.ErrConflict):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
		case errors.Is(err, accesscontracts.ErrLocalAccountsDisabled):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
				"local accounts are disabled on this deployment")
		case errors.Is(err, accesscontracts.ErrAccountSuspended),
			errors.Is(err, accesscontracts.ErrAccountPending),
			errors.Is(err, accesscontracts.ErrForbidden):
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "that account is not active")
		case errors.Is(err, accesscontracts.ErrUnauthorized):
			// Preserve the link cookie when the password was wrong so the caller can retry;
			// clear it only if the underlying link ticket itself expired or was consumed.
			if _, perr := h.Access.PeekOIDCLinkTicket(r.Context(), link.Ticket); perr != nil && !errors.Is(perr, accesscontracts.ErrUnavailable) {
				h.clearOIDCCookie(w, oidcLinkCookie)
			}
			srverrors.WriteJSON(w, r, http.StatusUnauthorized, srverrors.CodeUnauthorized,
				"that username and password did not match an account")
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		case errors.Is(err, accesscontracts.ErrUnavailable):
			srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
		default:
			h.internal(w, r, "bind sign-in to account", err)
		}
		return
	}
	h.clearOIDCCookie(w, oidcLinkCookie)
	h.setRefreshCookie(w, r.Context(), tokens.RefreshToken)
	body := map[string]any{
		"status":    "bound",
		"principal": h.viewOfAccount(r.Context(), tokens.Account, false),
	}
	if link.Return != "" {
		body["return_to"] = link.Return
	}
	writeJSON(w, http.StatusOK, body)
}

func (h *Handler) peekOIDCLinkCookie(w http.ResponseWriter, r *http.Request) (oidcCookieLink, bool) {
	cookie, err := r.Cookie(oidcLinkCookie)
	if err != nil || cookie.Value == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"no sign-in is waiting to be linked; start again")
		return oidcCookieLink{}, false
	}
	var link oidcCookieLink
	if err := h.openCookiePayload(cookie.Value, &link); err != nil || link.Ticket == "" {
		h.clearOIDCCookie(w, oidcLinkCookie)
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"that sign-in could not be verified; start again")
		return oidcCookieLink{}, false
	}
	if h.now().Unix() > link.Expires {
		h.clearOIDCCookie(w, oidcLinkCookie)
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"that sign-in took too long; start again")
		return oidcCookieLink{}, false
	}
	return link, true
}

// --- OIDC Admin Providers ---

// flexScopes unmarshals either a JSON string ("openid profile email" or comma-separated)
// or a JSON []string so both legacy UI forms and API callers work cleanly.
type flexScopes []string

func (f *flexScopes) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*f = nil
		return nil
	}
	var arr []string
	if err := json.Unmarshal(data, &arr); err == nil {
		*f = arr
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	var out []string
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if part != "" {
			out = append(out, part)
		}
	}
	*f = out
	return nil
}

type oidcProviderWriteRequest struct {
	ID                 string            `json:"id"`
	DisplayName        string            `json:"display_name"`
	Issuer             string            `json:"issuer"`
	ClientID           string            `json:"client_id"`
	ClientSecret       string            `json:"client_secret"`
	Enabled            *bool             `json:"enabled"`
	Scopes             flexScopes        `json:"scopes"`
	Labels             map[string]string `json:"labels,omitempty"`
	GroupsClaim        string            `json:"groups_claim"`
	AllowedGroups      []string          `json:"allowed_groups"`
	AdminGroups        []string          `json:"admin_groups"`
	Registration       string            `json:"registration"`
	CAPEM              *string           `json:"ca_pem"`
	InsecureSkipVerify bool              `json:"insecure_skip_verify"`
}

func (r oidcProviderWriteRequest) toContract(idOverride string) accesscontracts.OIDCProviderInput {
	id := r.ID
	if idOverride != "" {
		id = idOverride
	}
	var caPEM string
	var caPEMSet bool
	if r.CAPEM != nil {
		caPEM = *r.CAPEM
		caPEMSet = true
	}
	return accesscontracts.OIDCProviderInput{
		ID:                 id,
		DisplayName:        r.DisplayName,
		Issuer:             r.Issuer,
		ClientID:           r.ClientID,
		ClientSecret:       r.ClientSecret,
		Enabled:            r.Enabled,
		Scopes:             []string(r.Scopes),
		Labels:             r.Labels,
		GroupsClaim:        r.GroupsClaim,
		AllowedGroups:      r.AllowedGroups,
		AdminGroups:        r.AdminGroups,
		Registration:       r.Registration,
		CAPEM:              caPEM,
		CAPEMSet:           caPEMSet,
		InsecureSkipVerify: r.InsecureSkipVerify,
	}
}

func (h *Handler) handleOIDCProviders(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if r.Method == http.MethodPost {
		var req oidcProviderWriteRequest
		if !decodeBody(w, r, &req) {
			return
		}
		v, err := h.Access.CreateOIDCProvider(r.Context(), actor.Account.ID, req.toContract(""))
		if err != nil {
			h.oidcAdminError(w, r, "create oidc provider", err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"provider": v})
		return
	}
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	all, err := h.Access.ListOIDCProviders(r.Context())
	if err != nil {
		h.internal(w, r, "list oidc providers", err)
		return
	}
	pos := make(map[string]int, len(all))
	for i, v := range all {
		pos[v.Source+":"+v.ID] = i
	}
	list, next, err := pageOf(all, func(v accesscontracts.OIDCProviderView) sortKey {
		key := v.Source + ":" + v.ID
		if v.Source == accesscontracts.OIDCSourceConfig || v.CreatedAt == nil {
			return sortKey{at: fmt.Sprintf("0%06d", pos[key]), id: key}
		}
		return sortKey{at: "1" + stampKey(*v.CreatedAt), id: key}
	}, false, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	defReg := "approval"
	if h.Settings != nil {
		if v := h.Settings.String(r.Context(), "identity.registration"); v != "" {
			defReg = v
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"providers":            list,
		"next_cursor":          next,
		"local_accounts":       h.Access.LocalAccountsEnabled(),
		"default_registration": defReg,
		"redirect_url":         h.oidcRedirectURL(r),
	})
}

func (h *Handler) handleOIDCProvider(w http.ResponseWriter, r *http.Request, actor *Actor) {
	id := r.PathValue("id")
	if r.Method == http.MethodDelete {
		if err := h.Access.DeleteOIDCProvider(r.Context(), actor.Account.ID, id); err != nil {
			h.oidcAdminError(w, r, "delete oidc provider", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
		return
	}
	var req oidcProviderWriteRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.ID != "" && req.ID != id {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "the id cannot change")
		return
	}
	v, err := h.Access.UpdateOIDCProvider(r.Context(), actor.Account.ID, req.toContract(id))
	if err != nil {
		h.oidcAdminError(w, r, "update oidc provider", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": v})
}

func (h *Handler) oidcAdminError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, accesscontracts.ErrInvalid):
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
	case errors.Is(err, accesscontracts.ErrNotFound):
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such provider")
	case errors.Is(err, accesscontracts.ErrOIDCReadOnly):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"this provider is defined by the server configuration; change it there")
	case errors.Is(err, accesscontracts.ErrConflict), errors.Is(err, accesscontracts.ErrOIDCLockout):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
	case errors.Is(err, accesscontracts.ErrUnavailable):
		srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
	default:
		h.internal(w, r, op, err)
	}
}

// --- Helpers ---

func (h *Handler) providerMetaMap(ctx context.Context) map[string]accesscontracts.OIDCProviderView {
	out := map[string]accesscontracts.OIDCProviderView{}
	if h.Access == nil {
		return out
	}
	if list, err := h.Access.ListOIDCProviders(ctx); err == nil {
		for _, p := range list {
			// Config providers appear first; do not let shadowed UI providers overwrite them.
			if _, exists := out[p.ID]; !exists {
				out[p.ID] = p
			}
		}
	}
	return out
}

func (h *Handler) oidcRedirectURL(r *http.Request) string {
	if h.BaseURL != "" {
		return strings.TrimRight(PublicBase(h.BaseURL, r), "/") + PathPrefix + "auth/oidc/callback"
	}
	scheme := "https"
	if !h.SecureCookies {
		scheme = "http"
	}
	return scheme + "://" + r.Host + PathPrefix + "auth/oidc/callback"
}

func (h *Handler) loginFailedAt(w http.ResponseWriter, r *http.Request, ret, reason string) {
	http.Redirect(w, r, consolePage(ret)+"#login_error="+url.QueryEscape(reason), http.StatusFound)
}

func (h *Handler) clearOIDCCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     PathPrefix + "auth/oidc/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) sealCookiePayload(v any) (string, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	return payload + "." + h.signCookiePayload(payload), nil
}

func (h *Handler) openCookiePayload(sealed string, dst any) error {
	payload, sig, ok := strings.Cut(sealed, ".")
	if !ok {
		return errors.New("malformed cookie payload")
	}
	if !hmac.Equal([]byte(sig), []byte(h.signCookiePayload(payload))) {
		return errors.New("cookie signature mismatch")
	}
	body, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, dst)
}

func (h *Handler) signCookiePayload(payload string) string {
	mac := hmac.New(sha256.New, h.cookieSigningKey())
	_, _ = mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func consoleReturnPath(raw string) string {
	if raw == "" || len(raw) > maxReturnPath || raw[0] != '/' ||
		strings.HasPrefix(raw, "//") || strings.ContainsAny(raw, "\\") {
		return ""
	}
	for _, c := range raw {
		if c < 0x20 || c == 0x7f {
			return ""
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" {
		return ""
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." || seg == "." {
			return ""
		}
	}
	out := u.EscapedPath()
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out
}

func consolePage(ret string) string {
	if ret == "" || ret == "/" {
		return PagePath
	}
	return strings.TrimSuffix(PagePath, "/") + ret
}
