//go:build integration

package console

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/sqlitestore"
)

// oidc_test.go covers the browser half of CN-018: the state that binds a
// callback to the browser that started it, the transaction cookie, and what
// each refusal does to the user.
//
// Token verification is not here. The console hands the code to the identity
// layer and gets a principal or an error; the signature, audience and nonce
// checks are internal/identity/oidc's, tested against a real fake IdP there.
// Splitting it this way is the point of the interface: this file can test the
// things a real IdP makes hard to provoke, like a mismatched state.

// fakeOIDC stands in for the identity layer.
type fakeOIDC struct {
	providers []OIDCProviderInfo
	// verified is what a successful Exchange proved. It is an identity and
	// not a user (AUTH-040): who that is on this deployment is resolved
	// afterwards, against qalum's own tables.
	verified *VerifiedIdentity
	// err is returned by Exchange instead, when set.
	err error
	// seen records what Exchange was called with, so the test can check that
	// the nonce and verifier survived the redirect.
	seenCode, seenNonce, seenVerifier, seenRedirect string
	// authURL is where the browser is told to go.
	authURL string
	// authURLErr makes AuthCodeURL fail, standing in for a provider whose
	// discovery document cannot be fetched.
	authURLErr error
	// seenState is the state the start request put in the auth URL.
	seenState string
}

func (f *fakeOIDC) Providers() []OIDCProviderInfo { return f.providers }

func (f *fakeOIDC) AuthCodeURL(_ context.Context, providerID, redirectURL, state, nonce, verifier string) (string, error) {
	if f.authURLErr != nil {
		return "", f.authURLErr
	}
	f.seenState = state
	f.seenNonce = nonce
	f.seenVerifier = verifier
	f.seenRedirect = redirectURL
	if f.authURL != "" {
		return f.authURL, nil
	}
	return "https://idp.example.com/authorize?provider=" + url.QueryEscape(providerID) +
		"&state=" + url.QueryEscape(state), nil
}

func (f *fakeOIDC) Exchange(_ context.Context, _, redirectURL, code, nonce, verifier string) (*VerifiedIdentity, error) {
	f.seenCode, f.seenNonce, f.seenVerifier, f.seenRedirect = code, nonce, verifier, redirectURL
	if f.err != nil {
		return nil, f.err
	}
	return f.verified, nil
}

type oidcHarness struct {
	*apiHarness
	oidc       *fakeOIDC
	users      *identity.UserService
	identities *sqlitestore.IdentityStore
	handler    *Handler
}

func newOIDCHarness(t *testing.T, provider *fakeOIDC) *oidcHarness {
	return newOIDCHarnessWithMode(t, provider, identity.RegistrationApproval)
}

func newOIDCHarnessWithMode(t *testing.T, provider *fakeOIDC, mode identity.RegistrationMode) *oidcHarness {
	t.Helper()
	a := newAPIHarness(t)
	identities := sqlitestore.NewIdentityStore(a.db.Ent)
	users := &identity.UserService{
		Principals: a.principals,
		Identities: identities,
		Roles:      sqlitestore.NewRoleStore(a.db.Ent),
		Passwords:  a.accounts,
		Mode:       mode,
	}
	handler := &Handler{
		Sessions:    a.svc,
		Local:       a.accounts,
		Logger:      discardLogger(),
		OIDC:        provider,
		BaseURL:     "https://control.example.com",
		Users:       users,
		Identities:  identities,
		Roles:       sqlitestore.NewRoleStore(a.db.Ent),
		Permissions: sqlitestore.NewPermissions(a.db.Ent),
	}
	srv := httptest.NewServer(handler.Routes())
	t.Cleanup(srv.Close)
	a.srv = srv
	return &oidcHarness{apiHarness: a, oidc: provider, users: users, identities: identities, handler: handler}
}

// bind attaches a verified sign-in to a principal, standing in for a link the
// user completed on an earlier visit.
func (h *oidcHarness) bind(t *testing.T, principalID string, v *VerifiedIdentity) {
	t.Helper()
	if err := h.users.BindToSelf(context.Background(), principalID,
		v.Issuer, v.Subject, v.Email, v.EmailVerified); err != nil {
		t.Fatalf("BindToSelf: %v", err)
	}
}

func linkCookie(t *testing.T, resp *http.Response) *http.Cookie {
	t.Helper()
	for _, c := range resp.Cookies() {
		if c.Name == oidcLinkCookie {
			return c
		}
	}
	t.Fatalf("no %s cookie in the response", oidcLinkCookie)
	return nil
}

