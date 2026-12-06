//go:build integration

package bootstrap

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/identity"
	jose "github.com/go-jose/go-jose/v4"
)

// console_oidc_itest_test.go drives CN-018 the whole way: a real server, a real
// signing identity provider, and a real HTTP client following the redirects.
//
// The console unit tests mock the identity layer out, which is right for
// testing state and cookies but leaves the wiring unproven -- whether the
// adapter actually exchanges the code, whether the ID token is verified
// against the provider's JWKS, whether provisioning runs. This is where that
// is established, with an RSA-signed token and no stubs in the path.

// fakeIDP is a minimal OIDC provider: discovery, JWKS, an authorization
// endpoint that redirects back, and a token endpoint that mints a signed ID
// token for the code it issued.
type fakeIDP struct {
	*httptest.Server
	key      *rsa.PrivateKey
	clientID string

	// issued maps an authorization code to the nonce that was requested with
	// it, so the token it mints carries the nonce the console will check.
	issued map[string]string
	// challenges records the PKCE challenge seen at /auth, and verifierSeen
	// whether the exchange carried the matching verifier. Both halves have to
	// be there for PKCE to mean anything.
	challenges   map[string]string
	verifierSeen bool
}

func newFakeIDP(t *testing.T, clientID string) *fakeIDP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	idp := &fakeIDP{
		key:        key,
		clientID:   clientID,
		issued:     map[string]string{},
		challenges: map[string]string{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                idp.URL,
			"authorization_endpoint":                idp.URL + "/auth",
			"token_endpoint":                        idp.URL + "/token",
			"jwks_uri":                              idp.URL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
			Key:       key.Public(),
			KeyID:     "idp-key-1",
			Algorithm: string(jose.RS256),
			Use:       "sig",
		}}})
	})
	// The user "signs in": the provider immediately redirects back with a code.
	mux.HandleFunc("/auth", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		code := "code-" + q.Get("state")
		idp.issued[code] = q.Get("nonce")
		idp.challenges[code] = q.Get("code_challenge")
		back, err := url.Parse(q.Get("redirect_uri"))
		if err != nil {
			http.Error(w, "bad redirect_uri", http.StatusBadRequest)
			return
		}
		rq := back.Query()
		rq.Set("code", code)
		rq.Set("state", q.Get("state"))
		back.RawQuery = rq.Encode()
		http.Redirect(w, r, back.String(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		code := r.PostFormValue("code")
		if r.PostFormValue("code_verifier") != "" {
			idp.verifierSeen = true
		}
		nonce, ok := idp.issued[code]
		if !ok {
			http.Error(w, "unknown code", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "idp-access-token",
			"token_type":   "Bearer",
			"expires_in":   300,
			"id_token":     idp.signIDToken(t, nonce),
		})
	})

	idp.Server = httptest.NewServer(mux)
	t.Cleanup(idp.Close)
	return idp
}

func (f *fakeIDP) signIDToken(t *testing.T, nonce string) string {
	t.Helper()
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: f.key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "idp-key-1"),
	)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	payload, err := json.Marshal(map[string]any{
		"iss":            f.URL,
		"sub":            "idp-user-1",
		"aud":            f.clientID,
		"exp":            time.Now().Add(10 * time.Minute).Unix(),
		"iat":            time.Now().Unix(),
		"nonce":          nonce,
		"email":          "dev@example.com",
		"email_verified": true,
		"name":           "Dev From IdP",
		"hd":             "example.com",
	})
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	obj, err := signer.Sign(payload)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	raw, err := obj.CompactSerialize()
	if err != nil {
		t.Fatalf("serialize: %v", err)
	}
	return raw
}

// oidcServer is a running server configured with the fake provider, plus a
// browser-like client: a cookie jar and redirect following.
type oidcServer struct {
	*liveServer
	idp    *fakeIDP
	base   string // http://localhost:<port>, reachable and loopback
	client *http.Client
}

