//go:build integration

package console

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// account_test.go covers what an account changes about itself and the
// password an administrator sets for somebody else (account.go).

const testPassword = "correct-horse-battery-staple"

func passwordBody(current, next string) string {
	b, _ := json.Marshal(changePasswordRequest{CurrentPassword: current, NewPassword: next})
	return string(b)
}

func resetBody(next string) string {
	b, _ := json.Marshal(resetPasswordRequest{NewPassword: next})
	return string(b)
}

// login signs in and returns the access token and the refresh cookie value,
// so a test can hold two sessions of one account apart.
func (h *writeHarness) login(t *testing.T, username, password string) (string, string) {
	t.Helper()
	resp := h.post(t, PathPrefix+"auth/login", loginBody(username, password))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login %s = %d", username, resp.StatusCode)
	}
	cookie := refreshCookie(t, resp)
	token, _ := decode(t, resp)["access_token"].(string)
	return token, cookie.Value
}

func (h *writeHarness) refreshWith(t *testing.T, cookie string) int {
	t.Helper()
	resp := h.post(t, PathPrefix+"auth/refresh", "", func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: refreshCookieName, Value: cookie})
	})
	return resp.StatusCode
}

func (h *writeHarness) loginStatus(t *testing.T, username, password string) int {
	t.Helper()
	return h.post(t, PathPrefix+"auth/login", loginBody(username, password)).StatusCode
}

// oidcAccount makes an account the way an identity provider sign-in does: no
// issuer or subject on the principal (AUTH-041), hence no password.
func (h *writeHarness) oidcAccount(t *testing.T, name string) (*identity.Principal, string) {
	t.Helper()
	p := &identity.Principal{
		ID: "oidc-" + name, DisplayName: name, Status: identity.StatusActive, CreatedAt: time.Now().UTC(),
	}
	if err := h.principals.CreatePrincipal(context.Background(), p); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	issued, err := h.svc.Login(context.Background(), p, SessionMeta{})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	return p, issued.AccessToken
}

// noPasswordIn fails if any audit detail recorded so far carries one of the
// passwords the test used (CN-081).
func (h *writeHarness) noPasswordIn(t *testing.T, passwords ...string) {
	t.Helper()
	for _, e := range h.audit.events {
		raw := fmt.Sprint(e.detail)
		for _, pw := range passwords {
			if strings.Contains(raw, pw) {
				t.Errorf("audit event %s carries password material: %v", e.eventType, e.detail)
			}
		}
	}
}

func (h *writeHarness) lastEvent(t *testing.T, eventType string) recordedEvent {
	t.Helper()
	for i := len(h.audit.events) - 1; i >= 0; i-- {
		if h.audit.events[i].eventType == eventType {
			return h.audit.events[i]
		}
	}
	t.Fatalf("no %s event recorded", eventType)
	return recordedEvent{}
}

// --- own display name ---

