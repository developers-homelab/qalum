package console

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
)

// oidclink.go is the branch AUTH-050 opens: an OIDC sign-in that resolves to
// nobody. The user is offered two paths -- create a new account, or bind this
// sign-in to an account they already have -- and picks one.
//
// It follows standard Git-forge OIDC account-linking flow: come back
// from the provider onto a page that says "we do not recognise this sign-in",
// with a form to claim an existing account and, where the deployment allows
// it, a button to make a new one.
//
// The link cookie is what carries the verified sign-in across that page. It is
// signed with the same key as the login transaction, so the browser holds it
// without being able to author one: whoever could forge it could bind any
// sign-in to any account.

const (
	oidcLinkCookie = "qalum_console_oidc_link"
	// oidcLinkTTL bounds the decision. Long enough to type a password, short
	// enough that a cookie left on a shared machine is not an open offer to
	// claim somebody's account.
	oidcLinkTTL = 10 * time.Minute
	// LinkPagePath is where the browser is sent to make the choice.
	//
	// A path, not a fragment: the console router is history-mode, so a
	// fragment route arrives at the tunnels page and the sign-in is dropped on
	// the floor -- which is what silently returned every first-time external
	// identity to the login page.
	//
	// And no query string. Keeping the issuer and subject out of the URL was
	// the point of the fragment, and it is worth keeping: they would otherwise
	// sit in every server and proxy access log. The page asks for them
	// instead, over the cookie it already holds -- see handleOIDCPending.
	LinkPagePath = PagePath + "link"
)

// oidcLink is the sealed pending sign-in.
type oidcLink struct {
	// Provider is the id of the provider the sign-in came through. Creating an
	// account asks it again, at that moment, what a new sign-in becomes: an
	// administrator who changes it between the callback and the click is
	// obeyed, not the setting that was current ten minutes ago.
	Provider      string `json:"pv,omitempty"`
	Issuer        string `json:"iss"`
	Subject       string `json:"sub"`
	Email         string `json:"em,omitempty"`
	EmailVerified bool   `json:"ev,omitempty"`
	DisplayName   string `json:"dn,omitempty"`
	GrantsAdmin   bool   `json:"ga,omitempty"`
	AdminManaged  bool   `json:"am,omitempty"`
	CanCreate     bool   `json:"cc"`
	Expires       int64  `json:"e"`
	// Return is the console route the login started from (AUTH-028), carried
	// through the create-or-bind choice so that finishing it lands there too.
	Return string `json:"r,omitempty"`
}

// offerLinkChoice seals the verified sign-in into a cookie and sends the
// browser to the page that asks what to do with it.
func (h *Handler) offerLinkChoice(w http.ResponseWriter, r *http.Request, providerID string, v *VerifiedIdentity, canCreate bool, ret string) {
	sealed, err := h.sealLink(oidcLink{
		Provider: providerID,
		Issuer:   v.Issuer, Subject: v.Subject,
		Email: v.Email, EmailVerified: v.EmailVerified,
		DisplayName: v.DisplayName, GrantsAdmin: v.GrantsAdmin, AdminManaged: v.AdminManaged, CanCreate: canCreate,
		Expires: h.now().Add(oidcLinkTTL).Unix(),
		Return:  ret,
	})
	if err != nil {
		h.internal(w, r, "seal pending sign-in", err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:  oidcLinkCookie,
		Value: sealed,
		// Scoped to the two endpoints that consume it, for the reason CN-015
		// scopes the refresh cookie: a cookie sent to every console request is
		// presentable by much more than the one thing that needs it.
		Path:     PathPrefix + "auth/oidc/",
		MaxAge:   int(oidcLinkTTL.Seconds()),
		HttpOnly: true,
		Secure:   h.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, LinkPagePath, http.StatusFound)
}

// handleOIDCPending describes the sign-in waiting to be linked, so the page can
// say which one it is asking about. It reads the same cookie the bind and
// create endpoints do, and does not consume it: this is a question, not a
// decision.
//
// It answers 404 when nothing is pending. The page needs to tell "you arrived
// here from a sign-in" apart from "you typed this address", and before this
// existed it could not: it read the identity from the query string and, with
// none, rendered a sentence with two holes in it and a bind form that could
// not work.
func (h *Handler) handleOIDCPending(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest, "")
		return
	}
	cookie, err := r.Cookie(oidcLinkCookie)
	if err != nil || cookie.Value == "" {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"no sign-in is waiting to be linked")
		return
	}
	link, err := h.openLink(cookie.Value)
	if err != nil || h.now().Unix() > link.Expires {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"no sign-in is waiting to be linked")
		return
	}
	body := map[string]any{
		"issuer":       link.Issuer,
		"subject":      link.Subject,
		"email":        link.Email,
		"display_name": link.DisplayName,
		"can_create":   link.CanCreate,
	}
	// The provider the sign-in came through, by the name the person just
	// clicked on the login page; the issuer is a URL they never chose. The
	// cookie names the provider itself, so no issuer lookup is needed. Absent
	// when the provider was removed since: the page falls back to the issuer.
	if name := h.providerLabel(link.Provider); name != "" {
		body["provider"] = name
	}
	writeJSON(w, http.StatusOK, body)
}

