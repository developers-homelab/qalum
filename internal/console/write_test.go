//go:build integration

package console

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/sqlitestore"
)

// write_test.go covers the W3 mutations at the HTTP layer: who may perform
// them, what they refuse, and what they record. The end-to-end behaviour with a
// real tunnel and a real client is in internal/bootstrap.

// closedChannel records a close request.
type closedChannel struct {
	sessionID string
	reason    string
}

// fakeChannels stands in for the live Control Channels.
type fakeChannels struct {
	refs          map[string]LiveConnectionRef
	closedSession []closedChannel
	closedCreds   []closedChannel
	// marked records the reasons recorded ahead of a close, which is what
	// keeps a revocation from being filed as an error (AUD-002).
	marked []closedChannel
}

func (f *fakeChannels) CloseSession(sessionID, reason string) bool {
	if _, ok := f.refs[sessionID]; !ok {
		return false
	}
	f.closedSession = append(f.closedSession, closedChannel{sessionID, reason})
	delete(f.refs, sessionID)
	return true
}

func (f *fakeChannels) CloseCredential(credentialID, reason string) {
	f.closedCreds = append(f.closedCreds, closedChannel{credentialID, reason})
}

func (f *fakeChannels) MarkClosing(credentialID, reason string) {
	f.marked = append(f.marked, closedChannel{credentialID, reason})
}

func (f *fakeChannels) Lookup(sessionID string) (LiveConnectionRef, bool) {
	ref, ok := f.refs[sessionID]
	return ref, ok
}

// fakeReleaser records which prefix was freed outright (CN-055).
type fakeReleaser struct{ released []string }

func (f *fakeReleaser) ReleaseImmediatelyOnClose(prefix, credentialID string) bool {
	f.released = append(f.released, prefix+"/"+credentialID)
	return true
}

// recordingChannelMap is the channel map behind TunnelAuthService: it records
// which credentials a revocation closed, and with what reason (ID-034/ID-035).
type recordingChannelMap struct {
	closed []closedChannel
}

func (m *recordingChannelMap) Register(identity.Channel)           {}
func (m *recordingChannelMap) Unregister(string, identity.Channel) {}
func (m *recordingChannelMap) CloseAll(identity.CloseReason)       {}
func (m *recordingChannelMap) CloseByCredential(id string, reason identity.CloseReason) {
	m.closed = append(m.closed, closedChannel{id, string(reason)})
}

type writeHarness struct {
	*readHarness
	channels   *fakeChannels
	releaser   *fakeReleaser
	channelMap *recordingChannelMap
	oidcAdmin  *fakeOIDCAdmin
	handler    *Handler
}

func newWriteHarness(t *testing.T) *writeHarness {
	t.Helper()
	a := newAPIHarness(t)
	live := &fakeLive{}
	channels := &fakeChannels{refs: map[string]LiveConnectionRef{}}
	releaser := &fakeReleaser{}
	keys := sqlitestore.NewKeyStore(a.db.Ent)
	channelMap := &recordingChannelMap{}
	tunnelAuth := &identity.TunnelAuthService{
		Keys: keys, APIKeys: keys, Principals: a.principals, Channels: channelMap,
	}
	oidcAdmin := &fakeOIDCAdmin{}

	handler := &Handler{
		OIDCAdmin:     oidcAdmin,
		Sessions:      a.svc,
		Local:         a.accounts,
		Accounts:      a.accounts,
		Logger:        discardLogger(),
		SecureCookies: true,
		PollInterval:  5 * time.Second,
		NodeID:        "node-under-test",
		Live:          live,
		Directory:     a.principals,
		Admin:         a.principals,
		Channels:      channels,
		Prefixes:      releaser,
		Console:       a.svc,
		Roles:         sqlitestore.NewRoleStore(a.db.Ent),
		Permissions:   sqlitestore.NewPermissions(a.db.Ent),
		Identities:    sqlitestore.NewIdentityStore(a.db.Ent),
		Keys:          keys,
		TunnelKeys:    keys,
		TunnelAuth:    tunnelAuth,
	}
	srv := httptest.NewServer(handler.Routes())
	t.Cleanup(srv.Close)
	a.srv = srv
	return &writeHarness{
		readHarness: &readHarness{apiHarness: a, live: live, keys: keys},
		channels:    channels,
		releaser:    releaser,
		channelMap:  channelMap,
		oidcAdmin:   oidcAdmin,
		handler:     handler,
	}
}

func (h *writeHarness) do(t *testing.T, method, path, body string, opts ...func(*http.Request)) *http.Response {
	t.Helper()
	var rdr *strings.Reader
	if body == "" {
		rdr = strings.NewReader("")
	} else {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, h.srv.URL+path, rdr)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for _, o := range opts {
		o(req)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// --- create ---

func TestCreateUser(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")

	resp := h.do(t, http.MethodPost, PathPrefix+"admin/users",
		`{"username":"alice","password":"correct-horse-battery-staple","display_name":"Alice"}`,
		withBearer(token))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201", resp.StatusCode)
	}
	p, _ := decode(t, resp)["principal"].(map[string]interface{})
	if p["subject"] != "alice" || p["display_name"] != "Alice" {
		t.Fatalf("principal = %v", p)
	}
	roles, _ := p["roles"].([]interface{})
	for _, r := range roles {
		if r == "admin" {
			t.Errorf("a user created without an admin role came out an administrator: %v", roles)
		}
	}

	// The new account can log in, which is the only proof the password took.
	if resp := h.post(t, PathPrefix+"auth/login", loginBody("alice", "correct-horse-battery-staple")); resp.StatusCode != http.StatusOK {
		t.Fatalf("the created account cannot log in: %d", resp.StatusCode)
	}
	if h.audit.countOf("principal_created") != 1 {
		t.Errorf("principal_created events = %d, want 1", h.audit.countOf("principal_created"))
	}
}

// Creating a user and resetting one are different intentions. The underlying
// account service is idempotent, so without this check a repeated create would
// silently overwrite an existing password.
func TestCreatingAnExistingUserIsAConflict(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	h.account(t, "alice", "original-password")

	resp := h.do(t, http.MethodPost, PathPrefix+"admin/users",
		`{"username":"alice","password":"a-different-password"}`, withBearer(token))
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409", resp.StatusCode)
	}
	// The original password still works: the refusal did not half-apply.
	if resp := h.post(t, PathPrefix+"auth/login", loginBody("alice", "original-password")); resp.StatusCode != http.StatusOK {
		t.Fatal("the existing password was overwritten by a refused create")
	}
}