// noRedirect follows nothing, so a test can inspect the redirect itself.
func (h *oidcHarness) noRedirect(t *testing.T, path string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, h.srv.URL+path, nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func txnCookie(t *testing.T, resp *http.Response) *http.Cookie {
	t.Helper()
	for _, c := range resp.Cookies() {
		if c.Name == oidcTxnCookie {
			return c
		}
	}
	t.Fatalf("no %s cookie in the response", oidcTxnCookie)
	return nil
}

func aPrincipal(id, subject string) *identity.Principal {
	return &identity.Principal{
		ID: id, DisplayName: subject, Status: identity.StatusActive,
	}
}

func aVerifiedIdentity(subject string) *VerifiedIdentity {
	return &VerifiedIdentity{
		Issuer: "https://idp.example.com", Subject: subject,
		DisplayName: subject, Email: subject + "@example.com", EmailVerified: true,
	}
}

// --- discovery ---

// The login page has to know what to offer, so it asks rather than guessing.
func TestMethodsReportsWhatTheDeploymentOffers(t *testing.T) {
	h := newOIDCHarness(t, &fakeOIDC{providers: []OIDCProviderInfo{
		{ID: "keycloak", Label: "Corporate SSO"},
	}})

	body := decode(t, h.get(t, PathPrefix+"auth/methods"))
	if body["local_accounts"] != true {
		t.Errorf("local_accounts = %v, want true", body["local_accounts"])
	}
	providers, _ := body["providers"].([]interface{})
	if len(providers) != 1 {
		t.Fatalf("providers = %v", body["providers"])
	}
	first := providers[0].(map[string]interface{})
	if first["id"] != "keycloak" || first["label"] != "Corporate SSO" {
		t.Fatalf("provider = %v", first)
	}
}

func TestMethodsOnADeploymentWithNoProvider(t *testing.T) {
	a := newAPIHarness(t)
	handler := &Handler{Sessions: a.svc, Local: a.accounts, Logger: discardLogger()}
	srv := httptest.NewServer(handler.Routes())
	t.Cleanup(srv.Close)
	a.srv = srv

	body := decode(t, a.get(t, PathPrefix+"auth/methods"))
	if body["local_accounts"] != true {
		t.Error("local accounts should be offered")
	}
	if providers, _ := body["providers"].([]interface{}); len(providers) != 0 {
		t.Errorf("providers = %v, want none", providers)
	}
	// And the flow itself is not there to be started.
	if resp := a.get(t, PathPrefix+"auth/oidc/start"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("start with no provider = %d, want 404", resp.StatusCode)
	}
}

// --- start ---

func TestStartRedirectsWithASealedTransaction(t *testing.T) {
	provider := &fakeOIDC{providers: []OIDCProviderInfo{{ID: "keycloak", Label: "SSO"}}}
	h := newOIDCHarness(t, provider)

	resp := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak")
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if !strings.HasPrefix(loc, "https://idp.example.com/authorize") {
		t.Fatalf("Location = %q", loc)
	}
	if provider.seenState == "" || provider.seenNonce == "" || provider.seenVerifier == "" {
		t.Fatalf("state/nonce/verifier = %q/%q/%q; all three are required",
			provider.seenState, provider.seenNonce, provider.seenVerifier)
	}
	// The callback address the provider is told to use must be the one the
	// callback is actually served on, or the exchange fails at the IdP.
	if provider.seenRedirect != "https://control.example.com"+PathPrefix+"auth/oidc/callback" {
		t.Fatalf("redirect URL = %q", provider.seenRedirect)
	}

	c := txnCookie(t, resp)
	if !c.HttpOnly {
		t.Error("the transaction cookie is readable from script")
	}
	if c.SameSite != http.SameSiteLaxMode {
		// Strict would withhold the cookie on the callback navigation, which
		// arrives from the provider.
		t.Errorf("SameSite = %v, want Lax", c.SameSite)
	}
	if !strings.HasPrefix(c.Path, PathPrefix+"auth/oidc/") {
		t.Errorf("cookie path = %q, want it scoped to the flow", c.Path)
	}
	// Signed: the state is only worth checking if the browser cannot author
	// the value it is checked against.
	if !strings.Contains(c.Value, ".") {
		t.Errorf("the transaction cookie carries no signature: %q", c.Value)
	}
	if strings.Contains(c.Value, provider.seenVerifier) {
		t.Error("the PKCE verifier is in the cookie in the clear")
	}
}

// One provider is the common case, and making the page name it would be
// ceremony. Several providers is a choice the page has to make.
func TestStartWithoutAProviderWhenThereIsOnlyOne(t *testing.T) {
	h := newOIDCHarness(t, &fakeOIDC{providers: []OIDCProviderInfo{{ID: "only", Label: "Only"}}})
	if resp := h.noRedirect(t, PathPrefix+"auth/oidc/start"); resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}

	two := newOIDCHarness(t, &fakeOIDC{providers: []OIDCProviderInfo{
		{ID: "a", Label: "A"}, {ID: "b", Label: "B"},
	}})
	resp := two.noRedirect(t, PathPrefix+"auth/oidc/start")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("ambiguous start = %d, want 400", resp.StatusCode)
	}
}