func startOIDCServer(t *testing.T, tune func(*config.Config)) *oidcServer {
	t.Helper()
	idp := newFakeIDP(t, "qalum-console")

	var base string
	ls := startServer(t, func(cfg *config.Config) {
		// The control host has to be an address the test client can reach,
		// because the OIDC callback is an absolute URL the browser follows.
		// localhost keeps controlBaseURL on http, which is the documented
		// loopback exception for Secure cookies.
		_, port, _ := strings.Cut(cfg.Server.Listen, ":")
		cfg.Control.Host = "localhost:" + port
		base = "http://localhost:" + port
		cfg.Identity.AutoProvision = true
		cfg.Identity.Providers = []config.OIDCProviderConfig{{
			ID:       "test",
			Issuer:   idp.URL,
			ClientID: "qalum-console",
			// The redirect the provider is registered with. The console builds
			// the same one from BaseURL.
			RedirectURL: base + "/v1/console/auth/oidc/callback",
		}}
		if tune != nil {
			tune(cfg)
		}
	})

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar: %v", err)
	}
	return &oidcServer{
		liveServer: ls,
		idp:        idp,
		base:       base,
		client:     &http.Client{Jar: jar},
	}
}

// signInThroughTheIdP walks the whole flow the way a browser does, up to
// wherever the deployment leaves it: the console page when the sign-in
// resolves to somebody, or the link page when it does not (AUTH-050).
func (s *oidcServer) signInThroughTheIdP(t *testing.T) *http.Response {
	t.Helper()
	resp, err := s.client.Get(s.base + "/v1/console/auth/oidc/start?provider=test")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(resp.Body)
	return resp
}

// get fetches a console endpoint with the browser's cookie jar, which is how
// the link page asks about the sign-in waiting for it.
func (s *oidcServer) get(t *testing.T, path string) (*http.Response, []byte) {
	t.Helper()
	resp, err := s.client.Get(s.base + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

// createAccount takes the "make me an account" branch of AUTH-050, which is
// what a first sign-in has to do before it is anybody.
func (s *oidcServer) createAccount(t *testing.T) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.base+"/v1/console/auth/oidc/create",
		strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

// signInAndCreate is the whole first-visit walk: through the provider, onto
// the link page, and out the create branch with a session.
func (s *oidcServer) signInAndCreate(t *testing.T) {
	t.Helper()
	final := s.signInThroughTheIdP(t)
	if !strings.HasSuffix(final.Request.URL.Path, "/console/link") {
		t.Fatalf("landed at %s, want the link page (AUTH-050)", final.Request.URL)
	}
	resp, body := s.createAccount(t)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create = %d (%s)", resp.StatusCode, body)
	}
}

// apiGet issues an authenticated console GET with the browser's cookies.
func (s *oidcServer) apiGet(t *testing.T, path, token string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, s.base+path, nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

// refreshToken turns the browser's refresh cookie into an access token, which
// is what the app does on load (CN-015: nothing is handed to it in the URL).
func (s *oidcServer) refreshToken(t *testing.T) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.base+"/v1/console/auth/refresh", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refresh = %d (%s)", resp.StatusCode, body)
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}
	return out.AccessToken
}