// handleOIDCCreate takes the "make me an account" branch (AUTH-052).
func (h *Handler) handleOIDCCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	link, ok := h.consumeLink(w, r)
	if !ok {
		return
	}
	p, err := h.Users.CreateFromOIDC(r.Context(), link.Provider,
		link.Issuer, link.Subject, link.DisplayName, link.Email, link.EmailVerified)
	switch {
	case errors.Is(err, identity.ErrAwaitingApproval):
		// AUTH-054: the account exists so an administrator has something to
		// act on. This is not a failure and the page says so.
		h.auditOIDCAccountCreated(r, p, link)
		writeJSON(w, http.StatusAccepted, map[string]interface{}{
			"status":  "pending_approval",
			"message": "your account was created and is waiting for an administrator to approve it",
		})
		return
	case errors.Is(err, identity.ErrRegistrationDisabled):
		h.auditOIDCRefused(r, link, "registration_disabled")
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, err.Error())
		return
	case errors.Is(err, identity.ErrIdentityTaken):
		h.auditOIDCRefused(r, link, "identity_taken")
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
		return
	case err != nil:
		h.internal(w, r, "create account from sign-in", err)
		return
	}
	h.auditOIDCAccountCreated(r, p, link)
	h.syncClaimRole(r.Context(), p, link.GrantsAdmin, link.AdminManaged)
	h.finishLinkedLogin(w, r, p, "created", link.Return)
}

type oidcBindRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// handleOIDCBind takes the "I already have an account" branch (AUTH-051). The
// password is what makes it self-authorising, which is why it works in all
// three registration modes (AUTH-053).
func (h *Handler) handleOIDCBind(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	link, ok := h.consumeLink(w, r)
	if !ok {
		return
	}
	var req oidcBindRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Username == "" || req.Password == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"username and password are required to claim an existing account")
		return
	}
	addr, _ := h.clientInfo(r)

	p, err := h.Users.BindToExisting(r.Context(), link.Issuer, link.Subject,
		req.Username, req.Password, addr)
	if err != nil && !errors.Is(err, identity.ErrUnavailable) {
		// A password checked and refused here is a failed login like one on
		// the form (AUD-006), with the provider sign-in it tried to claim.
		// It left no trace at all.
		_, trusted := h.clientInfo(r)
		h.Sessions.RecordLoginFailureVia(r.Context(), "", req.Username, bindFailureReason(err), addr, trusted,
			map[string]interface{}{"method": "oidc_bind", "provider": link.Provider, "issuer": link.Issuer, "subject": link.Subject})
	}
	switch {
	case errors.Is(err, identity.ErrIdentityTaken):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
		return
	case errors.Is(err, identity.ErrSuspended):
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
			"that account is not active")
		return
	case errors.Is(err, identity.ErrUnavailable):
		// The password could not be checked (ID-081). Not a wrong password.
		h.logger().Error("oidc bind: password check unavailable", "error", err)
		srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
		return
	case errors.Is(err, identity.ErrRateLimited):
		// ID-022 applies here as on the login form; say how long.
		srverrors.WriteWithRetry(w, r, http.StatusTooManyRequests, srverrors.CodeRateLimited, "",
			strconv.Itoa(identity.RetryAfterSeconds(err)))
		return
	case err != nil:
		// Wrong password and unknown account get the same answer, for the
		// reason ID-021 gives about the login form: telling them apart is a
		// way to enumerate accounts.
		srverrors.WriteJSON(w, r, http.StatusUnauthorized, srverrors.CodeUnauthorized,
			"that username and password did not match an account")
		return
	}
	h.auditAction(r.Context(), &Actor{Principal: p}, p, auditIdentityBound, map[string]interface{}{
		"issuer":  link.Issuer,
		"subject": link.Subject,
	})
	h.finishLinkedLogin(w, r, p, "bound", link.Return)
}

// finishLinkedLogin issues the session the browser came for.
func (h *Handler) finishLinkedLogin(w http.ResponseWriter, r *http.Request, p *identity.Principal, outcome, ret string) {
	addr, trusted := h.clientInfo(r)
	issued, err := h.Sessions.Login(r.Context(), p, SessionMeta{
		UserAgent:            r.UserAgent(),
		ClientAddress:        addr,
		ClientAddressTrusted: trusted,
	})
	if err != nil {
		if errors.Is(err, ErrSuspended) {
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
				"that account is suspended")
			return
		}
		h.internal(w, r, "sign in after linking", err)
		return
	}
	h.setRefreshCookie(w, issued)
	body := map[string]interface{}{
		"status":    outcome,
		"principal": viewOf(p),
	}
	// AUTH-028: the page the login started from, as a console route. The
	// page pushes it rather than the server redirecting, because this answer
	// is a fetch, not a navigation.
	if ret != "" {
		body["return_to"] = ret
	}
	writeJSON(w, http.StatusOK, body)
}