func TestStartRefusesAnUnknownProvider(t *testing.T) {
	h := newOIDCHarness(t, &fakeOIDC{providers: []OIDCProviderInfo{{ID: "keycloak"}}})

	resp := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=evil")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	// The value must not come back: an unknown provider that is echoed into a
	// redirect is an open redirect.
	if loc := resp.Header.Get("Location"); loc != "" {
		t.Fatalf("an unknown provider produced a redirect to %q", loc)
	}
}

// --- callback ---

func TestASuccessfulCallbackOpensASession(t *testing.T) {
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("alice"),
	}
	h := newOIDCHarness(t, provider)
	// The user exists and this sign-in is already bound to it, which is the
	// case AUTH-050 calls "resolves to somebody".
	p := aPrincipal("pr-1", "alice")
	if err := h.principals.CreatePrincipal(context.Background(), p); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	h.bind(t, p.ID, provider.verified)

	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak")
	txn := txnCookie(t, start)

	cb := h.noRedirect(t,
		PathPrefix+"auth/oidc/callback?code=the-code&state="+url.QueryEscape(provider.seenState), txn)
	if cb.StatusCode != http.StatusFound {
		t.Fatalf("callback = %d, want 302", cb.StatusCode)
	}
	if loc := cb.Header.Get("Location"); loc != PagePath {
		t.Fatalf("Location = %q, want the console page", loc)
	}
	// The nonce and verifier from the start request reached the exchange.
	if provider.seenCode != "the-code" {
		t.Errorf("code = %q", provider.seenCode)
	}
	if provider.seenNonce == "" || provider.seenVerifier == "" {
		t.Error("the nonce or verifier did not survive the redirect")
	}

	// A refresh cookie, and no access token in the URL or in a cookie
	// (CN-015): the app asks for one as soon as it loads.
	refresh := refreshCookie(t, cb)
	if refresh.Value == "" || !refresh.HttpOnly {
		t.Fatalf("refresh cookie = %+v", refresh)
	}
	if strings.Contains(cb.Header.Get("Location"), "token") {
		t.Error("a token was put in the redirect URL")
	}
	// The transaction cookie is spent.
	if c := txnCookie(t, cb); c.MaxAge >= 0 {
		t.Errorf("the transaction cookie was left in place (MaxAge=%d)", c.MaxAge)
	}

	// And the session works.
	body := decode(t, h.post(t, PathPrefix+"auth/refresh", "", withCookie(refresh.Value)))
	if body["access_token"] == nil {
		t.Fatalf("the session does not refresh: %v", body)
	}
}

// The state check is the CSRF defence for the callback. Without it a third
// party could hand this browser a code and log it into an account it never
// asked for.
func TestACallbackWithTheWrongStateIsRefused(t *testing.T) {
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("alice"),
	}
	h := newOIDCHarness(t, provider)
	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak")
	txn := txnCookie(t, start)

	for name, state := range map[string]string{
		"someone else state": "not-the-state",
		"empty":              "",
	} {
		cb := h.noRedirect(t, PathPrefix+"auth/oidc/callback?code=c&state="+url.QueryEscape(state), txn)
		if cb.StatusCode != http.StatusFound {
			t.Fatalf("%s: status = %d, want a redirect back to login", name, cb.StatusCode)
		}
		loc := cb.Header.Get("Location")
		if !strings.Contains(loc, "login_error") {
			t.Errorf("%s: Location = %q, want a login error", name, loc)
		}
		for _, c := range cb.Cookies() {
			if c.Name == refreshCookieName && c.Value != "" {
				t.Fatalf("%s: a session was opened anyway", name)
			}
		}
	}
}