func TestAnAccountRenamesItself(t *testing.T) {
	h := newWriteHarness(t)
	alice := h.account(t, "alice", testPassword)
	token := h.tokenFor(t, "alice")

	resp := h.do(t, http.MethodPatch, PathPrefix+"me", `{"display_name":"  Alice Liddell  "}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH me = %d, want 200", resp.StatusCode)
	}
	p, _ := decode(t, resp)["principal"].(map[string]interface{})
	if p["display_name"] != "Alice Liddell" {
		t.Fatalf("display_name = %v, want it trimmed", p["display_name"])
	}
	stored, err := h.principals.PrincipalByID(context.Background(), alice.ID)
	if err != nil {
		t.Fatalf("PrincipalByID: %v", err)
	}
	if stored.DisplayName != "Alice Liddell" {
		t.Fatalf("stored display name = %q", stored.DisplayName)
	}
	e := h.lastEvent(t, auditPrincipalModified)
	if e.principalID != alice.ID || e.detail["self"] != true {
		t.Fatalf("audit = %+v; want it against alice, marked self", e)
	}
}

// A session is all the self path needs, and all it can change is the name: a
// field it does not know -- is_admin among them -- is refused, not ignored.
func TestAnAccountCanChangeOnlyItsDisplayName(t *testing.T) {
	h := newWriteHarness(t)
	alice := h.account(t, "alice", testPassword)
	token := h.tokenFor(t, "alice")

	for _, body := range []string{
		`{"is_admin":true}`,
		`{"display_name":"Alice","is_admin":true}`,
		`{"subject":"root"}`,
		`{}`,
		`{"display_name":"   "}`,
		`{"display_name":"` + strings.Repeat("名", maxDisplayName+1) + `"}`,
	} {
		resp := h.do(t, http.MethodPatch, PathPrefix+"me", body, withBearer(token))
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("PATCH me %.40s = %d, want 400", body, resp.StatusCode)
		}
	}
	for _, r := range h.rolesOf(t, alice.ID) {
		if r == identity.RoleAdmin {
			t.Fatal("a refused patch granted the admin role")
		}
	}
	stored, _ := h.principals.PrincipalByID(context.Background(), alice.ID)
	if stored.DisplayName != "alice" {
		t.Fatalf("display name = %q; a refused patch changed it", stored.DisplayName)
	}
	if resp := h.do(t, http.MethodPatch, PathPrefix+"me", `{"display_name":"x"}`); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("PATCH me without a session = %d, want 401", resp.StatusCode)
	}
	if resp := h.do(t, http.MethodPut, PathPrefix+"me", `{"display_name":"x"}`, withBearer(token)); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("PUT me = %d, want 405", resp.StatusCode)
	}
}

// --- own password ---

func TestMeSaysWhetherThereIsAPasswordToChange(t *testing.T) {
	h := newWriteHarness(t)
	h.account(t, "alice", testPassword)
	local := decode(t, h.get(t, PathPrefix+"me", withBearer(h.tokenFor(t, "alice"))))
	if local["has_password"] != true {
		t.Fatalf("local account has_password = %v, want true", local["has_password"])
	}
	_, token := h.oidcAccount(t, "carol")
	ext := decode(t, h.get(t, PathPrefix+"me", withBearer(token)))
	if ext["has_password"] != false {
		t.Fatalf("OIDC account has_password = %v, want false", ext["has_password"])
	}
}

func TestChangingMyPasswordEndsMyOtherSessionsOnly(t *testing.T) {
	h := newWriteHarness(t)
	alice := h.account(t, "alice", testPassword)
	here, _ := h.login(t, "alice", testPassword)
	elsewhere, elsewhereCookie := h.login(t, "alice", testPassword)
	// Another account's session is none of this change's business.
	h.account(t, "bob", testPassword)
	bob := h.tokenFor(t, "bob")

	const next = "a-brand-new-passphrase"
	resp := h.do(t, http.MethodPost, PathPrefix+"me/password", passwordBody(testPassword, next), withBearer(here))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("change password = %d, want 200", resp.StatusCode)
	}
	if got := decode(t, resp)["revoked_sessions"]; got != float64(1) {
		t.Fatalf("revoked_sessions = %v, want 1", got)
	}

	if s := h.get(t, PathPrefix+"me", withBearer(here)).StatusCode; s != http.StatusOK {
		t.Errorf("the session that changed the password = %d, want it kept (200)", s)
	}
	if s := h.get(t, PathPrefix+"me", withBearer(elsewhere)).StatusCode; s != http.StatusUnauthorized {
		t.Errorf("another session of the account = %d, want 401", s)
	}
	if s := h.refreshWith(t, elsewhereCookie); s != http.StatusUnauthorized {
		t.Errorf("refreshing the other session = %d, want 401: it could be rotated back to life", s)
	}
	if s := h.get(t, PathPrefix+"me", withBearer(bob)).StatusCode; s != http.StatusOK {
		t.Errorf("bob's session = %d, want untouched (200)", s)
	}
	if s := h.loginStatus(t, "alice", testPassword); s != http.StatusUnauthorized {
		t.Errorf("login with the old password = %d, want 401", s)
	}
	if s := h.loginStatus(t, "alice", next); s != http.StatusOK {
		t.Errorf("login with the new password = %d, want 200", s)
	}

	e := h.lastEvent(t, auditPasswordChanged)
	if e.principalID != alice.ID || e.detail["self"] != true || e.detail["revoked_sessions"] != 1 {
		t.Fatalf("audit = %+v", e)
	}
	h.noPasswordIn(t, testPassword, next)
}

func TestChangingMyPasswordNeedsTheCurrentOne(t *testing.T) {
	h := newWriteHarness(t)
	h.account(t, "alice", testPassword)
	token := h.tokenFor(t, "alice")

	resp := h.do(t, http.MethodPost, PathPrefix+"me/password", passwordBody("not-it", "whatever-else"), withBearer(token))
	// 403, not 401: a 401 would have the console refresh and sign out.
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong current password = %d, want 403", resp.StatusCode)
	}
	if s := h.get(t, PathPrefix+"me", withBearer(token)).StatusCode; s != http.StatusOK {
		t.Fatalf("a refused change ended the session: %d", s)
	}
	if s := h.loginStatus(t, "alice", testPassword); s != http.StatusOK {
		t.Fatalf("the old password stopped working after a refused change: %d", s)
	}
	if h.audit.countOf(auditPasswordChangeFailure) != 1 || h.audit.countOf(auditPasswordChanged) != 0 {
		t.Fatalf("failure events = %d, change events = %d; want 1 and 0",
			h.audit.countOf(auditPasswordChangeFailure), h.audit.countOf(auditPasswordChanged))
	}
	h.noPasswordIn(t, "not-it", "whatever-else", testPassword)

	for _, body := range []string{
		passwordBody("", "x"),
		passwordBody(testPassword, ""),
		`{"new_password":"x"}`,
		`{"current_password":"` + testPassword + `","new_password":"x","username":"bob"}`,
	} {
		if s := h.do(t, http.MethodPost, PathPrefix+"me/password", body, withBearer(token)).StatusCode; s != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", body, s)
		}
	}
	if s := h.do(t, http.MethodPost, PathPrefix+"me/password", passwordBody(testPassword, testPassword), withBearer(token)).StatusCode; s != http.StatusBadRequest {
		t.Errorf("the same password again = %d, want 400", s)
	}
	if s := h.do(t, http.MethodGet, PathPrefix+"me/password", "", withBearer(token)).StatusCode; s != http.StatusMethodNotAllowed {
		t.Errorf("GET me/password = %d, want 405", s)
	}
	if s := h.do(t, http.MethodPost, PathPrefix+"me/password", passwordBody(testPassword, "x")).StatusCode; s != http.StatusUnauthorized {
		t.Errorf("without a session = %d, want 401", s)
	}
}

// ID-022: the current password is checked on the login throttle, or a stolen
// session would be a way to guess it at full speed.
func TestGuessingTheCurrentPasswordIsThrottled(t *testing.T) {
	h := newWriteHarness(t)
	h.account(t, "alice", testPassword)
	token := h.tokenFor(t, "alice")

	var limited *http.Response
	for i := 0; i < 12; i++ {
		resp := h.do(t, http.MethodPost, PathPrefix+"me/password", passwordBody(fmt.Sprintf("guess-%d", i), "next-one"), withBearer(token))
		if resp.StatusCode == http.StatusTooManyRequests {
			limited = resp
			break
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("guess %d = %d, want 403 or 429", i, resp.StatusCode)
		}
	}
	if limited == nil {
		t.Fatal("twelve wrong current passwords were never throttled (ID-022)")
	}
	if limited.Header.Get("Retry-After") == "" {
		t.Error("the throttled response carries no Retry-After")
	}
	// It is the login throttle: the account is held back there too.
	if s := h.loginStatus(t, "alice", testPassword); s != http.StatusTooManyRequests {
		t.Errorf("login during the back-off = %d, want 429", s)
	}
}

func TestAnAccountWithoutAPasswordHasNoneToChange(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.oidcAccount(t, "carol")
	resp := h.do(t, http.MethodPost, PathPrefix+"me/password", passwordBody("anything", "something"), withBearer(token))
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("OIDC account change password = %d, want 409", resp.StatusCode)
	}
	if msg, _ := decode(t, resp)["message"].(string); !strings.Contains(msg, "identity provider") {
		t.Errorf("message = %q, want it to say why", msg)
	}
}

func TestPasswordsAreAbsentWhenLocalAccountsAre(t *testing.T) {
	h := newWriteHarness(t)
	h.account(t, "alice", testPassword)
	token := h.tokenFor(t, "alice")
	h.handler.Local = nil
	h.handler.Accounts = nil

	if s := h.do(t, http.MethodPost, PathPrefix+"me/password", passwordBody(testPassword, "x"), withBearer(token)).StatusCode; s != http.StatusNotFound {
		t.Errorf("change with local accounts off = %d, want 404", s)
	}
	if got := decode(t, h.get(t, PathPrefix+"me", withBearer(token)))["has_password"]; got != false {
		t.Errorf("has_password with local accounts off = %v, want false", got)
	}
}

// --- somebody else's password ---

func TestAnAdministratorSetsAUsersPassword(t *testing.T) {
	h := newWriteHarness(t)
	root, admin := h.roleAdmin(t, "root")
	alice := h.account(t, "alice", testPassword)
	aliceToken, aliceCookie := h.login(t, "alice", testPassword)

	const next = "set-by-the-administrator"
	resp := h.do(t, http.MethodPut, PathPrefix+"admin/users/"+alice.ID+"/password", resetBody(next), withBearer(admin))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset = %d, want 200", resp.StatusCode)
	}
	if got := decode(t, resp)["revoked_sessions"]; got != float64(1) {
		t.Fatalf("revoked_sessions = %v, want 1", got)
	}
	if s := h.get(t, PathPrefix+"me", withBearer(aliceToken)).StatusCode; s != http.StatusUnauthorized {
		t.Errorf("alice's session after the reset = %d, want 401", s)
	}
	if s := h.refreshWith(t, aliceCookie); s != http.StatusUnauthorized {
		t.Errorf("alice's refresh after the reset = %d, want 401", s)
	}
	if s := h.get(t, PathPrefix+"me", withBearer(admin)).StatusCode; s != http.StatusOK {
		t.Errorf("the administrator's own session = %d, want untouched", s)
	}
	if s := h.loginStatus(t, "alice", next); s != http.StatusOK {
		t.Errorf("alice with the new password = %d, want 200", s)
	}

	e := h.lastEvent(t, auditPasswordChanged)
	if e.principalID != alice.ID || e.detail["self"] != false || e.detail["actor_id"] != root.ID {
		t.Fatalf("audit = %+v; want it against alice, by root", e)
	}
	h.noPasswordIn(t, testPassword, next)
}

// An administrator resetting their own password keeps the session that did it,
// as the self path does, and loses the others.
func TestResettingYourOwnPasswordKeepsThisSession(t *testing.T) {
	h := newWriteHarness(t)
	root, here := h.roleAdmin(t, "root")
	elsewhere, _ := h.login(t, "root", testPassword)

	resp := h.do(t, http.MethodPut, PathPrefix+"admin/users/"+root.ID+"/password", resetBody("another-one"), withBearer(here))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset own = %d, want 200", resp.StatusCode)
	}
	if s := h.get(t, PathPrefix+"me", withBearer(here)).StatusCode; s != http.StatusOK {
		t.Errorf("this session = %d, want kept", s)
	}
	if s := h.get(t, PathPrefix+"me", withBearer(elsewhere)).StatusCode; s != http.StatusUnauthorized {
		t.Errorf("the other session = %d, want 401", s)
	}
}

func TestSettingAUsersPasswordNeedsUsersWrite(t *testing.T) {
	h := newWriteHarness(t)
	alice := h.account(t, "alice", testPassword)
	h.account(t, "bob", testPassword)
	bob := h.tokenFor(t, "bob")

	resp := h.do(t, http.MethodPut, PathPrefix+"admin/users/"+alice.ID+"/password", resetBody("taken-over"), withBearer(bob))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("reset without users:write = %d, want 403", resp.StatusCode)
	}
	if msg, _ := decode(t, resp)["message"].(string); !strings.Contains(msg, "users:write") {
		t.Errorf("message = %q, want it to name the permission", msg)
	}
	if s := h.loginStatus(t, "alice", testPassword); s != http.StatusOK {
		t.Fatalf("a refused reset changed the password: %d", s)
	}
}

func TestSettingAPasswordRefusesWhatItCannotSet(t *testing.T) {
	h := newWriteHarness(t)
	_, admin := h.roleAdmin(t, "root")
	alice := h.account(t, "alice", testPassword)
	carol, _ := h.oidcAccount(t, "carol")

	cases := []struct {
		name, method, path, body string
		want                     int
	}{
		{"an OIDC account", http.MethodPut, "admin/users/" + carol.ID + "/password", resetBody("x"), http.StatusConflict},
		{"nobody", http.MethodPut, "admin/users/no-such-user/password", resetBody("x"), http.StatusNotFound},
		{"an empty password", http.MethodPut, "admin/users/" + alice.ID + "/password", resetBody(""), http.StatusBadRequest},
		{"an unknown field", http.MethodPut, "admin/users/" + alice.ID + "/password", `{"new_password":"x","current_password":"y"}`, http.StatusBadRequest},
		{"the wrong method", http.MethodPost, "admin/users/" + alice.ID + "/password", resetBody("x"), http.StatusMethodNotAllowed},
	}
	for _, c := range cases {
		if s := h.do(t, c.method, PathPrefix+c.path, c.body, withBearer(admin)).StatusCode; s != c.want {
			t.Errorf("%s = %d, want %d", c.name, s, c.want)
		}
	}
	if s := h.loginStatus(t, "alice", testPassword); s != http.StatusOK {
		t.Fatalf("a refused reset changed alice's password: %d", s)
	}
}

// --- the rules every path shares ---

// The administrator path holds a display name to the same rule as the
// account's own: an empty name would show an account made through an
// identity provider as nobody.
func TestAnAdministratorCannotBlankADisplayName(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.roleAdmin(t, "root")
	alice := h.account(t, "alice", testPassword)

	for _, body := range []string{
		`{"display_name":" "}`,
		`{"display_name":""}`,
		`{"display_name":"` + strings.Repeat("a", maxDisplayName+1) + `"}`,
	} {
		if s := h.do(t, http.MethodPatch, PathPrefix+"admin/users/"+alice.ID, body, withBearer(token)).StatusCode; s != http.StatusBadRequest {
			t.Errorf("%.30s = %d, want 400", body, s)
		}
	}
	stored, _ := h.principals.PrincipalByID(context.Background(), alice.ID)
	if stored.DisplayName != "alice" {
		t.Fatalf("display name = %q; a refused rename changed it", stored.DisplayName)
	}
	resp := h.do(t, http.MethodPatch, PathPrefix+"admin/users/"+alice.ID, `{"display_name":" Alice "}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename = %d, want 200", resp.StatusCode)
	}
	if p, _ := decode(t, resp)["principal"].(map[string]interface{}); p["display_name"] != "Alice" {
		t.Fatalf("display_name = %v, want it trimmed", p["display_name"])
	}
}