func TestCreateUserValidatesItsBody(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")

	for name, body := range map[string]string{
		"empty":          `{}`,
		"no password":    `{"username":"alice"}`,
		"no username":    `{"password":"correct-horse-battery-staple"}`,
		"blank username": `{"username":"   ","password":"correct-horse-battery-staple"}`,
		"not json":       `nope`,
		"unknown field":  `{"username":"alice","password":"x","admin":true}`,
	} {
		resp := h.do(t, http.MethodPost, PathPrefix+"admin/users", body, withBearer(token))
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, resp.StatusCode)
		}
	}
}

// --- modify ---

func TestPatchUserChangesOnlyWhatItWasGiven(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	alice.IsAdmin = true
	if err := h.principals.UpdatePrincipal(context.Background(), alice); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}

	// A patch carrying only a display name must not demote an admin: absent
	// and false are different requests.
	resp := h.do(t, http.MethodPatch, PathPrefix+"admin/users/"+alice.ID,
		`{"display_name":"Alice Cooper"}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	p, _ := decode(t, resp)["principal"].(map[string]interface{})
	if p["display_name"] != "Alice Cooper" {
		t.Fatalf("display_name = %v", p["display_name"])
	}
	// CN-040: a patch that names only the display name changes only that.
	// Roles are assigned through their own endpoint (AUTH-070), so a patch
	// cannot disturb them at all.
	roles, _ := p["roles"].([]interface{})
	found := false
	for _, r := range roles {
		if r == "admin" {
			found = true
		}
	}
	if !found {
		t.Fatalf("roles = %v; the patch disturbed them", roles)
	}
	if h.audit.countOf("principal_modified") != 1 {
		t.Errorf("principal_modified events = %d, want 1", h.audit.countOf("principal_modified"))
	}
}

// CN-040/ID-056: issuer and subject form the identity key. A caller who
// believed they renamed an identity and did not would find out much later.
func TestPatchRefusesTheIdentityKey(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")

	for _, body := range []string{
		`{"subject":"bob"}`,
		`{"issuer":"https://idp.example.com"}`,
		`{"display_name":"Alice","subject":"bob"}`,
	} {
		resp := h.do(t, http.MethodPatch, PathPrefix+"admin/users/"+alice.ID, body, withBearer(token))
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400", body, resp.StatusCode)
		}
		msg, _ := decode(t, resp)["message"].(string)
		if !strings.Contains(msg, "immutable") {
			t.Errorf("%s: message = %q, want it to name the rule", body, msg)
		}
	}
	// And nothing changed on the way through.
	after, err := h.principals.PrincipalByID(context.Background(), alice.ID)
	if err != nil {
		t.Fatalf("PrincipalByID: %v", err)
	}
	if after.Subject != "alice" || after.DisplayName != "alice" {
		t.Fatalf("a refused patch still modified the principal: %+v", after)
	}
}

func TestPatchWithNothingToChangeIsRefused(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")

	resp := h.do(t, http.MethodPatch, PathPrefix+"admin/users/"+alice.ID, `{}`, withBearer(token))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

// --- the last administrator (CN-024) ---

// Without this guard the console can lock everyone out of itself, and the only
// way back is seedadmin against the database file on the server host.
func TestTheLastAdministratorCannotBeRemoved(t *testing.T) {
	h := newWriteHarness(t)
	root, token := h.admin(t, "root")

	for name, req := range map[string]struct{ method, path, body string }{
		"demote":  {http.MethodPatch, "admin/users/" + root.ID, `{"is_admin":false}`},
		"suspend": {http.MethodPost, "admin/users/" + root.ID + "/suspend", ""},
		"delete":  {http.MethodDelete, "admin/users/" + root.ID, ""},
	} {
		resp := h.do(t, req.method, PathPrefix+req.path, req.body, withBearer(token))
		if resp.StatusCode != http.StatusConflict {
			t.Errorf("%s the last admin = %d, want 409", name, resp.StatusCode)
			continue
		}
		if msg, _ := decode(t, resp)["message"].(string); !strings.Contains(msg, "last active administrator") {
			t.Errorf("%s: message = %q, want it to say why", name, msg)
		}
	}

	// Still an active admin afterwards.
	after, err := h.principals.PrincipalByID(context.Background(), root.ID)
	if err != nil {
		t.Fatalf("PrincipalByID: %v", err)
	}
	if !after.IsAdmin || after.Status != identity.StatusActive {
		t.Fatalf("the last administrator was removed after all: %+v", after)
	}
}

// With a second administrator the same operations are allowed: the guard is
// about the last one, not about administrators.
func TestASecondAdministratorMakesTheFirstRemovable(t *testing.T) {
	h := newWriteHarness(t)
	root, token := h.admin(t, "root")
	h.admin(t, "second")

	resp := h.do(t, http.MethodPatch, PathPrefix+"admin/users/"+root.ID, `{"is_admin":false}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("demote with two admins = %d, want 200", resp.StatusCode)
	}
	after, err := h.principals.PrincipalByID(context.Background(), root.ID)
	if err != nil {
		t.Fatalf("PrincipalByID: %v", err)
	}
	if after.IsAdmin {
		t.Fatal("the demotion did not take")
	}
}

// roleAdmin makes an administrator the way the seed, `admin role grant` and
// an OIDC claim do: by granting the role, with no admin flag.
func (h *writeHarness) roleAdmin(t *testing.T, username string) (*identity.Principal, string) {
	t.Helper()
	p := h.account(t, username, "correct-horse-battery-staple")
	if err := sqlitestore.NewRoleStore(h.db.Ent).GrantRole(context.Background(), p.ID, identity.RoleAdmin, ""); err != nil {
		t.Fatalf("GrantRole: %v", err)
	}
	return p, h.tokenFor(t, username)
}