func TestACallbackWithNoTransactionIsRefused(t *testing.T) {
	h := newOIDCHarness(t, &fakeOIDC{providers: []OIDCProviderInfo{{ID: "keycloak"}}})

	cb := h.noRedirect(t, PathPrefix+"auth/oidc/callback?code=c&state=s")
	if cb.StatusCode != http.StatusFound {
		t.Fatalf("status = %d", cb.StatusCode)
	}
	if !strings.Contains(cb.Header.Get("Location"), "login_error") {
		t.Errorf("Location = %q", cb.Header.Get("Location"))
	}
}

// A forged or tampered cookie must not be usable: the signature is what makes
// the state check mean anything.
func TestATamperedTransactionIsRefused(t *testing.T) {
	provider := &fakeOIDC{providers: []OIDCProviderInfo{{ID: "keycloak"}}}
	h := newOIDCHarness(t, provider)
	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak")
	txn := txnCookie(t, start)

	for name, value := range map[string]string{
		"no signature":  strings.Split(txn.Value, ".")[0],
		"bad signature": strings.Split(txn.Value, ".")[0] + ".AAAA",
		"garbage":       "not-a-transaction",
		"empty":         "",
	} {
		provider.seenCode = ""
		cb := h.noRedirect(t,
			PathPrefix+"auth/oidc/callback?code=c&state="+url.QueryEscape(provider.seenState),
			&http.Cookie{Name: oidcTxnCookie, Value: value})
		if cb.StatusCode == http.StatusOK {
			t.Fatalf("%s: the callback succeeded", name)
		}
		// The refusal has to happen before the exchange. Checking only that no
		// session came out would pass for the wrong reason: an unsigned
		// transaction would still reach the provider, and a forged one whose
		// state happens to match would be a login.
		if provider.seenCode != "" {
			t.Fatalf("%s: a tampered transaction reached the exchange", name)
		}
		if !strings.Contains(cb.Header.Get("Location"), "login_error") {
			t.Errorf("%s: Location = %q, want a login error", name, cb.Header.Get("Location"))
		}
		for _, c := range cb.Cookies() {
			if c.Name == refreshCookieName && c.Value != "" {
				t.Fatalf("%s: a session was opened from a tampered transaction", name)
			}
		}
	}
}

// --- AUTH-050: a sign-in that resolves to nobody ---

func TestAnUnknownSignInIsOfferedTheTwoPaths(t *testing.T) {
	// AUTH-040 and AUTH-050: authenticating at the provider does not make an
	// account. The browser lands on the page that asks what to do with the
	// sign-in, carrying it in a signed one-shot cookie.
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("newcomer"),
	}
	h := newOIDCHarness(t, provider)
	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak")
	txn := txnCookie(t, start)

	cb := h.noRedirect(t,
		PathPrefix+"auth/oidc/callback?code=c&state="+url.QueryEscape(provider.seenState), txn)
	if cb.StatusCode != http.StatusFound {
		t.Fatalf("callback = %d, want 302", cb.StatusCode)
	}
	loc := cb.Header.Get("Location")
	if loc != LinkPagePath {
		t.Fatalf("Location = %q, want exactly %q", loc, LinkPagePath)
	}
	// No query string. The identity used to ride in one, which put the issuer
	// and subject of every pending sign-in into the access log; the page asks
	// for them over the cookie instead.
	if strings.ContainsAny(loc, "?#") {
		t.Errorf("Location = %q; the pending sign-in is in the URL", loc)
	}
	for _, c := range cb.Cookies() {
		if c.Name == refreshCookieName && c.Value != "" {
			t.Fatal("an unknown sign-in got a session")
		}
	}
	link := linkCookie(t, cb)
	if link.Value == "" || !link.HttpOnly {
		t.Fatalf("link cookie = %+v", link)
	}
}

func TestThePendingSignInNamesTheProviderItCameThrough(t *testing.T) {
	// The link page said "You signed in as <subject> at <issuer>": a hashed
	// subject and a URL, where the person had just clicked a button with the
	// provider's name on it. The pending sign-in carries that name.
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak", Label: "Corp SSO"}},
		verified:  aVerifiedIdentity("newcomer"),
	}
	h := newOIDCHarness(t, provider)
	link := h.pendingLink(t, provider)

	read := func() map[string]any {
		t.Helper()
		resp := h.noRedirect(t, PathPrefix+"auth/oidc/pending", link)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("pending = %d, want 200", resp.StatusCode)
		}
		var body map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("pending body: %v", err)
		}
		return body
	}
	if got := read(); got["provider"] != "Corp SSO" || got["issuer"] != "https://idp.example.com" {
		t.Errorf("pending = %v, want provider Corp SSO beside the issuer", got)
	}

	// Removed between the callback and the page: no name to give, and the
	// issuer is still there for the page to fall back on.
	provider.providers = nil
	got := read()
	if _, ok := got["provider"]; ok {
		t.Errorf("pending names provider %v that is no longer configured", got["provider"])
	}
	if got["issuer"] != "https://idp.example.com" {
		t.Errorf("issuer = %v, want it kept as the fallback", got["issuer"])
	}

	// No OIDC at all after a restart, with the cookie still valid: still an
	// answer, not a crash.
	h.handler.OIDC = nil
	if got := read(); got["subject"] != "newcomer" {
		t.Errorf("pending without OIDC configured = %v", got)
	}
}

