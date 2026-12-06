package console

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server/devicekey"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
)

// oidc.go is the browser half of CN-018: the OIDC authorization code flow.
//
// The console owns the browser mechanics -- the state and nonce, the cookie
// that carries them across the redirect, where the user lands afterwards. It
// does not touch tokens: the code goes to the identity layer, which verifies
// the ID token (ID-046) and resolves the principal (ID-040..043), and the
// console gets back a person or a refusal. That boundary is why this file has
// no OAuth library in it.
//
// The CLI's login path is deliberately not reused (CN-018): it exists to
// register a device key for a machine, and console session issuance does not
// belong in code paths built for that.

// OIDCProviderInfo is what the login page needs to draw a button.
type OIDCProviderInfo struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// OIDCLogin is the identity layer's side of the authorization code flow.
type OIDCLogin interface {
	// Providers lists the configured providers, or nothing when none are.
	Providers() []OIDCProviderInfo
	// AuthCodeURL builds the URL to send the browser to. The verifier is the
	// PKCE secret; the console keeps it in the transaction cookie and hands it
	// back on exchange.
	AuthCodeURL(ctx context.Context, providerID, redirectURL, state, nonce, verifier string) (string, error)
	// Exchange trades the code for a verified identity. Everything that can
	// refuse the sign-in itself -- signature, audience, nonce, claim
	// conditions -- refuses here.
	//
	// It returns an identity and not a user, because those are different
	// things (AUTH-040): the provider proved which `(issuer, subject)` this
	// is, and who that is on this deployment is a question only qalum can
	// answer.
	Exchange(ctx context.Context, providerID, redirectURL, code, nonce, verifier string) (*VerifiedIdentity, error)
}

// VerifiedIdentity is what a provider proved. The display claims come with it
// so the create branch has a name to use, and email_verified comes with the
// address for the reason ID-011 gives.
type VerifiedIdentity struct {
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	DisplayName   string
	// GrantsAdmin reports whether the configured admin claim matched
	// (ID-043). It is a claim about this sign-in, not a decision: what the
	// deployment does with it is to grant the admin role, and it is
	// re-evaluated on every authentication so that losing the claim loses the
	// role without an administrator having to notice.
	GrantsAdmin bool
	// AdminManaged reports that the provider's own admin groups decide the
	// admin role, so a sign-in that grants nothing must withdraw a role the
	// groups once granted, even where no deployment-wide admin claim exists.
	AdminManaged bool
}

// oidcTxnCookie carries the transaction across the redirect. Signed, because
// the browser holds it and the state check is worthless if the browser can
// choose what it is compared against.
const oidcTxnCookie = "qalum_console_oidc"

// oidcTxnTTL bounds how long a login may take. Long enough to enter a password
// and a second factor at the IdP; short enough that a cookie left on a shared
// machine is not a standing invitation.
const oidcTxnTTL = 10 * time.Minute

// oidcTxn is what the callback needs to remember from the start request.
type oidcTxn struct {
	Provider string `json:"p"`
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Expires  int64  `json:"e"`
	// Return is the console page the login started from (AUTH-028), as a
	// route path checked by consoleReturnPath. It rides in the sealed cookie,
	// so nobody but this server sets it and it never reaches the IdP.
	Return string `json:"r,omitempty"`
}

// handleOIDCMethods tells the login page what it may offer (CD-004 in spirit:
// the client should not have to guess which methods exist).
func (h *Handler) handleOIDCMethods(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	providers := []OIDCProviderInfo{}
	if h.OIDC != nil {
		providers = h.OIDC.Providers()
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"local_accounts": h.Local != nil,
		"providers":      providers,
	})
}