// CN-018 end to end: a browser signs in through the provider and lands on the
// console with a working session, and the account is provisioned on the way
// (ID-040).
func TestSigningInThroughAnIdentityProvider(t *testing.T) {
	s := startOIDCServer(t, nil)

	// The login page is told the provider exists (it does not guess).
	resp, body := s.apiGet(t, "/v1/console/auth/methods", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("methods = %d (%s)", resp.StatusCode, body)
	}
	var methods struct {
		LocalAccounts bool `json:"local_accounts"`
		Providers     []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(body, &methods); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}
	if len(methods.Providers) != 1 || methods.Providers[0].ID != "test" {
		t.Fatalf("providers = %+v", methods.Providers)
	}

	// AUTH-040: authenticating at the provider is evidence about an identity,
	// not an instruction to make an account. The browser lands on the page
	// that asks what to do with the sign-in.
	final := s.signInThroughTheIdP(t)
	if strings.Contains(final.Request.URL.Fragment, "login_error") {
		t.Fatalf("landed with an error: %s", final.Request.URL.Fragment)
	}
	if !strings.HasSuffix(final.Request.URL.Path, "/console/link") {
		t.Fatalf("landed at %s, want the link page (AUTH-050)", final.Request.URL)
	}
	if resp, body := s.createAccount(t); resp.StatusCode != http.StatusOK {
		t.Fatalf("create = %d (%s)", resp.StatusCode, body)
	}

	// PKCE reached the provider, both halves of it. Hardening rather than a
	// stated requirement, but a silent regression would be invisible: the flow
	// keeps working without it.
	if !s.idp.verifierSeen {
		t.Error("the exchange carried no code_verifier")
	}
	sawChallenge := false
	for _, challenge := range s.idp.challenges {
		if challenge != "" {
			sawChallenge = true
		}
	}
	if !sawChallenge {
		t.Error("the authorization request carried no code_challenge")
	}

	// The session works, and the principal was provisioned from the claims.
	token := s.refreshToken(t)
	resp, body = s.apiGet(t, "/v1/console/me", token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me = %d (%s)", resp.StatusCode, body)
	}
	var me struct {
		Principal struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
			Email       string `json:"email"`
		} `json:"principal"`
		Roles       []string `json:"roles"`
		Permissions []string `json:"permissions"`
	}
	if err := json.Unmarshal(body, &me); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}
	if me.Principal.DisplayName != "Dev From IdP" {
		t.Errorf("display_name = %q, want the name claim", me.Principal.DisplayName)
	}
	// ID-011: the email came with email_verified true, so it is shown.
	if me.Principal.Email != "dev@example.com" {
		t.Errorf("email = %q, want the verified address", me.Principal.Email)
	}
	// AUTH-071: a self-registered account holds `user` and not `admin`, and
	// AUTH-072 means the check is on the permission rather than the name.
	for _, r := range me.Roles {
		if r == identity.RoleAdmin {
			t.Error("a self-registered user came out an administrator with no adminClaim configured")
		}
	}
	if slices.Contains(me.Permissions, string(identity.PermUsersDelete)) {
		t.Errorf("permissions = %v, want no administrative ones", me.Permissions)
	}

	// ID-010: the sign-in is a row of its own, keyed on (issuer, subject).
	bound, err := s.deps.Identities.IdentitiesByPrincipal(context.Background(), me.Principal.ID)
	if err != nil {
		t.Fatalf("IdentitiesByPrincipal: %v", err)
	}
	if len(bound) != 1 || bound[0].Subject != "idp-user-1" || bound[0].Issuer != s.idp.URL {
		t.Fatalf("bound identities = %+v, want the one sign-in", bound)
	}

	// CN-002: the browser session is not a tunnel credential. Signing in
	// through the IdP must not have issued one of either kind (AUTH-001).
	devices, err2 := s.deps.Keys.DeviceKeysByPrincipal(context.Background(), me.Principal.ID)
	if err2 != nil {
		t.Fatalf("DeviceKeysByPrincipal: %v", err2)
	}
	apiKeys, err2 := s.deps.Keys.APIKeysByPrincipal(context.Background(), me.Principal.ID)
	if err2 != nil {
		t.Fatalf("APIKeysByPrincipal: %v", err2)
	}
	if len(devices)+len(apiKeys) != 0 {
		t.Fatalf("the console login issued %d device key(s) and %d API key(s) (CN-002)", len(devices), len(apiKeys))
	}
}

// ID-043: the admin claim promotes on the first authentication, and the
// console path applies it exactly as the CLI path does -- they share the step.
func TestTheAdminClaimPromotesThroughTheConsoleToo(t *testing.T) {
	s := startOIDCServer(t, func(cfg *config.Config) {
		cfg.Identity.AdminClaim = []string{"hd", "example.com"}
	})

	s.signInAndCreate(t)
	token := s.refreshToken(t)
	_, body := s.apiGet(t, "/v1/console/me", token)

	var me struct {
		Roles       []string `json:"roles"`
		Permissions []string `json:"permissions"`
	}
	if err := json.Unmarshal(body, &me); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}
	// AUTH-070: the claim grants a role, so the promoted account holds exactly
	// what an administrator promoted by hand would hold -- one authorisation
	// path, not two.
	if !slices.Contains(me.Roles, identity.RoleAdmin) {
		t.Fatalf("roles = %v; the admin claim did not promote through the console login (ID-043)", me.Roles)
	}
	if !slices.Contains(me.Permissions, string(identity.PermUsersDelete)) {
		t.Errorf("permissions = %v, want the administrative set", me.Permissions)
	}
}