func TestCreatingAnAccountFromASignIn(t *testing.T) {
	// AUTH-052 in auto mode: the account is made and let straight in.
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("newcomer"),
	}
	h := newOIDCHarnessWithMode(t, provider, identity.RegistrationAuto)
	link := h.pendingLink(t, provider)

	resp := h.post(t, PathPrefix+"auth/oidc/create", "{}", withRawCookie(oidcLinkCookie, link.Value))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create = %d, want 200: %v", resp.StatusCode, decode(t, resp))
	}
	if refreshCookie(t, resp).Value == "" {
		t.Fatal("no session was opened for the new account")
	}
	res, err := h.users.ResolveOIDC(context.Background(), "keycloak", provider.verified.Issuer, provider.verified.Subject)
	if err != nil {
		t.Fatalf("ResolveOIDC: %v", err)
	}
	if res.Principal == nil {
		t.Fatal("the sign-in still resolves to nobody")
	}
}

func TestCreatingAnAccountUnderApprovalWaitsRatherThanFails(t *testing.T) {
	// AUTH-054: the account exists so an administrator has something to act
	// on. Telling the user it failed would be wrong, because it did not.
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("newcomer"),
	}
	h := newOIDCHarnessWithMode(t, provider, identity.RegistrationApproval)
	link := h.pendingLink(t, provider)

	resp := h.post(t, PathPrefix+"auth/oidc/create", "{}", withRawCookie(oidcLinkCookie, link.Value))
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("create = %d, want 202", resp.StatusCode)
	}
	body := decode(t, resp)
	if body["status"] != "pending_approval" {
		t.Errorf("status = %v, want pending_approval", body["status"])
	}
	for _, c := range resp.Cookies() {
		if c.Name == refreshCookieName && c.Value != "" {
			t.Fatal("a pending account got a session")
		}
	}
}

func TestCreatingAnAccountIsRefusedWhenRegistrationIsDisabled(t *testing.T) {
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("newcomer"),
	}
	h := newOIDCHarnessWithMode(t, provider, identity.RegistrationDisabled)

	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak")
	cb := h.noRedirect(t,
		PathPrefix+"auth/oidc/callback?code=c&state="+url.QueryEscape(provider.seenState),
		txnCookie(t, start))
	link := linkCookie(t, cb)

	// The page asks whether the create branch is open, so it does not offer a
	// button that always fails.
	pending := h.noRedirect(t, PathPrefix+"auth/oidc/pending", link)
	if pending.StatusCode != http.StatusOK {
		t.Fatalf("pending = %d, want 200", pending.StatusCode)
	}
	var pv struct {
		CanCreate bool   `json:"can_create"`
		Subject   string `json:"subject"`
	}
	if err := json.NewDecoder(pending.Body).Decode(&pv); err != nil {
		t.Fatalf("pending body: %v", err)
	}
	if pv.CanCreate {
		t.Errorf("can_create = true with registration disabled; the page would offer a button that always fails")
	}
	if pv.Subject == "" {
		t.Error("pending sign-in has no subject; the page cannot say which one it is asking about")
	}

	resp := h.post(t, PathPrefix+"auth/oidc/create", "{}", withRawCookie(oidcLinkCookie, link.Value))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("create with registration disabled = %d, want 403", resp.StatusCode)
	}
}

// providerModes is the user service's view of each provider's own registration
// setting. It is mutable so a test can change it between two requests, which is
// what an administrator editing a provider does.
type providerModes map[string]identity.RegistrationMode

func (p providerModes) RegistrationOf(id string) (identity.RegistrationMode, bool) {
	m, ok := p[id]
	return m, ok
}