// handleOIDCStart begins a login: mint state, nonce and a PKCE verifier, put
// them in the signed cookie, and redirect.
func (h *Handler) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	// Providers can be added and removed while the server runs, so "none" is a
	// state this answers per request, not a fact fixed at startup.
	if h.OIDC == nil || len(h.OIDC.Providers()) == 0 {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"no identity provider is configured on this deployment")
		return
	}
	provider := r.URL.Query().Get("provider")
	if provider == "" {
		// One configured provider is the common case, and making the page pass
		// its id back would be ceremony.
		if list := h.OIDC.Providers(); len(list) == 1 {
			provider = list[0].ID
		}
	}
	if provider == "" {
		badParam(w, r, "provider", "required when more than one provider is configured")
		return
	}
	if !h.knownProvider(provider) {
		// Named rather than reflected back: the value goes nowhere near the
		// response, so a bad id cannot be turned into an open redirect.
		badParam(w, r, "provider", "unknown provider")
		return
	}

	state, err := randomID()
	if err != nil {
		h.internal(w, r, "oidc start", err)
		return
	}
	nonce, err := randomID()
	if err != nil {
		h.internal(w, r, "oidc start", err)
		return
	}
	verifier, err := randomVerifier()
	if err != nil {
		h.internal(w, r, "oidc start", err)
		return
	}
	txn := oidcTxn{
		Provider: provider,
		State:    state,
		Nonce:    nonce,
		Verifier: verifier,
		Expires:  h.now().Add(oidcTxnTTL).Unix(),
		// AUTH-028: where to come back to. Anything that is not a plain
		// console route is dropped, not refused: the login still works and
		// lands on the console's front page.
		Return: consoleReturnPath(r.URL.Query().Get("return")),
	}
	sealed, err := h.sealTxn(txn)
	if err != nil {
		h.internal(w, r, "oidc start", err)
		return
	}
	authURL, err := h.OIDC.AuthCodeURL(r.Context(), provider, h.oidcRedirectURL(r), state, nonce, verifier)
	if err != nil {
		// A provider that cannot be discovered is an operator problem, not a
		// user one: the cause goes to the log and the user gets a sentence
		// they can act on. It is reported back on the login page rather than
		// as a 500, because the user is mid-login and the page is where they
		// can try the other method.
		h.logger().Error("console oidc start failed", "provider", provider, "error", err)
		h.loginFailed(w, r, "the identity provider could not be reached")
		return
	}
	if !strings.HasPrefix(authURL, "http://") && !strings.HasPrefix(authURL, "https://") {
		// Belt and braces for the shape of the failure this replaced: a
		// relative authorization URL would send the browser to a path on this
		// host, which answers 404 and explains nothing.
		h.logger().Error("console oidc start produced a relative authorization URL",
			"provider", provider, "url", authURL)
		h.loginFailed(w, r, "the identity provider could not be reached")
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     oidcTxnCookie,
		Value:    sealed,
		Path:     PathPrefix + "auth/oidc/",
		MaxAge:   int(oidcTxnTTL.Seconds()),
		HttpOnly: true,
		Secure:   h.SecureCookies,
		// Lax, not Strict: the callback arrives as a top-level navigation from
		// the provider, and Strict would withhold the cookie exactly then.
		// Lax still withholds it from cross-site subresource requests, and the
		// state check is what actually binds the callback to this browser.
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, authURL, http.StatusFound)
}