func TestCreatingAUserHoldsTheDisplayNameToTheSameRule(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.roleAdmin(t, "root")

	long := `{"username":"bob","password":"` + testPassword + `","display_name":"` + strings.Repeat("a", maxDisplayName+1) + `"}`
	if s := h.do(t, http.MethodPost, PathPrefix+"admin/users", long, withBearer(token)).StatusCode; s != http.StatusBadRequest {
		t.Errorf("an over-long display name = %d, want 400", s)
	}
	// Blank still means "use the username", as it always has.
	resp := h.do(t, http.MethodPost, PathPrefix+"admin/users", `{"username":"carol","password":"`+testPassword+`","display_name":"  "}`, withBearer(token))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("a blank display name = %d, want 201", resp.StatusCode)
	}
	if p, _ := decode(t, resp)["principal"].(map[string]interface{}); p["display_name"] != "carol" {
		t.Errorf("display_name = %v, want the username", p["display_name"])
	}
}

// CN-028: every path where a person chooses a password holds it to one rule.
func TestEveryPathThatSetsAPasswordHoldsItToTheSameRule(t *testing.T) {
	h := newWriteHarness(t)
	_, admin := h.roleAdmin(t, "root")
	alice := h.account(t, "alice", testPassword)
	aliceToken := h.tokenFor(t, "alice")

	short := strings.Repeat("s", identity.MinPasswordLength-1)
	long := strings.Repeat("l", identity.MaxPasswordLength+1)
	for _, pw := range []string{short, long} {
		create, _ := json.Marshal(createUserRequest{Username: "bob-" + fmt.Sprint(len(pw)), Password: pw})
		if s := h.do(t, http.MethodPost, PathPrefix+"admin/users", string(create), withBearer(admin)).StatusCode; s != http.StatusBadRequest {
			t.Errorf("create with a %d-character password = %d, want 400", len(pw), s)
		}
		if s := h.do(t, http.MethodPost, PathPrefix+"me/password", passwordBody(testPassword, pw), withBearer(aliceToken)).StatusCode; s != http.StatusBadRequest {
			t.Errorf("change to a %d-character password = %d, want 400", len(pw), s)
		}
		if s := h.do(t, http.MethodPut, PathPrefix+"admin/users/"+alice.ID+"/password", resetBody(pw), withBearer(admin)).StatusCode; s != http.StatusBadRequest {
			t.Errorf("set a %d-character password = %d, want 400", len(pw), s)
		}
	}
	// A new password that would be refused anyway spends nothing on the
	// throttle and records no failed attempt.
	if n := h.audit.countOf(auditPasswordChangeFailure); n != 0 {
		t.Errorf("password_change_failure events = %d, want 0", n)
	}
	if s := h.loginStatus(t, "alice", testPassword); s != http.StatusOK {
		t.Fatalf("a refused change touched alice's password: %d", s)
	}
	// The bounds are inclusive and count characters, not bytes.
	edge := strings.Repeat("密", identity.MinPasswordLength)
	if s := h.do(t, http.MethodPut, PathPrefix+"admin/users/"+alice.ID+"/password", resetBody(edge), withBearer(admin)).StatusCode; s != http.StatusOK {
		t.Errorf("an %d-character password = %d, want 200", identity.MinPasswordLength, s)
	}
	resp := h.do(t, http.MethodPut, PathPrefix+"admin/users/"+alice.ID+"/password", resetBody(short), withBearer(admin))
	if msg, _ := decode(t, resp)["message"].(string); !strings.Contains(msg, fmt.Sprint(identity.MinPasswordLength)) {
		t.Errorf("message = %q, want it to state the minimum", msg)
	}
}