func (h *writeHarness) rolesOf(t *testing.T, principalID string) []string {
	t.Helper()
	roles, err := sqlitestore.NewRoleStore(h.db.Ent).RolesOf(context.Background(), principalID)
	if err != nil {
		t.Fatalf("RolesOf: %v", err)
	}
	return roles
}

func TestRenamingTheOnlyAdministratorLeavesThemAdministrator(t *testing.T) {
	// A rename used to rewrite the roles from the admin flag, which a
	// role-granted administrator does not carry: the deployment's only
	// administrator renamed themself and was left a plain user.
	h := newWriteHarness(t)
	root, token := h.roleAdmin(t, "root")

	resp := h.do(t, http.MethodPatch, PathPrefix+"admin/users/"+root.ID, `{"display_name":"Root"}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename = %d, want 200", resp.StatusCode)
	}
	if roles := h.rolesOf(t, root.ID); !slices.Contains(roles, identity.RoleAdmin) {
		t.Fatalf("roles after renaming the only administrator = %v", roles)
	}
}

func TestRenamingAUserWithNoRoleGivesThemNone(t *testing.T) {
	// Taking every role away is how an administrator stops an account making
	// credentials; a rename must not hand the `user` role back.
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	if resp := h.do(t, http.MethodDelete, PathPrefix+"admin/users/"+alice.ID+"/roles/user", "", withBearer(token)); resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke = %d", resp.StatusCode)
	}

	resp := h.do(t, http.MethodPatch, PathPrefix+"admin/users/"+alice.ID, `{"display_name":"Alice Cooper"}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename = %d, want 200", resp.StatusCode)
	}
	if roles := h.rolesOf(t, alice.ID); len(roles) != 0 {
		t.Fatalf("roles after renaming an account with none = %v", roles)
	}
}

