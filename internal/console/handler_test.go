//go:build integration

package console

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/sqlitestore"
)

// handler_test.go drives the console API over HTTP, because the properties that
// matter here are response-shaped: which cookie flags are set, what a failed
// login is allowed to reveal, and whether a JSON client can be talked into
// receiving a page.

type apiHarness struct {
	*harness
	srv      *httptest.Server
	accounts *identity.LocalAccountService
}

func newAPIHarness(t *testing.T) *apiHarness {
	t.Helper()
	h := newHarness(t)
	accounts := identity.NewLocalAccountService(h.principals, sqlitestore.NewPasswordStore(h.db.Ent))
	handler := &Handler{
		Sessions:      h.svc,
		Local:         accounts,
		Logger:        discardLogger(),
		SecureCookies: true,
		PollInterval:  5 * time.Second,
		Version:       "v9.9.9-test",
		Roles:         sqlitestore.NewRoleStore(h.db.Ent),
		Permissions:   sqlitestore.NewPermissions(h.db.Ent),
	}
	srv := httptest.NewServer(handler.Routes())
	t.Cleanup(srv.Close)
	return &apiHarness{harness: h, srv: srv, accounts: accounts}
}

// account provisions a local account the console can log into.
func (a *apiHarness) account(t *testing.T, username, password string) *identity.Principal {
	t.Helper()
	p, err := a.accounts.CreateOrUpdateAccount(context.Background(), username, password, username)
	if err != nil {
		t.Fatalf("CreateOrUpdateAccount: %v", err)
	}
	return p
}

func (a *apiHarness) post(t *testing.T, path, body string, opts ...func(*http.Request)) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, a.srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for _, o := range opts {
		o(req)
	}
	// No redirects, no cookie jar: every test states which credential it sends.
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", http.MethodPost, path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func (a *apiHarness) get(t *testing.T, path string, opts ...func(*http.Request)) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, a.srv.URL+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	for _, o := range opts {
		o(req)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func withBearer(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

func withCookie(value string) func(*http.Request) {
	return func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: refreshCookieName, Value: value})
	}
}

func decode(t *testing.T, resp *http.Response) map[string]interface{} {
	t.Helper()
	var body map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	return body
}

func loginBody(username, password string) string {
	b, _ := json.Marshal(loginRequest{Username: username, Password: password})
	return string(b)
}

// refreshCookie returns the refresh cookie from a response, or fails.
func refreshCookie(t *testing.T, resp *http.Response) *http.Cookie {
	t.Helper()
	for _, c := range resp.Cookies() {
		if c.Name == refreshCookieName {
			return c
		}
	}
	t.Fatalf("no %s cookie in the response", refreshCookieName)
	return nil
}

// --- login ---