// ID-043 must not turn a sign-in into a demotion: an administrator promoted by
// hand keeps the role through an OIDC sign-in on a deployment that defines no
// admin claim. The incident this guards found it on a live deployment.
func TestASignInDoesNotDemoteAHandPromotedAdministrator(t *testing.T) {
	s := startOIDCServer(t, nil)

	s.signInAndCreate(t)
	token := s.refreshToken(t)
	_, body := s.apiGet(t, "/v1/console/me", token)
	var me struct {
		Principal struct {
			ID string `json:"id"`
		} `json:"principal"`
	}
	if err := json.Unmarshal(body, &me); err != nil || me.Principal.ID == "" {
		t.Fatalf("no principal in /me: %v (%s)", err, body)
	}
	if err := s.deps.Roles.GrantRole(context.Background(), me.Principal.ID, identity.RoleAdmin, "root"); err != nil {
		t.Fatal(err)
	}

	s.signInThroughTheIdP(t)
	_, body = s.apiGet(t, "/v1/console/me", s.refreshToken(t))
	var after struct {
		Roles []string `json:"roles"`
	}
	if err := json.Unmarshal(body, &after); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}
	if !slices.Contains(after.Roles, identity.RoleAdmin) {
		t.Fatalf("roles = %v; a sign-in demoted a hand-promoted administrator", after.Roles)
	}
}

// AUTH-052 in the approval mode, which is the default (ID-041): a first
// sign-in makes a pending account and opens no session. The administrator has
// something to act on, and the person has somewhere to be.
func TestAFirstSignInUnderApprovalOpensNoSession(t *testing.T) {
	s := startOIDCServer(t, func(cfg *config.Config) {
		cfg.Identity.AutoProvision = false
		cfg.Identity.Registration = string(identity.RegistrationApproval)
	})

	final := s.signInThroughTheIdP(t)
	if !strings.HasSuffix(final.Request.URL.Path, "/console/link") {
		t.Fatalf("landed at %s, want the link page", final.Request.URL)
	}
	resp, body := s.createAccount(t)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("create under approval = %d, want 202 (%s)", resp.StatusCode, body)
	}

	// No session was opened.
	req, _ := http.NewRequest(http.MethodPost, s.base+"/v1/console/auth/refresh", nil)
	got, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	defer got.Body.Close()
	if got.StatusCode != http.StatusUnauthorized {
		t.Fatalf("refresh after a pending registration = %d, want 401", got.StatusCode)
	}

	// And the account is in the queue.
	pending, err := s.deps.Principals.CountPrincipalsByStatus(context.Background(), identity.StatusPendingApproval)
	if err != nil {
		t.Fatalf("CountPrincipalsByStatus: %v", err)
	}
	if pending != 1 {
		t.Fatalf("pending = %d, want the one new account (AUTH-054)", pending)
	}
}

// AUTH-052 with creation switched off: the sign-in is told there is no way to
// make an account here, rather than being offered a button that always fails.
func TestRegistrationDisabledOffersNoCreateBranch(t *testing.T) {
	s := startOIDCServer(t, func(cfg *config.Config) {
		cfg.Identity.AutoProvision = false
		cfg.Identity.Registration = string(identity.RegistrationDisabled)
	})

	final := s.signInThroughTheIdP(t)
	if !strings.HasSuffix(final.Request.URL.Path, "/console/link") {
		t.Fatalf("landed at %s, want the link page", final.Request.URL)
	}
	// The page asks whether the create branch is open. It used to be told in
	// the URL, which put the issuer and subject of every pending sign-in into
	// the access log.
	if resp, body := s.get(t, "/v1/console/auth/oidc/pending"); resp.StatusCode != http.StatusOK {
		t.Fatalf("pending = %d, want 200 (%s)", resp.StatusCode, body)
	} else if !bytes.Contains(body, []byte(`"can_create":false`)) {
		t.Errorf("pending says %s, want can_create false", body)
	}
	resp, body := s.createAccount(t)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("create with registration disabled = %d, want 403 (%s)", resp.StatusCode, body)
	}
}