func TestDemotingARoleGrantedAdministratorIsGuardedAndTakes(t *testing.T) {
	// The flag false and the role held used to read as "not an
	// administrator", so is_admin:false was a silent no-op on exactly the
	// administrators the console shows a demote button for.
	h := newWriteHarness(t)
	root, token := h.roleAdmin(t, "root")

	resp := h.do(t, http.MethodPatch, PathPrefix+"admin/users/"+root.ID, `{"is_admin":false}`, withBearer(token))
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("demoting the only administrator = %d, want 409", resp.StatusCode)
	}

	h.roleAdmin(t, "second")
	resp = h.do(t, http.MethodPatch, PathPrefix+"admin/users/"+root.ID, `{"is_admin":false}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("demote with two administrators = %d, want 200", resp.StatusCode)
	}
	roles := h.rolesOf(t, root.ID)
	if slices.Contains(roles, identity.RoleAdmin) || !slices.Contains(roles, identity.RoleUser) {
		t.Fatalf("roles after the demotion = %v, want user only", roles)
	}
}

// --- suspend and resume ---

// ID-057: suspension takes effect across every credential, and the channels are
// closed before the call returns.
func TestSuspendClosesChannelsAndConsoleSessions(t *testing.T) {
	h := newWriteHarness(t)
	_, adminToken := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	aliceToken := h.tokenFor(t, "alice")

	laptop := h.deviceKey(t, alice.ID, "laptop")
	h.live.conns = []Connection{{
		SessionID: "s1", PrincipalID: alice.ID, CredentialID: laptop.ID,
		Prefix: "demo", StartedAt: time.Now(),
	}}

	resp := h.do(t, http.MethodPost, PathPrefix+"admin/users/"+alice.ID+"/suspend", "", withBearer(adminToken))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	body := decode(t, resp)
	if got, _ := body["closed_tunnels"].(float64); got != 1 {
		t.Errorf("closed_tunnels = %v, want 1", body["closed_tunnels"])
	}
	if len(h.channels.closedCreds) == 0 {
		t.Fatal("suspension returned without closing any channel (ID-057)")
	}
	if h.channels.closedCreds[0].reason != string(identity.CloseReasonRevoked) {
		t.Errorf("close reason = %q, want revoked", h.channels.closedCreds[0].reason)
	}

	// The suspended user is out of the console immediately, and cannot log
	// back in.
	if resp := h.get(t, PathPrefix+"me", withBearer(aliceToken)); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("suspended user session = %d, want 401", resp.StatusCode)
	}
	if resp := h.post(t, PathPrefix+"auth/login", loginBody("alice", "correct-horse-battery-staple")); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("suspended user login = %d, want 401", resp.StatusCode)
	}
	if h.audit.countOf("principal_suspended") != 1 {
		t.Errorf("principal_suspended events = %d, want 1", h.audit.countOf("principal_suspended"))
	}

	// Resume restores access. Suspension did not revoke the credentials, which
	// is the difference between suspending an account and ending it.
	resp = h.do(t, http.MethodPost, PathPrefix+"admin/users/"+alice.ID+"/resume", "", withBearer(adminToken))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resume = %d, want 200", resp.StatusCode)
	}
	key, err := h.keys.DeviceKeyByID(context.Background(), laptop.ID)
	if err != nil {
		t.Fatalf("DeviceKeyByID: %v", err)
	}
	if key.IsRevoked() {
		t.Fatal("suspension revoked the device key; resume cannot undo that")
	}
	if resp := h.post(t, PathPrefix+"auth/login", loginBody("alice", "correct-horse-battery-staple")); resp.StatusCode != http.StatusOK {
		t.Fatal("a resumed user still cannot log in")
	}
}

// AUTH-054: an account awaiting approval becomes active only through approval,
// which needs users:approve and records user_approved. Resume used to set any
// non-active status to active, so users:suspend alone could admit a pending
// sign-up -- directly, or by suspending it first and resuming it after.
func TestAPendingAccountIsNeitherResumedNorSuspended(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	pending := &identity.Principal{
		ID: "pending-carol", DisplayName: "carol", Status: identity.StatusPendingApproval, CreatedAt: time.Now().UTC(),
	}
	if err := h.principals.CreatePrincipal(context.Background(), pending); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}

	for _, action := range []string{"resume", "suspend"} {
		resp := h.do(t, http.MethodPost, PathPrefix+"admin/users/"+pending.ID+"/"+action, "", withBearer(token))
		if resp.StatusCode != http.StatusConflict {
			t.Errorf("%s of a pending account = %d, want 409", action, resp.StatusCode)
		}
		p, err := h.principals.PrincipalByID(context.Background(), pending.ID)
		if err != nil {
			t.Fatalf("PrincipalByID: %v", err)
		}
		if p.Status != identity.StatusPendingApproval {
			t.Fatalf("after %s the account is %s, want still awaiting approval", action, p.Status)
		}
	}
	for _, event := range []string{"principal_resumed", "principal_suspended"} {
		if n := h.audit.countOf(event); n != 0 {
			t.Errorf("%s events = %d, want 0", event, n)
		}
	}
}

func TestSuspendingATwiceSuspendedUserIsHarmless(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")

	for i := 0; i < 2; i++ {
		if resp := h.do(t, http.MethodPost, PathPrefix+"admin/users/"+alice.ID+"/suspend", "", withBearer(token)); resp.StatusCode != http.StatusOK {
			t.Fatalf("attempt %d = %d, want 200", i, resp.StatusCode)
		}
	}
	// The second one is not an administrative action, so it is not recorded as
	// one: an audit trail full of no-ops is harder to read, not safer.
	if got := h.audit.countOf("principal_suspended"); got != 1 {
		t.Errorf("principal_suspended events = %d, want 1", got)
	}
}

// --- delete ---

func TestDeleteTakesTheTunnelsWithTheUserInOneCall(t *testing.T) {
	// AUTH-061 and the rewritten ID-051: live tunnels do not block the delete,
	// and there is no second flag to pass. This used to answer 409 and ask for
	// cascade=true; the cascade branch was where the 500 lived, closing the
	// tunnels and then failing to remove the account.
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	h.live.conns = []Connection{{
		SessionID: "s1", PrincipalID: alice.ID, CredentialID: "c1",
		Prefix: "demo", PublicHost: "demo.tunnel.example.com", StartedAt: time.Now(),
	}}

	resp := h.do(t, http.MethodDelete, PathPrefix+"admin/users/"+alice.ID, "", withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: a live tunnel must not block the delete", resp.StatusCode)
	}
	body := decode(t, resp)
	if body["closed_tunnels"] != float64(1) {
		t.Errorf("closed_tunnels = %v, want 1", body["closed_tunnels"])
	}
	if len(h.channels.closedCreds) == 0 {
		t.Error("the delete closed no channels")
	}
	if _, err := h.principals.PrincipalByID(context.Background(), alice.ID); err == nil {
		t.Fatal("the principal survived the delete")
	}
	if h.audit.countOf("principal_deleted") != 1 {
		t.Errorf("principal_deleted events = %d, want 1", h.audit.countOf("principal_deleted"))
	}
}

func TestDeletingAUserWhoHoldsACredentialSucceeds(t *testing.T) {
	// The measured 500: credentials are revoked and not deleted, so the row
	// outlived the principal and the foreign key of the day rejected the
	// delete -- after the tunnels had already been closed (AUTH-063).
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	h.deviceKey(t, alice.ID, "laptop")
	h.apiKey(t, alice.ID, "ci")

	resp := h.do(t, http.MethodDelete, PathPrefix+"admin/users/"+alice.ID, "", withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %v", resp.StatusCode, decode(t, resp))
	}
	if _, err := h.principals.PrincipalByID(context.Background(), alice.ID); err == nil {
		t.Fatal("the principal survived the delete")
	}
}

// ID-059/AUD-012: deletion removes the account, not the record of what it did.
func TestDeleteKeepsTheAuditTrail(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	before := len(h.audit.events)

	if resp := h.do(t, http.MethodDelete, PathPrefix+"admin/users/"+alice.ID, "", withBearer(token)); resp.StatusCode != http.StatusOK {
		t.Fatalf("delete = %d, want 200", resp.StatusCode)
	}
	if len(h.audit.events) <= before {
		t.Fatal("the deletion was not audited")
	}
	last := h.audit.events[len(h.audit.events)-1]
	if last.eventType != "principal_deleted" {
		t.Fatalf("last event = %q", last.eventType)
	}
	// The event carries who they were, because nothing else does any more.
	if last.detail["subject"] != "alice" {
		t.Errorf("the deletion event does not name the subject: %v", last.detail)
	}
	if last.principalID != alice.ID {
		t.Errorf("event principal = %q, want %q", last.principalID, alice.ID)
	}
}

// --- tunnel credential revocation ---

// tunnelKeyKind is one of the two credentials of AUTH-001, as the revocation
// tests need it: how to make one, where its routes are, and how to read back
// whether it is revoked.
type tunnelKeyKind struct {
	name    string
	segment string // the path segment: devicekeys or apikeys
	list    string // the field the list answers in
	make    func(h *writeHarness, t *testing.T, principalID, label string) string
	revoked func(h *writeHarness, t *testing.T, id string) bool
	reason  func(h *writeHarness, t *testing.T, id string) string
}

var tunnelKeyKinds = []tunnelKeyKind{
	{
		name: "device key", segment: "devicekeys", list: "device_keys",
		make: func(h *writeHarness, t *testing.T, principalID, label string) string {
			return h.deviceKey(t, principalID, label).ID
		},
		revoked: func(h *writeHarness, t *testing.T, id string) bool {
			k, err := h.keys.DeviceKeyByID(context.Background(), id)
			if err != nil {
				t.Fatalf("DeviceKeyByID: %v", err)
			}
			return k.IsRevoked()
		},
		reason: func(h *writeHarness, t *testing.T, id string) string {
			k, err := h.keys.DeviceKeyByID(context.Background(), id)
			if err != nil {
				t.Fatalf("DeviceKeyByID: %v", err)
			}
			return k.RevokeReason
		},
	},
	{
		name: "API key", segment: "apikeys", list: "api_keys",
		make: func(h *writeHarness, t *testing.T, principalID, label string) string {
			return h.apiKey(t, principalID, label).ID
		},
		revoked: func(h *writeHarness, t *testing.T, id string) bool {
			k, err := h.keys.APIKeyByID(context.Background(), id)
			if err != nil {
				t.Fatalf("APIKeyByID: %v", err)
			}
			return k.IsRevoked()
		},
		reason: func(h *writeHarness, t *testing.T, id string) string {
			k, err := h.keys.APIKeyByID(context.Background(), id)
			if err != nil {
				t.Fatalf("APIKeyByID: %v", err)
			}
			return k.RevokeReason
		},
	},
}

// CN-063: a user may revoke only their own keys, and the check is against the
// session, not a parameter.
func TestAUserCannotRevokeSomebodyElsesKey(t *testing.T) {
	for _, kind := range tunnelKeyKinds {
		t.Run(kind.name, func(t *testing.T) {
			h := newWriteHarness(t)
			alice := h.account(t, "alice", "correct-horse-battery-staple")
			bob := h.account(t, "bob", "correct-horse-battery-staple")
			aliceToken := h.tokenFor(t, "alice")
			bobKey := kind.make(h, t, bob.ID, "bob-laptop")
			aliceKey := kind.make(h, t, alice.ID, "alice-laptop")

			// Bob's key, by id, through Alice's own route.
			resp := h.do(t, http.MethodDelete, PathPrefix+"me/"+kind.segment+"/"+bobKey, "", withBearer(aliceToken))
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("revoking another user's %s = %d, want 404", kind.name, resp.StatusCode)
			}
			if kind.revoked(h, t, bobKey) {
				t.Fatalf("another user's %s was revoked", kind.name)
			}

			// Her own goes, and the channels it holds are closed as revoked.
			resp = h.do(t, http.MethodDelete, PathPrefix+"me/"+kind.segment+"/"+aliceKey, "", withBearer(aliceToken))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("revoking her own %s = %d, want 200", kind.name, resp.StatusCode)
			}
			if !kind.revoked(h, t, aliceKey) {
				t.Fatalf("the %s was not revoked", kind.name)
			}
			if len(h.channelMap.closed) != 1 || h.channelMap.closed[0] != (closedChannel{aliceKey, "revoked"}) {
				t.Errorf("closed = %v, want %s's channels closed as revoked", h.channelMap.closed, aliceKey)
			}
			// The reason was recorded before the revoke closed anything, so the
			// session row says revoked rather than error (AUD-002).
			if len(h.channels.marked) != 1 || h.channels.marked[0] != (closedChannel{aliceKey, "revoked"}) {
				t.Errorf("marked = %v, want the revocation reason recorded first", h.channels.marked)
			}
			// CN-061: revoked, not deleted -- it is still listed.
			list, _ := decode(t, h.get(t, PathPrefix+"me/"+kind.segment, withBearer(aliceToken)))[kind.list].([]interface{})
			if len(list) != 1 {
				t.Fatalf("%s after revocation = %d, want 1 still listed", kind.list, len(list))
			}
		})
	}
}

// What an administrator may do to another user's key, they do on that user's
// admin route. Their own /me route does not reach it, whatever they may do
// (CN-022).
func TestAnAdminRevokesAnotherUsersKeyOnTheirAdminRoute(t *testing.T) {
	for _, kind := range tunnelKeyKinds {
		t.Run(kind.name, func(t *testing.T) {
			h := newWriteHarness(t)
			_, token := h.admin(t, "root")
			alice := h.account(t, "alice", "correct-horse-battery-staple")
			key := kind.make(h, t, alice.ID, "laptop")

			resp := h.do(t, http.MethodDelete, PathPrefix+"me/"+kind.segment+"/"+key, "", withBearer(token))
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("another user's %s through the admin's own route = %d, want 404", kind.name, resp.StatusCode)
			}
			if kind.revoked(h, t, key) {
				t.Fatalf("a /me route revoked another user's %s", kind.name)
			}

			resp = h.do(t, http.MethodDelete,
				PathPrefix+"admin/users/"+alice.ID+"/"+kind.segment+"/"+key, "", withBearer(token))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			if !kind.revoked(h, t, key) {
				t.Fatalf("the %s was not revoked", kind.name)
			}
			if h.audit.countOf("credential_revoked") != 1 {
				t.Errorf("credential_revoked events = %d, want 1", h.audit.countOf("credential_revoked"))
			}
			// CN-023: the trail says who did it, not only to whom.
			for _, e := range h.audit.events {
				if e.eventType != "credential_revoked" {
					continue
				}
				if e.detail["actor_subject"] != "root" {
					t.Errorf("event does not name the acting principal: %v", e.detail)
				}
				if e.principalID != alice.ID {
					t.Errorf("event principal = %q, want the affected user %q", e.principalID, alice.ID)
				}
			}

			// Revoking it again changes nothing, and is not recorded as if it had.
			resp = h.do(t, http.MethodDelete,
				PathPrefix+"admin/users/"+alice.ID+"/"+kind.segment+"/"+key, "", withBearer(token))
			if resp.StatusCode != http.StatusOK || decode(t, resp)["already"] != true {
				t.Errorf("a second revocation = %d, want 200 with already", resp.StatusCode)
			}
			if h.audit.countOf("credential_revoked") != 1 {
				t.Errorf("credential_revoked events after a second revocation = %d, want 1",
					h.audit.countOf("credential_revoked"))
			}
		})
	}
}

// A key id from another user must not be revocable through the admin route of
// the user it does not belong to either.
func TestTheAdminKeyRouteChecksTheOwner(t *testing.T) {
	for _, kind := range tunnelKeyKinds {
		t.Run(kind.name, func(t *testing.T) {
			h := newWriteHarness(t)
			_, token := h.admin(t, "root")
			alice := h.account(t, "alice", "correct-horse-battery-staple")
			bob := h.account(t, "bob", "correct-horse-battery-staple")
			bobKey := kind.make(h, t, bob.ID, "bob-laptop")

			resp := h.do(t, http.MethodDelete,
				PathPrefix+"admin/users/"+alice.ID+"/"+kind.segment+"/"+bobKey, "", withBearer(token))
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("status = %d, want 404", resp.StatusCode)
			}
			if kind.revoked(h, t, bobKey) {
				t.Fatalf("a %s was revoked through the wrong user's route", kind.name)
			}
		})
	}
}

// A revocation may say why, in its body. The reason is kept on the key and in
// the audit record; without one the key records the default, as every caller
// that predates the body expects.
func TestARevocationRecordsTheReasonItWasGiven(t *testing.T) {
	for _, kind := range tunnelKeyKinds {
		t.Run(kind.name, func(t *testing.T) {
			h := newWriteHarness(t)
			_, token := h.admin(t, "root")
			alice := h.account(t, "alice", "correct-horse-battery-staple")
			route := func(key string) string {
				return PathPrefix + "admin/users/" + alice.ID + "/" + kind.segment + "/" + key
			}

			stated := kind.make(h, t, alice.ID, "lost-laptop")
			// 200 characters, each more than one byte: the limit counts characters.
			long := strings.Repeat("鑰", 200)
			resp := h.do(t, http.MethodDelete, route(stated), `{"reason":"  `+long+`  "}`, withBearer(token))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("revoke with a reason = %d, want 200: %v", resp.StatusCode, decode(t, resp))
			}
			if got := kind.reason(h, t, stated); got != long {
				t.Errorf("revoke_reason = %q, want the stated reason, trimmed", got)
			}
			var audited bool
			for _, e := range h.audit.events {
				if e.eventType == "credential_revoked" && e.detail["credential_id"] == stated {
					audited = e.detail["reason"] == long
				}
			}
			if !audited {
				t.Errorf("the audit record does not carry the reason: %v", h.audit.events)
			}

			unstated := kind.make(h, t, alice.ID, "old-desktop")
			if resp := h.do(t, http.MethodDelete, route(unstated), "", withBearer(token)); resp.StatusCode != http.StatusOK {
				t.Fatalf("revoke with no body = %d, want 200", resp.StatusCode)
			}
			if got := kind.reason(h, t, unstated); got != "revoked from the console" {
				t.Errorf("revoke_reason with no reason = %q, want the default", got)
			}

			for name, body := range map[string]string{
				"too long":          `{"reason":"` + long + `x"}`,
				"a line break":      `{"reason":"lost\nlaptop"}`,
				"an escape":         `{"reason":"\u001b[31mred"}`,
				"an unknown field":  `{"reson":"typo"}`,
				"not a JSON object": `lost laptop`,
			} {
				refused := kind.make(h, t, alice.ID, "refused-"+strings.ReplaceAll(name, " ", "-"))
				resp := h.do(t, http.MethodDelete, route(refused), body, withBearer(token))
				if resp.StatusCode != http.StatusBadRequest {
					t.Errorf("%s: status = %d, want 400", name, resp.StatusCode)
				}
				if kind.revoked(h, t, refused) {
					t.Errorf("%s: the %s was revoked although the request was refused", name, kind.name)
				}
			}
		})
	}
}

// --- closing connections ---

// CN-053/CN-054/CN-055 through the API: one session, the owner reason, and the
// prefix freed rather than held.
func TestClosingMyConnection(t *testing.T) {
	h := newWriteHarness(t)
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	token := h.tokenFor(t, "alice")
	h.channels.refs["s1"] = LiveConnectionRef{PrincipalID: alice.ID, CredentialID: "c1", Prefix: "demo"}

	resp := h.do(t, http.MethodPost, PathPrefix+"me/connections/s1/close", "", withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	body := decode(t, resp)
	if body["closed"] != "s1" {
		t.Errorf("closed = %v, want s1", body["closed"])
	}
	if body["reason"] != "closed_by_owner" {
		t.Errorf("reason = %v, want closed_by_owner (CN-054)", body["reason"])
	}
	if body["prefix_released"] != true {
		t.Error("the prefix was not released (CN-055)")
	}
	if len(h.channels.closedSession) != 1 || h.channels.closedSession[0].sessionID != "s1" {
		t.Fatalf("closed sessions = %v", h.channels.closedSession)
	}
	if h.channels.closedSession[0].reason != "closed_by_owner" {
		t.Errorf("close reason = %q, want closed_by_owner", h.channels.closedSession[0].reason)
	}
	if len(h.releaser.released) != 1 || h.releaser.released[0] != "demo/c1" {
		t.Fatalf("released = %v, want the prefix and credential of that session", h.releaser.released)
	}
	if h.audit.countOf("connection_closed") != 1 {
		t.Errorf("connection_closed events = %d, want 1", h.audit.countOf("connection_closed"))
	}
}

// CN-022 applied to a mutation: the session id is a parameter, so the owner
// check has to be real.
func TestAUserCannotCloseSomebodyElsesConnection(t *testing.T) {
	h := newWriteHarness(t)
	h.account(t, "alice", "correct-horse-battery-staple")
	bob := h.account(t, "bob", "correct-horse-battery-staple")
	aliceToken := h.tokenFor(t, "alice")
	h.channels.refs["s-bob"] = LiveConnectionRef{PrincipalID: bob.ID, CredentialID: "c-bob", Prefix: "bob-app"}

	resp := h.do(t, http.MethodPost, PathPrefix+"me/connections/s-bob/close", "", withBearer(aliceToken))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	if len(h.channels.closedSession) != 0 {
		t.Fatal("another user connection was closed")
	}
	if len(h.releaser.released) != 0 {
		t.Fatal("another user prefix was released")
	}
}

func TestAnAdminCanCloseAnyConnection(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	bob := h.account(t, "bob", "correct-horse-battery-staple")
	h.channels.refs["s-bob"] = LiveConnectionRef{PrincipalID: bob.ID, CredentialID: "c-bob", Prefix: "bob-app"}

	resp := h.do(t, http.MethodPost, PathPrefix+"admin/connections/s-bob/close", "", withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if len(h.channels.closedSession) != 1 {
		t.Fatalf("closed = %v, want one", h.channels.closedSession)
	}
}

func TestClosingAnUnknownConnectionIsNotFound(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")

	resp := h.do(t, http.MethodPost, PathPrefix+"admin/connections/nope/close", "", withBearer(token))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	// CN-052: a session that is live on another node is not this node's to
	// close, and the message says so rather than implying it does not exist.
	if msg, _ := decode(t, resp)["message"].(string); !strings.Contains(msg, "this node") {
		t.Errorf("message = %q, want it to say the close is node-local", msg)
	}
}

// --- authorisation over the whole mutation surface ---

func TestEveryMutationRequiresTheRightCaller(t *testing.T) {
	h := newWriteHarness(t)
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	token := h.tokenFor(t, "alice")

	adminOnly := []struct{ method, path, body string }{
		{http.MethodPost, "admin/users", `{"username":"x","password":"y"}`},
		{http.MethodPatch, "admin/users/" + alice.ID, `{"display_name":"x"}`},
		{http.MethodDelete, "admin/users/" + alice.ID, ""},
		{http.MethodPost, "admin/users/" + alice.ID + "/suspend", ""},
		{http.MethodPost, "admin/users/" + alice.ID + "/resume", ""},
		{http.MethodDelete, "admin/users/" + alice.ID + "/devicekeys/c1", ""},
		{http.MethodDelete, "admin/users/" + alice.ID + "/apikeys/c1", ""},
		{http.MethodPost, "admin/connections/s1/close", ""},
	}
	for _, tc := range adminOnly {
		resp := h.do(t, tc.method, PathPrefix+tc.path, tc.body, withBearer(token))
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s as a non-admin = %d, want 403", tc.method, tc.path, resp.StatusCode)
		}
	}
	for _, tc := range adminOnly {
		resp := h.do(t, tc.method, PathPrefix+tc.path, tc.body)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s unauthenticated = %d, want 401", tc.method, tc.path, resp.StatusCode)
		}
	}
	// The user routes need a session too.
	for _, tc := range []struct{ method, path string }{
		{http.MethodDelete, "me/devicekeys/c1"},
		{http.MethodDelete, "me/apikeys/c1"},
		{http.MethodPost, "me/connections/s1/close"},
	} {
		resp := h.do(t, tc.method, PathPrefix+tc.path, "")
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s unauthenticated = %d, want 401", tc.method, tc.path, resp.StatusCode)
		}
	}
}

func TestTheUserListSaysWhoAnExternalAccountIs(t *testing.T) {
	// AUTH-041 moved (issuer, subject) off the principal row into
	// external_identity. The list kept reading the principal, so every
	// externally-authenticated account came back with both fields empty and
	// rendered on screen as a bare separator: a users page that cannot say who
	// its users are.
	h := newWriteHarness(t)
	_, adminToken := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")

	ids := sqlitestore.NewIdentityStore(h.db.Ent)
	if err := ids.CreateIdentity(context.Background(), &identity.ExternalIdentity{
		ID: "e1", PrincipalID: alice.ID, Issuer: "https://idp.example.com",
		Subject: "alice-at-idp", Email: "alice@example.com", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("CreateIdentity: %v", err)
	}

	resp := h.do(t, http.MethodGet, PathPrefix+"admin/users", "", withBearer(adminToken))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var out struct {
		Users []struct {
			ID         string `json:"id"`
			Identities []struct {
				Issuer  string `json:"issuer"`
				Subject string `json:"subject"`
			} `json:"identities"`
		} `json:"users"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var found bool
	for _, u := range out.Users {
		if u.ID != alice.ID {
			continue
		}
		found = true
		if len(u.Identities) != 1 {
			t.Fatalf("alice has %d identities in the response, want 1", len(u.Identities))
		}
		if u.Identities[0].Subject != "alice-at-idp" || u.Identities[0].Issuer != "https://idp.example.com" {
			t.Errorf("identity = %+v", u.Identities[0])
		}
	}
	if !found {
		t.Fatal("alice missing from the list")
	}
}