func TestLoginReturnsATokenAndASafelyScopedCookie(t *testing.T) {
	a := newAPIHarness(t)
	a.account(t, "alice", "correct-horse-battery-staple")

	resp := a.post(t, PathPrefix+"auth/login", loginBody("alice", "correct-horse-battery-staple"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	body := decode(t, resp)
	if body["access_token"] == "" || body["access_token"] == nil {
		t.Fatal("no access token in the response body")
	}
	if body["token_type"] != "Bearer" {
		t.Fatalf("token_type = %v, want Bearer", body["token_type"])
	}
	if got := body["expires_in"]; got != float64(testAccessTTL.Seconds()) {
		t.Fatalf("expires_in = %v, want %v", got, testAccessTTL.Seconds())
	}

	// CN-015: the long-lived value is HttpOnly, Strict, Secure and scoped to
	// the one endpoint that consumes it.
	c := refreshCookie(t, resp)
	if !c.HttpOnly {
		t.Error("the refresh cookie is readable from script (CN-015)")
	}
	if !c.Secure {
		t.Error("the refresh cookie is not marked Secure (CN-015)")
	}
	if c.SameSite != http.SameSiteStrictMode {
		t.Errorf("refresh cookie SameSite = %v, want Strict (CN-015)", c.SameSite)
	}
	if c.Path != refreshCookiePath {
		t.Errorf("refresh cookie Path = %q, want %q -- a cookie sent to every console request is presentable by much more", c.Path, refreshCookiePath)
	}

	// And the short-lived value is not in a cookie at all, so no cross-site
	// request can carry it.
	for _, other := range resp.Cookies() {
		if other.Name != refreshCookieName {
			t.Errorf("unexpected cookie %q; the access token must not be one", other.Name)
		}
		if other.Value == body["access_token"] {
			t.Error("the access token was set as a cookie (CN-015)")
		}
	}
}

// CN-019: an unknown account and a wrong password are one answer. Anything
// else is an account-enumeration oracle.
func TestUnknownAccountAndWrongPasswordAreIndistinguishable(t *testing.T) {
	a := newAPIHarness(t)
	a.account(t, "alice", "correct-horse-battery-staple")

	wrong := a.post(t, PathPrefix+"auth/login", loginBody("alice", "not-the-password"))
	unknown := a.post(t, PathPrefix+"auth/login", loginBody("nobody", "not-the-password"))

	if wrong.StatusCode != http.StatusUnauthorized || unknown.StatusCode != http.StatusUnauthorized {
		t.Fatalf("statuses = %d and %d, want 401 and 401", wrong.StatusCode, unknown.StatusCode)
	}
	w, u := decode(t, wrong), decode(t, unknown)
	// request_id differs by design (ERR-003); everything else must not.
	delete(w, "request_id")
	delete(u, "request_id")
	if wj, uj := mustJSON(t, w), mustJSON(t, u); wj != uj {
		t.Fatalf("the two rejections differ:\n wrong password: %s\n unknown account: %s", wj, uj)
	}
	if strings.Contains(strings.ToLower(mustJSON(t, w)), "password") {
		t.Fatalf("the rejection names the failing half: %s", mustJSON(t, w))
	}
}

func TestLoginFailureIsAudited(t *testing.T) {
	a := newAPIHarness(t)
	a.account(t, "alice", "correct-horse-battery-staple")

	a.post(t, PathPrefix+"auth/login", loginBody("alice", "wrong"))
	if got := a.audit.countOf("console_login_failure"); got != 1 {
		t.Fatalf("console_login_failure events = %d, want 1 (AUD-006)", got)
	}
	// AUD-016: the attempt is recorded, the submitted secret is not.
	for _, e := range a.audit.events {
		if s := mustJSON(t, e.detail); strings.Contains(s, "wrong") {
			t.Fatalf("the audit detail carries the submitted password: %s", s)
		}
	}
}

// ID-022 through CN-019: repeated failures are throttled per account, and the
// client is told to back off rather than left guessing.
func TestRepeatedLoginFailuresAreThrottled(t *testing.T) {
	a := newAPIHarness(t)
	a.account(t, "alice", "correct-horse-battery-staple")

	var limited *http.Response
	for i := 0; i < 12; i++ {
		resp := a.post(t, PathPrefix+"auth/login", loginBody("alice", "wrong"))
		if resp.StatusCode == http.StatusTooManyRequests {
			limited = resp
			break
		}
	}
	if limited == nil {
		t.Fatal("twelve consecutive failures were never throttled (ID-022)")
	}
	if limited.Header.Get("Retry-After") == "" {
		t.Error("the throttled response carries no Retry-After; a client cannot tell throttling from rejection")
	}
}

func TestLoginRejectsAnEmptyBodyAndTheWrongMethod(t *testing.T) {
	a := newAPIHarness(t)

	if resp := a.post(t, PathPrefix+"auth/login", ""); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("empty body status = %d, want 400", resp.StatusCode)
	}
	if resp := a.post(t, PathPrefix+"auth/login", `{"username":"alice"}`); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing password status = %d, want 400", resp.StatusCode)
	}
	resp := a.get(t, PathPrefix+"auth/login")
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET on login status = %d, want 405", resp.StatusCode)
	}
	if allow := resp.Header.Get("Allow"); allow != http.MethodPost {
		t.Errorf("Allow = %q, want POST", allow)
	}
}

// --- refresh and logout ---