func TestAProvidersOwnRegistrationDecidesWhatCreatingMakes(t *testing.T) {
	// AUTH-052: under an approval deployment, a provider that sets `auto` lets a
	// new sign-in straight in -- and one that sets nothing still waits.
	for _, tc := range []struct {
		name       string
		own        identity.RegistrationMode
		wantStatus int
	}{
		{"a provider that trusts its accounts", identity.RegistrationAuto, http.StatusOK},
		{"a provider with no setting inherits", "", http.StatusAccepted},
		{"a provider that refuses", identity.RegistrationDisabled, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &fakeOIDC{
				providers: []OIDCProviderInfo{{ID: "keycloak"}},
				verified:  aVerifiedIdentity("newcomer"),
			}
			h := newOIDCHarnessWithMode(t, provider, identity.RegistrationApproval)
			h.users.Providers = providerModes{"keycloak": tc.own}
			link := h.pendingLink(t, provider)

			resp := h.post(t, PathPrefix+"auth/oidc/create", "{}", withRawCookie(oidcLinkCookie, link.Value))
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("create = %d, want %d: %v", resp.StatusCode, tc.wantStatus, decode(t, resp))
			}
		})
	}
}

func TestACreateIsJudgedByTheProvidersSettingAtTheClick(t *testing.T) {
	// The link cookie lives ten minutes. An administrator who closes a provider
	// in that time is obeyed: the cookie says which provider the sign-in came
	// through, not what that provider allowed when it was issued.
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("newcomer"),
	}
	h := newOIDCHarnessWithMode(t, provider, identity.RegistrationApproval)
	modes := providerModes{"keycloak": identity.RegistrationAuto}
	h.users.Providers = modes
	link := h.pendingLink(t, provider)

	modes["keycloak"] = identity.RegistrationDisabled

	resp := h.post(t, PathPrefix+"auth/oidc/create", "{}", withRawCookie(oidcLinkCookie, link.Value))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("create after the provider was closed = %d, want 403", resp.StatusCode)
	}
}

func TestThePendingPageHidesCreateWhenTheProviderRefuses(t *testing.T) {
	// can_create follows the provider the sign-in came through, not only the
	// deployment default: with `auto` as the default, a provider that sets
	// `disabled` must still leave the page without a button that cannot work.
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("newcomer"),
	}
	h := newOIDCHarnessWithMode(t, provider, identity.RegistrationAuto)
	h.users.Providers = providerModes{"keycloak": identity.RegistrationDisabled}
	link := h.pendingLink(t, provider)

	pending := h.noRedirect(t, PathPrefix+"auth/oidc/pending", link)
	var pv struct {
		CanCreate bool `json:"can_create"`
	}
	if err := json.NewDecoder(pending.Body).Decode(&pv); err != nil {
		t.Fatalf("pending body: %v", err)
	}
	if pv.CanCreate {
		t.Error("can_create = true although the provider refuses new accounts")
	}
}

func TestBindingASignInToAnExistingAccountWorksInEveryMode(t *testing.T) {
	// AUTH-053: binding does not create a user, and the password proves
	// ownership, so it is available even where creation is switched off.
	for _, mode := range []identity.RegistrationMode{
		identity.RegistrationAuto, identity.RegistrationApproval, identity.RegistrationDisabled,
	} {
		t.Run(string(mode), func(t *testing.T) {
			provider := &fakeOIDC{
				providers: []OIDCProviderInfo{{ID: "keycloak"}},
				verified:  aVerifiedIdentity("newcomer"),
			}
			h := newOIDCHarnessWithMode(t, provider, mode)
			existing := h.account(t, "alice", "correct-horse-battery-staple")
			link := h.pendingLink(t, provider)

			resp := h.post(t, PathPrefix+"auth/oidc/bind",
				`{"username":"alice","password":"correct-horse-battery-staple"}`,
				withRawCookie(oidcLinkCookie, link.Value))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("bind = %d, want 200: %v", resp.StatusCode, decode(t, resp))
			}
			if refreshCookie(t, resp).Value == "" {
				t.Fatal("binding opened no session")
			}
			res, err := h.users.ResolveOIDC(context.Background(),
				"keycloak", provider.verified.Issuer, provider.verified.Subject)
			if err != nil {
				t.Fatalf("ResolveOIDC: %v", err)
			}
			if res.Principal == nil || res.Principal.ID != existing.ID {
				t.Errorf("the sign-in resolves to %+v, want the existing account", res.Principal)
			}
		})
	}
}