// AUTH-052 per provider: identity.registration is the default and a provider's
// own `registration` overrides it. A provider the operator trusts lets a new
// sign-in straight in even though the deployment default holds people for an
// administrator.
func TestAProviderThatTrustsItsAccountsLetsANewSignInStraightIn(t *testing.T) {
	s := startOIDCServer(t, func(cfg *config.Config) {
		cfg.Identity.Registration = string(identity.RegistrationApproval)
		cfg.Identity.Providers[0].Registration = string(identity.RegistrationAuto)
	})

	final := s.signInThroughTheIdP(t)
	if !strings.HasSuffix(final.Request.URL.Path, "/console/link") {
		t.Fatalf("landed at %s, want the link page", final.Request.URL)
	}
	resp, body := s.createAccount(t)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create through a provider set to auto = %d, want 200 (%s)", resp.StatusCode, body)
	}
	pending, err := s.deps.Principals.CountPrincipalsByStatus(context.Background(), identity.StatusPendingApproval)
	if err != nil {
		t.Fatalf("CountPrincipalsByStatus: %v", err)
	}
	if pending != 0 {
		t.Fatalf("pending = %d; a trusted provider's account was held for approval", pending)
	}
}

// The other direction: the deployment default is open, and the one provider
// says no. Nothing about the default may reach past the provider's own word.
func TestAProviderThatRefusesIsNotOpenedByTheDeploymentDefault(t *testing.T) {
	s := startOIDCServer(t, func(cfg *config.Config) {
		cfg.Identity.Registration = string(identity.RegistrationAuto)
		cfg.Identity.Providers[0].Registration = string(identity.RegistrationDisabled)
	})

	s.signInThroughTheIdP(t)
	if resp, body := s.get(t, "/v1/console/auth/oidc/pending"); resp.StatusCode != http.StatusOK {
		t.Fatalf("pending = %d, want 200 (%s)", resp.StatusCode, body)
	} else if !bytes.Contains(body, []byte(`"can_create":false`)) {
		t.Errorf("pending says %s, want can_create false", body)
	}
	resp, body := s.createAccount(t)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("create through a provider set to disabled = %d, want 403 (%s)", resp.StatusCode, body)
	}
}

// ID-042/ID-043: a claim condition is evaluated on every authentication, so a
// user who no longer matches cannot log in even though they exist.
func TestAClaimConditionRefusesALogin(t *testing.T) {
	s := startOIDCServer(t, func(cfg *config.Config) {
		cfg.Identity.AllowedClaims = map[string]string{"hd": "other.example.com"}
	})

	final := s.signInThroughTheIdP(t)
	if !strings.Contains(final.Request.URL.Fragment, "login_error") {
		t.Fatalf("landed at %s, want a refusal", final.Request.URL)
	}
}

// ID-036 through the IdP path: a suspended principal cannot log in, whichever
// door they use.
func TestASuspendedPrincipalIsRefusedThroughTheIdP(t *testing.T) {
	s := startOIDCServer(t, nil)

	// First login makes the account.
	s.signInAndCreate(t)
	token := s.refreshToken(t)
	_, body := s.apiGet(t, "/v1/console/me", token)
	var me struct {
		Principal struct{ ID string } `json:"principal"`
	}
	if err := json.Unmarshal(body, &me); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if err := s.deps.Principals.SetPrincipalStatus(
		context.Background(), me.Principal.ID, identity.StatusSuspended); err != nil {
		t.Fatalf("SetPrincipalStatus: %v", err)
	}

	// A fresh browser, a fresh login attempt.
	jar, _ := cookiejar.New(nil)
	s.client = &http.Client{Jar: jar}
	final := s.signInThroughTheIdP(t)
	if !strings.Contains(final.Request.URL.Fragment, "suspended") {
		t.Fatalf("landed at %s, want the suspension message", final.Request.URL)
	}
}

// The callback is only reachable on the Control Host (CN-003), like the rest of
// the console.
func TestTheOIDCCallbackIsUnreachableThroughATunnelDomain(t *testing.T) {
	ls := startServer(t, func(cfg *config.Config) {
		cfg.Identity.AutoProvision = true
		cfg.Identity.Providers = []config.OIDCProviderConfig{{
			ID: "test", Issuer: "https://idp.example.com",
			ClientID: "qalum", RedirectURL: "https://control.example.com/cb",
		}}
	})

	for _, path := range []string{
		"/v1/console/auth/methods",
		"/v1/console/auth/oidc/start?provider=test",
		"/v1/console/auth/oidc/callback?code=c&state=s",
	} {
		resp, body := ls.do(t, http.MethodGet, path, "demo.tunnel.example.com", nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s through a tunnel host = %d, want 404 (%s)", path, resp.StatusCode, body)
		}
	}
}