// consumeLink reads the pending sign-in and clears the cookie. It is one-shot:
// a link cookie that survived its use would let the same sign-in be bound
// twice, or bound after the first attempt was refused.
func (h *Handler) consumeLink(w http.ResponseWriter, r *http.Request) (oidcLink, bool) {
	cookie, err := r.Cookie(oidcLinkCookie)
	h.clearLinkCookie(w)
	if err != nil || cookie.Value == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"no sign-in is waiting to be linked; start again")
		return oidcLink{}, false
	}
	link, err := h.openLink(cookie.Value)
	if err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"that sign-in could not be verified; start again")
		return oidcLink{}, false
	}
	if h.now().Unix() > link.Expires {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"that sign-in took too long; start again")
		return oidcLink{}, false
	}
	if h.Users == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return oidcLink{}, false
	}
	return link, true
}

func (h *Handler) clearLinkCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     oidcLinkCookie,
		Value:    "",
		Path:     PathPrefix + "auth/oidc/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})
}

// sealLink and openLink reuse the transaction signer: same key, same shape,
// and one place to get the signing right.
func (h *Handler) sealLink(l oidcLink) (string, error) {
	body, err := json.Marshal(l)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	return payload + "." + h.signTxn(payload), nil
}

func (h *Handler) openLink(sealed string) (oidcLink, error) {
	payload, sig, ok := strings.Cut(sealed, ".")
	if !ok {
		return oidcLink{}, errors.New("console: malformed pending sign-in")
	}
	if !hmac.Equal([]byte(sig), []byte(h.signTxn(payload))) {
		return oidcLink{}, errors.New("console: pending sign-in signature mismatch")
	}
	body, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return oidcLink{}, err
	}
	var l oidcLink
	if err := json.Unmarshal(body, &l); err != nil {
		return oidcLink{}, err
	}
	if l.Issuer == "" || l.Subject == "" {
		return oidcLink{}, errors.New("console: incomplete pending sign-in")
	}
	return l, nil
}

// syncClaimRole applies the admin claim of ID-043 as a role grant (AUTH-070).
//
// Only a grant the claim itself made follows the claim. A role an
// administrator or the seed granted is not the claim's to give or take: an
// admin promoted by hand must not lose the role at the next OIDC sign-in, least
// of all on a deployment that defines no admin claim at all.
//
// Losing the claim revokes a claim-granted role, because ID-043 puts the
// condition on every authentication and a promotion that only ever went one
// way would outlive the entitlement that caused it.
func (h *Handler) syncClaimRole(ctx context.Context, principal *identity.Principal, grants, managed bool) {
	if h.Roles == nil || !(h.AdminClaimConfigured || managed) {
		return
	}
	var (
		changed bool
		event   string
		err     error
	)
	if grants {
		changed, err = h.Roles.GrantRoleFromClaim(ctx, principal.ID, identity.RoleAdmin)
		event = auditRoleGranted
	} else {
		changed, err = h.Roles.RevokeRoleFromClaim(ctx, principal.ID, identity.RoleAdmin)
		event = auditRoleRevoked
	}
	if err != nil {
		h.logger().Error("admin claim not applied", "error", err, "principal_id", principal.ID)
		return
	}
	if changed {
		// The claim's value is not recorded, only that the claim did this.
		h.auditAction(ctx, nil, principal, event, map[string]interface{}{
			"role": identity.RoleAdmin, "source": "claim",
		})
	}
}

// auditOIDCAccountCreated records an account made from a provider sign-in
// (AUD-005: principal creation). The person signing in made it, so they are
// the actor; status says whether it is waiting for approval. Neither branch
// was recorded before: an account could come into existence, or join the
// approval queue, with nothing in the trail.
func (h *Handler) auditOIDCAccountCreated(r *http.Request, p *identity.Principal, link oidcLink) {
	if p == nil {
		return
	}
	addr, trusted := h.clientInfo(r)
	h.auditAction(r.Context(), &Actor{Principal: p}, p, auditPrincipalCreated, map[string]interface{}{
		"source":          "oidc",
		"provider":        link.Provider,
		"issuer":          link.Issuer,
		"subject":         link.Subject,
		"status":          string(p.Status),
		"client_address":  addr,
		"address_trusted": trusted,
	})
}

// auditOIDCRefused records a provider sign-in refused an account: the
// deployment registers nobody new, or the sign-in is already somebody's.
func (h *Handler) auditOIDCRefused(r *http.Request, link oidcLink, reason string) {
	if h.Sessions == nil {
		return
	}
	addr, trusted := h.clientInfo(r)
	h.Sessions.RecordLoginFailureVia(r.Context(), "", "", reason, addr, trusted, map[string]interface{}{
		"method": "oidc_create", "provider": link.Provider, "issuer": link.Issuer, "subject": link.Subject,
	})
}

// bindFailureReason is loginFailureReason for the bind branch, which has one
// refusal of its own: the sign-in is already linked to another account.
func bindFailureReason(err error) string {
	if errors.Is(err, identity.ErrIdentityTaken) {
		return "identity_taken"
	}
	return loginFailureReason(err)
}