func TestBindingWithoutThePasswordIsRefused(t *testing.T) {
	// AUTH-051. Without it, anybody who can authenticate at the provider
	// could claim any account on the deployment.
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("newcomer"),
	}
	h := newOIDCHarness(t, provider)
	h.account(t, "alice", "correct-horse-battery-staple")
	link := h.pendingLink(t, provider)

	resp := h.post(t, PathPrefix+"auth/oidc/bind",
		`{"username":"alice","password":"not-the-password"}`,
		withRawCookie(oidcLinkCookie, link.Value))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bind with the wrong password = %d, want 401", resp.StatusCode)
	}
	res, err := h.users.ResolveOIDC(context.Background(),
		"keycloak", provider.verified.Issuer, provider.verified.Subject)
	if err != nil {
		t.Fatalf("ResolveOIDC: %v", err)
	}
	if res.Principal != nil {
		t.Error("a failed bind bound the sign-in anyway")
	}
}

func TestThePendingSignInIsOneShot(t *testing.T) {
	// A link cookie that survived its use would let the same sign-in be bound
	// twice, or bound after the first attempt was refused.
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("newcomer"),
	}
	h := newOIDCHarnessWithMode(t, provider, identity.RegistrationAuto)
	link := h.pendingLink(t, provider)

	if resp := h.post(t, PathPrefix+"auth/oidc/create", "{}",
		withRawCookie(oidcLinkCookie, link.Value)); resp.StatusCode != http.StatusOK {
		t.Fatalf("first create = %d", resp.StatusCode)
	}
	resp := h.post(t, PathPrefix+"auth/oidc/create", "{}",
		withRawCookie(oidcLinkCookie, link.Value))
	if resp.StatusCode == http.StatusOK {
		t.Fatal("the same pending sign-in was used twice")
	}
}

func TestAForgedPendingSignInIsRefused(t *testing.T) {
	// The cookie is signed because whoever could forge it could bind any
	// sign-in to any account.
	provider := &fakeOIDC{providers: []OIDCProviderInfo{{ID: "keycloak"}}}
	h := newOIDCHarnessWithMode(t, provider, identity.RegistrationAuto)

	forged := base64.RawURLEncoding.EncodeToString(
		[]byte(`{"iss":"https://idp.example.com","sub":"victim","cc":true,"e":9999999999}`)) + ".not-a-signature"
	resp := h.post(t, PathPrefix+"auth/oidc/create", "{}", withRawCookie(oidcLinkCookie, forged))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a forged pending sign-in = %d, want 400", resp.StatusCode)
	}
}

// The provider refusing, or the user cancelling, is not a server fault.
func TestAProviderErrorIsReportedAsARefusal(t *testing.T) {
	provider := &fakeOIDC{providers: []OIDCProviderInfo{{ID: "keycloak"}}}
	h := newOIDCHarness(t, provider)
	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak")
	txn := txnCookie(t, start)

	cb := h.noRedirect(t,
		PathPrefix+"auth/oidc/callback?error=access_denied&state="+url.QueryEscape(provider.seenState), txn)
	if cb.StatusCode != http.StatusFound {
		t.Fatalf("status = %d", cb.StatusCode)
	}
	if !strings.Contains(cb.Header.Get("Location"), "login_error") {
		t.Errorf("Location = %q", cb.Header.Get("Location"))
	}
}

// A suspended principal cannot log in through the IdP either: ID-036 is about
// the account, not about one login path.
func TestASuspendedPrincipalCannotLogInThroughAnIdP(t *testing.T) {
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("alice"),
	}
	h := newOIDCHarness(t, provider)
	p := aPrincipal("pr-1", "alice")
	if err := h.principals.CreatePrincipal(context.Background(), p); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	h.bind(t, p.ID, provider.verified)
	if err := h.principals.SetPrincipalStatus(context.Background(), p.ID, identity.StatusSuspended); err != nil {
		t.Fatalf("SetPrincipalStatus: %v", err)
	}

	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak")
	txn := txnCookie(t, start)
	cb := h.noRedirect(t,
		PathPrefix+"auth/oidc/callback?code=c&state="+url.QueryEscape(provider.seenState), txn)

	if !strings.Contains(cb.Header.Get("Location"), "suspended") {
		t.Fatalf("Location = %q, want the suspension message", cb.Header.Get("Location"))
	}
	for _, c := range cb.Cookies() {
		if c.Name == refreshCookieName && c.Value != "" {
			t.Fatal("a suspended account got a session")
		}
	}
}