// signInSources reads every identity in a response as issuer -> provider, for
// the tests below. Absent and empty are the same answer: no name.
func signInSources(t *testing.T, resp *http.Response, pick func(body map[string]any) []any) map[string]string {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	out := map[string]string{}
	for _, raw := range pick(body) {
		ident, _ := raw.(map[string]any)
		issuer, _ := ident["issuer"].(string)
		provider, _ := ident["provider"].(string)
		out[issuer] = provider
	}
	return out
}

func identitiesOfUser(id string) func(map[string]any) []any {
	return func(body map[string]any) []any {
		var out []any
		users, _ := body["users"].([]any)
		pending, _ := body["pending"].([]any)
		for _, raw := range append(users, pending...) {
			u, _ := raw.(map[string]any)
			if u["id"] == id {
				ids, _ := u["identities"].([]any)
				out = append(out, ids...)
			}
		}
		return out
	}
}

func TestEverySignInIsNamedByTheProviderItCameThrough(t *testing.T) {
	// The users page rendered an OIDC account as "<subject> · <issuer>": a
	// 64-character hash and a URL, neither of which an administrator chose or
	// recognises. The provider's display name is the one thing on the login
	// page they did choose, so each identity carries it -- in the user list,
	// in the account's own list of sign-ins, and in the approval queue, where
	// where a sign-in came from is the whole basis for deciding.
	h := newWriteHarness(t)
	_, adminToken := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	pending := &identity.Principal{
		ID: "pending-carol", DisplayName: "carol", Status: identity.StatusPendingApproval, CreatedAt: time.Now().UTC(),
	}
	if err := h.principals.CreatePrincipal(context.Background(), pending); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	ids := sqlitestore.NewIdentityStore(h.db.Ent)
	h.handler.Users = &identity.UserService{Principals: h.principals, Identities: ids}
	for _, e := range []*identity.ExternalIdentity{
		{ID: "e1", PrincipalID: alice.ID, Issuer: "https://idp.example.com/app/", Subject: strings.Repeat("a1", 32)},
		// The provider this one came through has since been deleted.
		{ID: "e2", PrincipalID: alice.ID, Issuer: "https://gone.example.com", Subject: "alice-gone"},
		{ID: "e3", PrincipalID: pending.ID, Issuer: "https://idp.example.com/app/", Subject: "carol-at-idp"},
	} {
		e.CreatedAt = time.Now()
		if err := ids.CreateIdentity(context.Background(), e); err != nil {
			t.Fatalf("CreateIdentity %s: %v", e.ID, err)
		}
	}
	h.oidcAdmin.list = []OIDCProviderView{
		{ID: "corp", DisplayName: "Corp SSO", Issuer: "https://idp.example.com/app/", Source: OIDCSourceConfig},
		// A second client of the same IdP. The first in the registry's order
		// names the issuer, so the answer does not change between requests.
		{ID: "corp-cli", DisplayName: "Corp SSO (second client)", Issuer: "https://idp.example.com/app/", Source: OIDCSourceUI},
		// No display name: the id is what the login page shows, so it is the name.
		{ID: "unnamed", Issuer: "https://unnamed.example.com", Source: OIDCSourceUI},
	}
	want := map[string]string{"https://idp.example.com/app/": "Corp SSO", "https://gone.example.com": ""}

	got := signInSources(t, h.do(t, http.MethodGet, PathPrefix+"admin/users", "", withBearer(adminToken)), identitiesOfUser(alice.ID))
	if !maps.Equal(got, want) {
		t.Errorf("user list: alice's sign-ins = %v, want %v", got, want)
	}

	got = signInSources(t, h.do(t, http.MethodGet, PathPrefix+"admin/users/"+alice.ID, "", withBearer(adminToken)),
		func(body map[string]any) []any {
			p, _ := body["principal"].(map[string]any)
			ids, _ := p["identities"].([]any)
			return ids
		})
	if !maps.Equal(got, want) {
		t.Errorf("user detail: alice's sign-ins = %v, want %v", got, want)
	}

	aliceToken := h.tokenFor(t, "alice")
	got = signInSources(t, h.do(t, http.MethodGet, PathPrefix+"me/identities", "", withBearer(aliceToken)),
		func(body map[string]any) []any { ids, _ := body["identities"].([]any); return ids })
	if !maps.Equal(got, want) {
		t.Errorf("own sign-ins = %v, want %v", got, want)
	}

	got = signInSources(t, h.do(t, http.MethodGet, PathPrefix+"admin/users/pending", "", withBearer(adminToken)), identitiesOfUser(pending.ID))
	if want := map[string]string{"https://idp.example.com/app/": "Corp SSO"}; !maps.Equal(got, want) {
		t.Errorf("approval queue: carol's sign-ins = %v, want %v", got, want)
	}

	// The id stands in for a missing display name, as on the login page.
	if err := ids.CreateIdentity(context.Background(), &identity.ExternalIdentity{
		ID: "e4", PrincipalID: alice.ID, Issuer: "https://unnamed.example.com", Subject: "alice-unnamed", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("CreateIdentity e4: %v", err)
	}
	got = signInSources(t, h.do(t, http.MethodGet, PathPrefix+"me/identities", "", withBearer(aliceToken)),
		func(body map[string]any) []any { ids, _ := body["identities"].([]any); return ids })
	if got["https://unnamed.example.com"] != "unnamed" {
		t.Errorf("a provider without a display name is named %q, want its id", got["https://unnamed.example.com"])
	}
}

func TestAProviderListThatCannotBeReadCostsTheNamesNotThePage(t *testing.T) {
	// The names are a convenience over the issuer. If the provider list cannot
	// be read, the user list still answers, with issuers and no names, rather
	// than failing the page an administrator needs to act on an account.
	h := newWriteHarness(t)
	_, adminToken := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	ids := sqlitestore.NewIdentityStore(h.db.Ent)
	if err := ids.CreateIdentity(context.Background(), &identity.ExternalIdentity{
		ID: "e1", PrincipalID: alice.ID, Issuer: "https://idp.example.com", Subject: "alice-at-idp", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("CreateIdentity: %v", err)
	}
	h.oidcAdmin.list = []OIDCProviderView{{ID: "corp", DisplayName: "Corp SSO", Issuer: "https://idp.example.com"}}
	h.oidcAdmin.listErr = errors.New("database is locked")

	got := signInSources(t, h.do(t, http.MethodGet, PathPrefix+"admin/users", "", withBearer(adminToken)), identitiesOfUser(alice.ID))
	if want := map[string]string{"https://idp.example.com": ""}; !maps.Equal(got, want) {
		t.Errorf("alice's sign-ins = %v, want %v", got, want)
	}
}

func TestTheAdministratorFilterFindsRoleGrantedAdmins(t *testing.T) {
	// The filter read the legacy is_admin column, which only the promote path
	// ever sets. An administrator granted the role any other way -- seeded,
	// `admin role grant`, an OIDC claim -- was missing from the answer to
	// "list my administrators", with nothing to say the list was partial.
	h := newWriteHarness(t)
	_, adminToken := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")

	roles := sqlitestore.NewRoleStore(h.db.Ent)
	if err := roles.GrantRole(context.Background(), alice.ID, "admin", "root"); err != nil {
		t.Fatalf("Grant: %v", err)
	}

	resp := h.do(t, http.MethodGet, PathPrefix+"admin/users?role=admin", "", withBearer(adminToken))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var out struct {
		Users []struct {
			ID string `json:"id"`
		} `json:"users"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	got := map[string]bool{}
	for _, u := range out.Users {
		got[u.ID] = true
	}
	if !got[alice.ID] {
		t.Errorf("alice holds the admin role but is missing from ?role=admin (%d listed)", len(out.Users))
	}
}