// handleOIDCCallback completes a login and lands the browser on the console.
func (h *Handler) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	if h.OIDC == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	cookie, err := r.Cookie(oidcTxnCookie)
	// The transaction has served its purpose either way, and the cookie is
	// cleared here rather than in a defer: every path below writes a response,
	// and a Set-Cookie added after the headers are out is dropped -- which is
	// how a one-shot cookie quietly becomes a lasting one.
	h.clearOIDCCookie(w)
	if err != nil || cookie.Value == "" {
		h.oidcLoginFailed(w, r, "", "", "no_transaction", "no login in progress")
		return
	}
	txn, err := h.openTxn(cookie.Value)
	if err != nil {
		h.oidcLoginFailed(w, r, "", "", "invalid_transaction", "this login could not be verified")
		return
	}
	if h.now().Unix() > txn.Expires {
		h.oidcLoginFailed(w, r, txn.Provider, txn.Return, "expired", "this login took too long; start again")
		return
	}
	q := r.URL.Query()
	if errCode := q.Get("error"); errCode != "" {
		// The provider refused or the user cancelled. Reported as itself, not
		// as a server fault.
		h.oidcLoginFailed(w, r, txn.Provider, txn.Return, "provider_refused", "the identity provider refused this sign-in")
		return
	}
	// The state check is the CSRF defence for the callback: without it, a
	// third party could hand this browser a code of their own choosing and log
	// it into an account it did not ask for.
	if !hmac.Equal([]byte(q.Get("state")), []byte(txn.State)) {
		h.oidcLoginFailed(w, r, txn.Provider, txn.Return, "state_mismatch", "this login could not be verified")
		return
	}
	code := q.Get("code")
	if code == "" {
		h.oidcLoginFailed(w, r, txn.Provider, txn.Return, "no_code", "the identity provider returned no code")
		return
	}

	verified, err := h.OIDC.Exchange(r.Context(), txn.Provider, h.oidcRedirectURL(r), code, txn.Nonce, txn.Verifier)
	if err != nil {
		h.logger().Warn("console oidc login refused", "provider", txn.Provider, "error", err)
		h.oidcLoginFailed(w, r, txn.Provider, txn.Return, "token_rejected", "this sign-in was not accepted")
		return
	}

	// AUTH-040 and AUTH-050: the sign-in is evidence about an identity, not an
	// instruction to make an account. Either it resolves to somebody, or the
	// browser is offered the two paths.
	if h.Users == nil {
		h.internal(w, r, "oidc login", errors.New("console: no user service wired"))
		return
	}
	res, err := h.Users.ResolveOIDC(r.Context(), txn.Provider, verified.Issuer, verified.Subject)
	if err != nil {
		switch {
		case errors.Is(err, identity.ErrAwaitingApproval):
			h.oidcLoginFailed(w, r, txn.Provider, txn.Return, "pending_approval", "this account is waiting for an administrator to approve it")
		case errors.Is(err, identity.ErrSuspended):
			h.oidcLoginFailed(w, r, txn.Provider, txn.Return, "suspended", "this account is suspended")
		default:
			h.internal(w, r, "resolve sign-in", err)
		}
		return
	}
	if res.NeedsChoice {
		h.offerLinkChoice(w, r, txn.Provider, verified, res.CanCreate, txn.Return)
		return
	}
	p := res.Principal
	// ID-043: the admin claim is evaluated on every authentication, not only
	// the first. Somebody who loses the claim loses the role on their next
	// login rather than keeping it until an administrator notices.
	h.syncClaimRole(r.Context(), p, verified.GrantsAdmin, verified.AdminManaged)

	addr, trusted := h.clientInfo(r)
	issued, err := h.Sessions.Login(r.Context(), p, SessionMeta{
		UserAgent:            r.UserAgent(),
		ClientAddress:        addr,
		ClientAddressTrusted: trusted,
	})
	if err != nil {
		if errors.Is(err, ErrSuspended) {
			h.oidcLoginFailed(w, r, txn.Provider, txn.Return, "suspended", "this account is suspended")
			return
		}
		h.internal(w, r, "oidc login", err)
		return
	}
	h.setRefreshCookie(w, issued)
	// The access token is not put in the URL or in a cookie (CN-015): the app
	// asks the refresh endpoint for one as soon as it loads, which is the same
	// path a reload takes. AUTH-028: it loads on the page the login started
	// from -- a device approval, most importantly, whose handle would
	// otherwise be lost on the way through the IdP.
	http.Redirect(w, r, consolePage(txn.Return), http.StatusFound)
}

// loginFailed sends the browser back to the login page with a reason it can
// display. The reason travels in the fragment, so it never reaches a server
// log or a proxy access log on the way.
func (h *Handler) loginFailed(w http.ResponseWriter, r *http.Request, reason string) {
	h.loginFailedAt(w, r, "", reason)
}

// loginFailedAt is loginFailed for a login that knows where it started: the
// sign-in page appears on that page, so trying again returns there too.
func (h *Handler) loginFailedAt(w http.ResponseWriter, r *http.Request, ret, reason string) {
	http.Redirect(w, r, consolePage(ret)+"#login_error="+url.QueryEscape(reason), http.StatusFound)
}

// oidcLoginFailed is a sign-in through a provider that did not get in. It is
// audited like a wrong password (AUD-006, CN-020): a run of refused tokens or
// forged callbacks is the same signal as a run of bad passwords, and used to
// leave no trace at all. provider is empty when the login's own transaction
// could not be read. reason is the code the trail records, as the password
// form's are; message is the sentence the login page shows.
func (h *Handler) oidcLoginFailed(w http.ResponseWriter, r *http.Request, provider, ret, reason, message string) {
	if h.Sessions != nil {
		addr, trusted := h.clientInfo(r)
		h.Sessions.RecordLoginFailureVia(r.Context(), "", "", reason, addr, trusted,
			map[string]interface{}{"method": "oidc", "provider": provider})
	}
	h.loginFailedAt(w, r, ret, message)
}