func TestRefreshRotatesTheCookieAndReturnsANewToken(t *testing.T) {
	a := newAPIHarness(t)
	a.account(t, "alice", "correct-horse-battery-staple")
	first := a.post(t, PathPrefix+"auth/login", loginBody("alice", "correct-horse-battery-staple"))
	firstCookie := refreshCookie(t, first)
	firstToken := decode(t, first)["access_token"]

	a.clock.add(time.Minute)
	second := a.post(t, PathPrefix+"auth/refresh", "", withCookie(firstCookie.Value))
	if second.StatusCode != http.StatusOK {
		t.Fatalf("refresh status = %d, want 200", second.StatusCode)
	}
	secondCookie := refreshCookie(t, second)
	if secondCookie.Value == firstCookie.Value {
		t.Fatal("the refresh cookie was not rotated (CN-013)")
	}
	if newToken := decode(t, second)["access_token"]; newToken == firstToken {
		t.Fatal("refresh returned the same access token")
	}

	// CN-014: replaying the old cookie kills the session, and the response
	// clears the cookie rather than leaving the browser to retry with it.
	replay := a.post(t, PathPrefix+"auth/refresh", "", withCookie(firstCookie.Value))
	if replay.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replay status = %d, want 401", replay.StatusCode)
	}
	if c := refreshCookie(t, replay); c.MaxAge >= 0 {
		t.Errorf("the replayed request left the cookie in place (MaxAge=%d)", c.MaxAge)
	}
	if after := a.post(t, PathPrefix+"auth/refresh", "", withCookie(secondCookie.Value)); after.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the successor cookie still works after a replay: status %d", after.StatusCode)
	}
}

func TestRefreshWithoutACookieIsUnauthorized(t *testing.T) {
	a := newAPIHarness(t)
	if resp := a.post(t, PathPrefix+"auth/refresh", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

// Logout has to work with either credential: the access token expires in
// minutes, so an idle tab must still be able to sign out.
func TestLogoutWorksWithOnlyTheCookie(t *testing.T) {
	a := newAPIHarness(t)
	a.account(t, "alice", "correct-horse-battery-staple")
	login := a.post(t, PathPrefix+"auth/login", loginBody("alice", "correct-horse-battery-staple"))
	cookie := refreshCookie(t, login)
	token, _ := decode(t, login)["access_token"].(string)

	// The access token has expired; only the cookie is left.
	a.clock.add(testAccessTTL + time.Minute)
	resp := a.post(t, PathPrefix+"auth/logout", "", withCookie(cookie.Value))
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", resp.StatusCode)
	}
	if c := refreshCookie(t, resp); c.MaxAge >= 0 {
		t.Errorf("logout left the refresh cookie in place (MaxAge=%d)", c.MaxAge)
	}
	if _, err := a.svc.Refresh(context.Background(), cookie.Value, SessionMeta{}); err == nil {
		t.Fatal("the refresh token still works after logout (CN-016)")
	}
	// Rewind so the access token is inside its window again: the session, not
	// the token, is what must now refuse it.
	a.clock.add(-(testAccessTTL + time.Minute))
	if resp := a.get(t, PathPrefix+"me", withBearer(token)); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("me after logout = %d, want 401", resp.StatusCode)
	}
}

func TestLogoutOfAnEndedSessionSucceeds(t *testing.T) {
	a := newAPIHarness(t)
	// Nothing to revoke: the caller wanted to be signed out, and is.
	if resp := a.post(t, PathPrefix+"auth/logout", ""); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", resp.StatusCode)
	}
}

// --- me ---

func TestMeRequiresABearerTokenAndReportsTheRoles(t *testing.T) {
	a := newAPIHarness(t)
	p := a.account(t, "alice", "correct-horse-battery-staple")

	if resp := a.get(t, PathPrefix+"me"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated me = %d, want 401", resp.StatusCode)
	}
	login := a.post(t, PathPrefix+"auth/login", loginBody("alice", "correct-horse-battery-staple"))
	token, _ := decode(t, login)["access_token"].(string)

	body := decode(t, a.get(t, PathPrefix+"me", withBearer(token)))
	principal, ok := body["principal"].(map[string]interface{})
	if !ok {
		t.Fatalf("no principal in the response: %v", body)
	}
	if principal["id"] != p.ID {
		t.Fatalf("principal id = %v, want %v", principal["id"], p.ID)
	}
	// AUTH-072: the response carries roles, not a flag. An ordinary account
	// holds `user` and not `admin`, and what the frontend renders from is the
	// permissions alongside.
	roles, _ := principal["roles"].([]interface{})
	for _, r := range roles {
		if r == "admin" {
			t.Fatalf("roles = %v, want no admin", roles)
		}
	}
	if _, present := principal["is_admin"]; present {
		t.Error("the response still carries is_admin; it reported false for real administrators")
	}
	if body["poll_interval_seconds"] != float64(5) {
		t.Fatalf("poll_interval_seconds = %v, want 5 (CN-075)", body["poll_interval_seconds"])
	}
	// The console shows which server build it is talking to.
	if body["server_version"] != "v9.9.9-test" {
		t.Fatalf("server_version = %v, want v9.9.9-test", body["server_version"])
	}

	// CN-021: a role granted now is visible on the next request, with no new
	// token. Authorisation is read from the store per request, never from a
	// claim the token was minted with.
	if err := sqlitestore.NewRoleStore(a.db.Ent).GrantRole(
		context.Background(), p.ID, identity.RoleAdmin, ""); err != nil {
		t.Fatalf("GrantRole: %v", err)
	}
	body = decode(t, a.get(t, PathPrefix+"me", withBearer(token)))
	perms, _ := body["permissions"].([]interface{})
	found := false
	for _, perm := range perms {
		if perm == string(identity.PermUsersDelete) {
			found = true
		}
	}
	if !found {
		t.Fatalf("permissions = %v; the grant did not take effect until a new token (CN-011/CN-021)", perms)
	}
}