// A transaction that has sat around too long is refused: a cookie left on a
// shared machine should not be a standing invitation.
func TestAnExpiredTransactionIsRefused(t *testing.T) {
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("alice"),
	}
	h := newOIDCHarness(t, provider)
	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak")
	txn := txnCookie(t, start)

	// Past the window by a whole minute: the seal stores whole seconds, so
	// advancing by a nanosecond would land in the same second.
	h.clock.add(oidcTxnTTL + time.Minute)

	cb := h.noRedirect(t,
		PathPrefix+"auth/oidc/callback?code=c&state="+url.QueryEscape(provider.seenState), txn)
	if !strings.Contains(cb.Header.Get("Location"), "login_error") {
		t.Fatalf("Location = %q, want a login error", cb.Header.Get("Location"))
	}
	if provider.seenCode != "" {
		t.Error("an expired transaction still reached the exchange")
	}
}

func TestTheOIDCEndpointsRefuseTheWrongMethod(t *testing.T) {
	h := newOIDCHarness(t, &fakeOIDC{providers: []OIDCProviderInfo{{ID: "keycloak"}}})

	for _, path := range []string{"auth/methods", "auth/oidc/start", "auth/oidc/callback"} {
		resp := h.post(t, PathPrefix+path, "")
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("POST %s = %d, want 405", path, resp.StatusCode)
		}
	}
}

// The transaction seal is symmetric and rejects anything it did not produce.
func TestTransactionSealRoundTrip(t *testing.T) {
	h := newOIDCHarness(t, &fakeOIDC{})
	handler := &Handler{Sessions: h.svc}

	txn := oidcTxn{Provider: "p", State: "s", Nonce: "n", Verifier: "v", Expires: 1}
	sealed, err := handler.sealTxn(txn)
	if err != nil {
		t.Fatalf("sealTxn: %v", err)
	}
	got, err := handler.openTxn(sealed)
	if err != nil {
		t.Fatalf("openTxn: %v", err)
	}
	if got != txn {
		t.Fatalf("round trip = %+v, want %+v", got, txn)
	}
	// A different key must not open it.
	other := &Handler{Sessions: h.svc, TxnKey: make([]byte, 32)}
	for i := range other.TxnKey {
		other.TxnKey[i] = byte(i + 1)
	}
	if _, err := other.openTxn(sealed); err == nil {
		t.Fatal("a transaction sealed with one key opened with another")
	}
	if _, err := handler.openTxn("no-dot"); err == nil {
		t.Fatal("a malformed transaction was accepted")
	}
	sealedIncomplete, _ := handler.sealTxn(oidcTxn{Provider: "p"})
	if _, err := handler.openTxn(sealedIncomplete); err == nil {
		t.Fatal("a transaction with no state was accepted")
	}
}

// A provider whose discovery cannot be completed is an operator problem, and
// the user is mid-login. Found by a QC run: the manager used to swallow the
// discovery error and return an empty OAuth endpoint, so the authorization URL
// came out relative, the browser was redirected to a path on the console's own
// host, and the user got a bare 404 with the real cause nowhere in sight.
func TestAnUndiscoverableProviderSendsTheUserBackWithAReason(t *testing.T) {
	h := newOIDCHarness(t, &fakeOIDC{
		providers:  []OIDCProviderInfo{{ID: "keycloak"}},
		authURLErr: errors.New("oidc: discover provider: dial tcp: connection refused"),
	})

	resp := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak")
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want a redirect back to the login page", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if !strings.HasPrefix(loc, PagePath) {
		t.Fatalf("Location = %q, want the console page", loc)
	}
	if !strings.Contains(loc, "login_error") {
		t.Fatalf("Location = %q, want a reason the page can show", loc)
	}
}

// The same protection one layer down: even if a provider hands back a relative
// authorization URL, the browser is not sent to it.
func TestARelativeAuthorizationURLIsRefused(t *testing.T) {
	h := newOIDCHarness(t, &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		authURL:   "?response_type=code&client_id=qalum",
	})

	resp := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak")
	loc := resp.Header.Get("Location")
	if !strings.Contains(loc, "login_error") {
		t.Fatalf("Location = %q, want a login error rather than a relative redirect", loc)
	}
}

// pendingLink walks the callback for a sign-in that resolves to nobody and
// returns the cookie carrying it.
func (h *oidcHarness) pendingLink(t *testing.T, provider *fakeOIDC) *http.Cookie {
	t.Helper()
	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak")
	cb := h.noRedirect(t,
		PathPrefix+"auth/oidc/callback?code=c&state="+url.QueryEscape(provider.seenState),
		txnCookie(t, start))
	return linkCookie(t, cb)
}

// withRawCookie sends one cookie by name, for the endpoints that consume the
// pending sign-in rather than a session.
func withRawCookie(name, value string) func(*http.Request) {
	return func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: name, Value: value})
	}
}