// maxReturnPath bounds the page a login returns to. A login URL's handle is
// 43 characters; nothing the console routes to needs more than this.
const maxReturnPath = 1024

// consoleReturnPath accepts the console route a login started from (AUTH-028)
// and returns it in a form that can only lead back into the console, or "" for
// anything else. The route is relative to the console's base, as the router
// reports it ("/devices/approve?handle=..."), so the redirect it produces is
// always PagePath followed by it: same origin, under /console/, whatever the
// input. The checks below are about keeping it a plain route -- no scheme, no
// authority, no backslash a browser might read as a slash, no climbing out
// with "..", no control characters.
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

// consolePage is the address of a console route: the front page when ret is
// empty, PagePath followed by the route otherwise.
func consolePage(ret string) string {
	if ret == "" || ret == "/" {
		return PagePath
	}
	return strings.TrimSuffix(PagePath, "/") + ret
}

func (h *Handler) knownProvider(id string) bool {
	for _, p := range h.OIDC.Providers() {
		if p.ID == id {
			return true
		}
	}
	return false
}

// providerLabel is the name the login page shows for a provider, or "" when it
// is not offered any more -- including when no provider is configured at all
// now, which a link cookie sealed before a restart can still meet.
func (h *Handler) providerLabel(id string) string {
	if h.OIDC == nil {
		return ""
	}
	for _, p := range h.OIDC.Providers() {
		if p.ID == id {
			return p.Label
		}
	}
	return ""
}

// oidcRedirectURL is the callback address, derived from the request rather than
// configured twice. It must match what the start request used, because the
// provider checks it on exchange.
func (h *Handler) oidcRedirectURL(r *http.Request) string {
	if h.BaseURL != "" {
		return strings.TrimRight(devicekey.PublicBase(h.BaseURL, r), "/") + PathPrefix + "auth/oidc/callback"
	}
	scheme := "https"
	if !h.SecureCookies {
		// The one place the cookie policy doubles as a deployment hint: a
		// loopback development server is the documented http exception.
		scheme = "http"
	}
	return scheme + "://" + r.Host + PathPrefix + "auth/oidc/callback"
}

func (h *Handler) clearOIDCCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     oidcTxnCookie,
		Value:    "",
		Path:     PathPrefix + "auth/oidc/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})
}

// --- transaction sealing ---

// sealTxn signs the transaction so the browser can hold it without being able
// to author one. The key is the persisted console signing key, so a restart
// mid-login does not invalidate it (CN-017).
func (h *Handler) sealTxn(txn oidcTxn) (string, error) {
	body, err := json.Marshal(txn)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	return payload + "." + h.signTxn(payload), nil
}

func (h *Handler) openTxn(sealed string) (oidcTxn, error) {
	payload, sig, ok := strings.Cut(sealed, ".")
	if !ok {
		return oidcTxn{}, errors.New("console: malformed transaction")
	}
	if !hmac.Equal([]byte(sig), []byte(h.signTxn(payload))) {
		return oidcTxn{}, errors.New("console: transaction signature mismatch")
	}
	body, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return oidcTxn{}, err
	}
	var txn oidcTxn
	if err := json.Unmarshal(body, &txn); err != nil {
		return oidcTxn{}, err
	}
	if txn.Provider == "" || txn.State == "" || txn.Nonce == "" {
		return oidcTxn{}, errors.New("console: incomplete transaction")
	}
	return txn, nil
}

func (h *Handler) signTxn(payload string) string {
	mac := hmac.New(sha256.New, h.txnKey())
	_, _ = mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// txnKey is the signing key for the transaction cookie. It falls back to the
// token issuer's key so a deployment cannot end up signing with nothing.
func (h *Handler) txnKey() []byte {
	if len(h.TxnKey) >= 32 {
		return h.TxnKey
	}
	if h.Sessions != nil && h.Sessions.tokens != nil {
		return h.Sessions.tokens.key
	}
	return nil
}

func (h *Handler) now() time.Time {
	if h.Sessions != nil && h.Sessions.now != nil {
		return h.Sessions.now()
	}
	return time.Now()
}

// randomVerifier returns a PKCE code verifier: 32 random bytes, base64url.
func randomVerifier() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