// ID-011: email is display-only and gated on email_verified. An unverified
// address rendered beside a name is an impersonation aid.
func TestEmailIsWithheldUntilVerified(t *testing.T) {
	a := newAPIHarness(t)
	p := a.account(t, "alice", "correct-horse-battery-staple")
	p.Email = "alice@example.com"
	if err := a.principals.UpdatePrincipal(context.Background(), p); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	login := a.post(t, PathPrefix+"auth/login", loginBody("alice", "correct-horse-battery-staple"))
	token, _ := decode(t, login)["access_token"].(string)

	body := decode(t, a.get(t, PathPrefix+"me", withBearer(token)))
	principal, _ := body["principal"].(map[string]interface{})
	if _, present := principal["email"]; present {
		t.Fatalf("an unverified email was returned: %v", principal["email"])
	}

	p.EmailVerified = true
	if err := a.principals.UpdatePrincipal(context.Background(), p); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	body = decode(t, a.get(t, PathPrefix+"me", withBearer(token)))
	principal, _ = body["principal"].(map[string]interface{})
	if principal["email"] != "alice@example.com" {
		t.Fatalf("verified email = %v, want alice@example.com", principal["email"])
	}
}

// The end-to-end form of the W1 exit criterion, over HTTP.
func TestSuspendedUserIsRefusedByTheAPIOnTheNextRequest(t *testing.T) {
	a := newAPIHarness(t)
	p := a.account(t, "alice", "correct-horse-battery-staple")
	login := a.post(t, PathPrefix+"auth/login", loginBody("alice", "correct-horse-battery-staple"))
	token, _ := decode(t, login)["access_token"].(string)
	cookie := refreshCookie(t, login)

	if resp := a.get(t, PathPrefix+"me", withBearer(token)); resp.StatusCode != http.StatusOK {
		t.Fatalf("me before suspension = %d, want 200", resp.StatusCode)
	}
	if err := a.principals.SetPrincipalStatus(context.Background(), p.ID, identity.StatusSuspended); err != nil {
		t.Fatalf("SetPrincipalStatus: %v", err)
	}
	if resp := a.get(t, PathPrefix+"me", withBearer(token)); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("me after suspension = %d, want 401 -- the token outlived the suspension", resp.StatusCode)
	}
	if resp := a.post(t, PathPrefix+"auth/refresh", "", withCookie(cookie.Value)); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("refresh after suspension = %d, want 401", resp.StatusCode)
	}
	if resp := a.post(t, PathPrefix+"auth/login", loginBody("alice", "correct-horse-battery-staple")); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("login while suspended = %d, want 401", resp.StatusCode)
	}
}

// --- response shape ---

// CN-073: the API owns its path space, so a JSON client that mistypes a path
// gets a parsable error even when the Accept header asks for a page.
func TestUnknownConsolePathAnswersJSONNotHTML(t *testing.T) {
	a := newAPIHarness(t)
	resp := a.get(t, PathPrefix+"nope", func(r *http.Request) {
		r.Header.Set("Accept", "text/html,application/xhtml+xml")
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json (CN-073)", ct)
	}
	if body := decode(t, resp); body["error"] != "not_found" {
		t.Fatalf("error = %v, want not_found", body["error"])
	}
}

func TestSecurityHeadersArePresent(t *testing.T) {
	a := newAPIHarness(t)
	resp := a.get(t, PathPrefix+"me")

	for header, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
	} {
		if got := resp.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q (CN-074)", header, got, want)
		}
	}
	csp := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "frame-ancestors 'none'", "base-uri 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q is missing %q (CN-074)", csp, want)
		}
	}
}

func TestLoginIsUnavailableWhenLocalAccountsAreOff(t *testing.T) {
	h := newHarness(t)
	// ID-020 disabled: the console has no password path, and says so rather
	// than answering 401 as though the credentials were wrong.
	handler := &Handler{Sessions: h.svc, Logger: discardLogger()}
	srv := httptest.NewServer(handler.Routes())
	t.Cleanup(srv.Close)

	resp, err := http.Post(srv.URL+PathPrefix+"auth/login", "application/json",
		strings.NewReader(loginBody("alice", "whatever")))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func mustJSON(t *testing.T, v interface{}) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

// --- what a session records about where it came from ---

// fixedResolver stands in for the trust resolver: the console records the
// address it reports, not the transport peer.
type fixedResolver struct {
	addr    string
	trusted bool
}

func (f fixedResolver) ClientInfo(*http.Request) (string, bool) { return f.addr, f.trusted }

// TP-014 through the console: the recorded address is the resolved one, so a
// client cannot choose what its own session row says by setting a header.
func TestSessionRecordsTheResolvedClientAddress(t *testing.T) {
	h := newHarness(t)
	accounts := identity.NewLocalAccountService(h.principals, sqlitestore.NewPasswordStore(h.db.Ent))
	if _, err := accounts.CreateOrUpdateAccount(context.Background(), "alice", "correct-horse-battery-staple", "alice"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	handler := &Handler{
		Sessions: h.svc,
		Local:    accounts,
		Client:   fixedResolver{addr: "198.51.100.4", trusted: true},
		Logger:   discardLogger(),
	}
	srv := httptest.NewServer(handler.Routes())
	t.Cleanup(srv.Close)

	req, err := http.NewRequest(http.MethodPost, srv.URL+PathPrefix+"auth/login",
		strings.NewReader(loginBody("alice", "correct-horse-battery-staple")))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("X-Forwarded-For", "10.0.0.1") // ignored: the resolver decides
	req.Header.Set("User-Agent", strings.Repeat("A", 500))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	row, err := h.db.Ent.ConsoleSession.Query().Only(context.Background())
	if err != nil {
		t.Fatalf("read session row: %v", err)
	}
	addr, agent, trusted := row.ClientAddress, row.UserAgent, row.ClientAddressTrusted
	if addr != "198.51.100.4" {
		t.Fatalf("client_address = %q, want the resolved address", addr)
	}
	if !trusted {
		t.Error("client_address_trusted = 0, want 1 (TP-004)")
	}
	// An unbounded user agent is a header the caller controls, written to a
	// row on every login.
	if len(agent) != 256 {
		t.Fatalf("user_agent length = %d, want it truncated to 256", len(agent))
	}
}

// With no resolver configured the transport peer is recorded, which is the
// correct answer when nothing in front of the server is trusted (TP-003).
func TestSessionFallsBackToTheTransportPeer(t *testing.T) {
	a := newAPIHarness(t)
	a.account(t, "alice", "correct-horse-battery-staple")
	a.post(t, PathPrefix+"auth/login", loginBody("alice", "correct-horse-battery-staple"))

	row, err := a.db.Ent.ConsoleSession.Query().Only(context.Background())
	if err != nil {
		t.Fatalf("read session row: %v", err)
	}
	addr, trusted := row.ClientAddress, row.ClientAddressTrusted
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("client_address = %q, want the loopback peer", addr)
	}
	if trusted {
		t.Error("client_address_trusted = 1 with no trusted proxy configured (TP-003)")
	}
}

func TestTheThrottledLoginSaysHowLongTheWaitIs(t *testing.T) {
	// ID-022: the wait grows with each failure, so the header is the wait
	// itself rather than a fixed figure. Right after the first failure past
	// the free ones it is one second.
	a := newAPIHarness(t)
	a.account(t, "alice", "correct-horse-battery-staple")
	for i := 0; i <= identity.PairThrottle.Free; i++ {
		if resp := a.post(t, PathPrefix+"auth/login", loginBody("alice", "wrong")); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("failure %d = %d, want 401", i+1, resp.StatusCode)
		}
	}
	resp := a.post(t, PathPrefix+"auth/login", loginBody("alice", "wrong"))
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "1" {
		t.Fatalf("throttled = %d, Retry-After %q; want 429 and 1", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
}
