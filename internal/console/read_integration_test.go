//go:build integration

package console

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/sqlitestore"
	"github.com/developers-homelab/qalum/internal/server/routing"
)

// read_test.go covers the W2 endpoints at the HTTP layer: who may call them,
// what a bad parameter does, and that a /me route cannot be pointed at someone
// else. The live-view behaviour with a real tunnel is in internal/bootstrap,
// where a real channel exists to be listed.

// fakeLive is a fixed set of connections. The registry itself is tested in
// internal/server; here it stands in so the handler tests can be about the
// handler.
type fakeLive struct {
	// mu: the event stream reads the registry while a test changes it.
	mu    sync.Mutex
	conns []Connection
}

func (f *fakeLive) List() []Connection {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Connection(nil), f.conns...)
}

func (f *fakeLive) set(conns ...Connection) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.conns = conns
}

func (f *fakeLive) ByPrincipal(principalID string) []Connection {
	var out []Connection
	for _, c := range f.List() {
		if c.PrincipalID == principalID {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeLive) CountByPrincipal(principalID string) int { return len(f.ByPrincipal(principalID)) }

func (f *fakeLive) HasChannelFor(credentialID string) bool {
	for _, c := range f.List() {
		if c.CredentialID == credentialID {
			return true
		}
	}
	return false
}

type readHarness struct {
	*apiHarness
	handler *Handler
	live    *fakeLive
	history routing.SessionStore
	keys    *sqlitestore.KeyStore
}

func newReadHarness(t *testing.T) *readHarness {
	t.Helper()
	a := newAPIHarness(t)
	live := &fakeLive{}
	history := routing.NewSessionStore(a.db.Ent)
	keys := sqlitestore.NewKeyStore(a.db.Ent)
	handler := &Handler{
		Sessions:      a.svc,
		Local:         a.accounts,
		Logger:        discardLogger(),
		SecureCookies: true,
		PollInterval:  5 * time.Second,
		NodeID:        "node-under-test",
		Live:          live,
		Directory:     a.principals,
		History:       history,
		Keys:          keys,
		TunnelKeys:    keys,
		Roles:         sqlitestore.NewRoleStore(a.db.Ent),
		Permissions:   sqlitestore.NewPermissions(a.db.Ent),
	}
	srv := httptest.NewServer(handler.Routes())
	t.Cleanup(srv.Close)
	a.srv = srv
	return &readHarness{apiHarness: a, handler: handler, live: live, history: history, keys: keys}
}

// deviceKey records a device key for principalID the way an approved login
// leaves one: the public half only (AUTH-002).
func (h *readHarness) deviceKey(t *testing.T, principalID, hostname string) *identity.DeviceKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	id, err := randomID()
	if err != nil {
		t.Fatalf("randomID: %v", err)
	}
	k := &identity.DeviceKey{
		ID: id, PrincipalID: principalID, PublicKey: pub, Hostname: hostname,
		CreatedAt: time.Now().UTC(),
	}
	if err := h.keys.CreateDeviceKey(context.Background(), k); err != nil {
		t.Fatalf("CreateDeviceKey: %v", err)
	}
	return k
}

// apiKey records an API key for principalID, as the console makes one.
func (h *readHarness) apiKey(t *testing.T, principalID, label string) *identity.APIKey {
	t.Helper()
	_, hash, err := identity.NewAPIKeySecret()
	if err != nil {
		t.Fatalf("NewAPIKeySecret: %v", err)
	}
	id, err := randomID()
	if err != nil {
		t.Fatalf("randomID: %v", err)
	}
	k := &identity.APIKey{ID: id, PrincipalID: principalID, Label: label, CreatedAt: time.Now().UTC()}
	if err := h.keys.CreateAPIKey(context.Background(), k, hash); err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	return k
}

// admin provisions an account holding the admin flag and returns a token for it.
func (h *readHarness) admin(t *testing.T, username string) (*identity.Principal, string) {
	t.Helper()
	p := h.account(t, username, "correct-horse-battery-staple")
	p.IsAdmin = true
	if err := h.principals.UpdatePrincipal(context.Background(), p); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	return p, h.tokenFor(t, username)
}

func (h *readHarness) tokenFor(t *testing.T, username string) string {
	t.Helper()
	resp := h.post(t, PathPrefix+"auth/login", loginBody(username, "correct-horse-battery-staple"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login %s = %d", username, resp.StatusCode)
	}
	token, _ := decode(t, resp)["access_token"].(string)
	if token == "" {
		t.Fatalf("no token for %s", username)
	}
	return token
}

// --- authorisation ---

// CN-021: every admin endpoint checks the flag, and none of them is reachable
// by an ordinary user. Enumerated rather than spot-checked, because the way
// this fails is one route being registered without the wrapper.
func TestEveryAdminEndpointRequiresTheAdminFlag(t *testing.T) {
	h := newReadHarness(t)
	p := h.account(t, "bob", "correct-horse-battery-staple")
	token := h.tokenFor(t, "bob")

	for _, path := range []string{
		"admin/users",
		"admin/users/" + p.ID,
		"admin/users/" + p.ID + "/devicekeys",
		"admin/users/" + p.ID + "/apikeys",
		"admin/connections",
		"admin/sessions",
	} {
		resp := h.get(t, PathPrefix+path, withBearer(token))
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s as a non-admin = %d, want 403", path, resp.StatusCode)
		}
		body := decode(t, resp)
		if body["error"] != "forbidden" {
			t.Errorf("GET %s error = %v, want forbidden", path, body["error"])
		}
	}

	// Unauthenticated is 401, not 403: the distinction tells a caller whether
	// to log in or to ask for access.
	for _, path := range []string{"admin/users", "me/connections", "me/devicekeys", "me/apikeys"} {
		if resp := h.get(t, PathPrefix+path); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("GET %s unauthenticated = %d, want 401", path, resp.StatusCode)
		}
	}
}

// CN-021 again, in the direction that matters operationally: promotion and
// demotion take effect without reissuing a token.
func TestPromotionAndDemotionTakeEffectOnTheNextRequest(t *testing.T) {
	h := newReadHarness(t)
	p := h.account(t, "bob", "correct-horse-battery-staple")
	token := h.tokenFor(t, "bob")

	if resp := h.get(t, PathPrefix+"admin/users", withBearer(token)); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("before promotion = %d, want 403", resp.StatusCode)
	}
	p.IsAdmin = true
	if err := h.principals.UpdatePrincipal(context.Background(), p); err != nil {
		t.Fatalf("promote: %v", err)
	}
	if resp := h.get(t, PathPrefix+"admin/users", withBearer(token)); resp.StatusCode != http.StatusOK {
		t.Fatalf("after promotion = %d, want 200 -- the same token must now carry admin rights", resp.StatusCode)
	}
	p.IsAdmin = false
	if err := h.principals.UpdatePrincipal(context.Background(), p); err != nil {
		t.Fatalf("demote: %v", err)
	}
	if resp := h.get(t, PathPrefix+"admin/users", withBearer(token)); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("after demotion = %d, want 403 -- the token outlived the demotion", resp.StatusCode)
	}
}

// CN-022: /me has no parameter naming a subject, so there is nothing to
// tamper with. A query parameter that looks like one never reaches anybody
// else's data: it is not a parameter of the listing, and like every unknown
// parameter of a list endpoint it is refused (CN-044).
func TestMeRoutesIgnoreAnyPrincipalParameter(t *testing.T) {
	h := newReadHarness(t)
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	bob := h.account(t, "bob", "correct-horse-battery-staple")
	token := h.tokenFor(t, "alice")

	h.live.conns = []Connection{
		{SessionID: "s-alice", PrincipalID: alice.ID, CredentialID: "c-alice", Prefix: "alice-app", StartedAt: time.Now()},
		{SessionID: "s-bob", PrincipalID: bob.ID, CredentialID: "c-bob", Prefix: "bob-app", StartedAt: time.Now()},
	}

	body := decode(t, h.get(t, PathPrefix+"me/connections", withBearer(token)))
	conns, _ := body["connections"].([]interface{})
	if len(conns) != 1 || conns[0].(map[string]interface{})["principal_id"] != alice.ID {
		t.Fatalf("me/connections = %v, want alice's one connection (CN-022)", conns)
	}
	for _, query := range []string{
		"?principal_id=" + bob.ID,
		"?principal=" + bob.ID,
		"?id=" + bob.ID,
	} {
		resp := h.get(t, PathPrefix+"me/connections"+query, withBearer(token))
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%q: status %d, want 400 -- a subject parameter is no parameter of a /me route", query, resp.StatusCode)
		}
		if strings.Contains(decodeRaw(t, resp), `"principal_id"`) {
			t.Fatalf("%q: the answer carries bob's data", query)
		}
	}
}

// --- users ---

func TestAdminUserListFiltersAndPages(t *testing.T) {
	h := newReadHarness(t)
	_, token := h.admin(t, "root")
	for _, name := range []string{"alice", "bob", "carol"} {
		h.account(t, name, "correct-horse-battery-staple")
	}
	suspended := h.account(t, "dave", "correct-horse-battery-staple")
	if err := h.principals.SetPrincipalStatus(context.Background(), suspended.ID, identity.StatusSuspended); err != nil {
		t.Fatalf("suspend: %v", err)
	}

	all := decode(t, h.get(t, PathPrefix+"admin/users", withBearer(token)))
	users, _ := all["users"].([]interface{})
	if len(users) != 5 {
		t.Fatalf("users = %d, want 5", len(users))
	}

	onlySuspended := decode(t, h.get(t, PathPrefix+"admin/users?status=suspended", withBearer(token)))
	users, _ = onlySuspended["users"].([]interface{})
	if len(users) != 1 {
		t.Fatalf("suspended users = %d, want 1", len(users))
	}

	onlyAdmins := decode(t, h.get(t, PathPrefix+"admin/users?role=admin", withBearer(token)))
	users, _ = onlyAdmins["users"].([]interface{})
	if len(users) != 1 {
		t.Fatalf("admin users = %d, want 1", len(users))
	}

	// Paging: a limit smaller than the set yields a cursor that continues it.
	firstPage := decode(t, h.get(t, PathPrefix+"admin/users?limit=2", withBearer(token)))
	users, _ = firstPage["users"].([]interface{})
	cursor, _ := firstPage["next_cursor"].(string)
	if len(users) != 2 || cursor == "" {
		t.Fatalf("first page = %d users, cursor %q; want 2 and a cursor", len(users), cursor)
	}
	secondPage := decode(t, h.get(t, PathPrefix+"admin/users?limit=2&cursor="+cursor, withBearer(token)))
	users, _ = secondPage["users"].([]interface{})
	if len(users) != 2 {
		t.Fatalf("second page = %d users, want 2", len(users))
	}
}

// The roles page finds people by name or account, and lists who holds a role
// (CN-044's list shape; the user list filters status and role).
func TestTheUserListSearchesByNameOrAccountAndFiltersByRole(t *testing.T) {
	h := newReadHarness(t)
	_, token := h.admin(t, "root")
	ming := h.account(t, "ming", "correct-horse-battery-staple")
	ming.DisplayName = "Wang Xiaoming"
	if err := h.principals.UpdatePrincipal(context.Background(), ming); err != nil {
		t.Fatal(err)
	}
	h.account(t, "yijun", "correct-horse-battery-staple")

	ids := func(query string) []string {
		t.Helper()
		resp := h.get(t, PathPrefix+"admin/users"+query, withBearer(token))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s = %d", query, resp.StatusCode)
		}
		var out []string
		users, _ := decode(t, resp)["users"].([]interface{})
		for _, u := range users {
			out = append(out, u.(map[string]interface{})["subject"].(string))
		}
		return out
	}
	for query, want := range map[string]string{
		"?q=xiaoming":  "ming", // the display name, any case
		"?q=MIN":       "ming", // the account
		"?q=yij":       "yijun",
		"?q=%20yij%20": "yijun", // surrounding space is not part of the search
	} {
		if got := ids(query); len(got) != 1 || got[0] != want {
			t.Errorf("%s = %v, want just %s", query, got, want)
		}
	}
	if got := ids("?q=nobody-here"); len(got) != 0 {
		t.Errorf("a search that matches nobody = %v", got)
	}
	if got := ids("?role=admin&q=o"); len(got) != 1 || got[0] != "root" {
		t.Errorf("role and search together = %v, want just root", got)
	}
	if got := ids("?role=user&status=active"); len(got) != 3 {
		t.Errorf("active holders of user = %v, want all three", got)
	}
}

func TestAdminUserListRejectsBadParameters(t *testing.T) {
	h := newReadHarness(t)
	_, token := h.admin(t, "root")

	for _, query := range []string{
		"?status=deleted",
		"?role=nobody",
		"?admin=true",
		"?limit=0",
		"?limit=-3",
		"?limit=many",
		"?cursor=!!!",
	} {
		resp := h.get(t, PathPrefix+"admin/users"+query, withBearer(token))
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", query, resp.StatusCode)
			continue
		}
		// CFG-003 in spirit: the message names the parameter, so the caller
		// does not have to bisect its query string.
		if msg, _ := decode(t, resp)["message"].(string); msg == "" {
			t.Errorf("%s: 400 with no message", query)
		}
	}
}

func TestAdminUserDetailAndUnknownUser(t *testing.T) {
	h := newReadHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")

	body := decode(t, h.get(t, PathPrefix+"admin/users/"+alice.ID, withBearer(token)))
	principal, _ := body["principal"].(map[string]interface{})
	if principal["id"] != alice.ID {
		t.Fatalf("principal id = %v, want %v", principal["id"], alice.ID)
	}
	if _, ok := body["devices"].(float64); !ok {
		t.Error("no device count in the user detail")
	}

	resp := h.get(t, PathPrefix+"admin/users/nobody", withBearer(token))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown user = %d, want 404", resp.StatusCode)
	}
}

// The user detail counts what the account holds: the device keys `qalum
// login` makes and the API keys made in the console (AUTH-001). It used to
// count rows of the credential table that AUTH-001 replaced, which nothing
// writes any more, so every account showed no devices while its owner's own
// page listed them.
func TestUserDetailCountsDeviceKeysAndAPIKeys(t *testing.T) {
	h := newReadHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")

	h.deviceKey(t, alice.ID, "laptop")
	revoked := h.deviceKey(t, alice.ID, "old-desktop")
	if err := h.keys.RevokeDeviceKey(context.Background(), revoked.ID, "test", time.Now()); err != nil {
		t.Fatalf("RevokeDeviceKey: %v", err)
	}
	h.apiKey(t, alice.ID, "ci")

	body := decode(t, h.get(t, PathPrefix+"admin/users/"+alice.ID, withBearer(token)))
	for field, want := range map[string]float64{
		"devices": 2, "revoked_devices": 1, "api_keys": 1, "revoked_api_keys": 0,
	} {
		if got, _ := body[field].(float64); got != want {
			t.Errorf("%s = %v, want %v", field, body[field], want)
		}
	}
}

// CN-062 for device keys and API keys alike: the list says which one holds a
// live channel right now, and a revoked one stays listed and says so (CN-061).
func TestTheKeyListsSayWhichKeyIsConnected(t *testing.T) {
	h := newReadHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")

	laptop := h.deviceKey(t, alice.ID, "laptop")
	desktop := h.deviceKey(t, alice.ID, "desktop")
	if err := h.keys.RevokeDeviceKey(context.Background(), desktop.ID, "test", time.Now()); err != nil {
		t.Fatalf("RevokeDeviceKey: %v", err)
	}
	ci := h.apiKey(t, alice.ID, "ci")
	idle := h.apiKey(t, alice.ID, "spare")
	h.live.conns = []Connection{
		{SessionID: "s1", PrincipalID: alice.ID, CredentialID: laptop.ID, Prefix: "a", StartedAt: time.Now()},
		{SessionID: "s2", PrincipalID: alice.ID, CredentialID: ci.ID, Prefix: "b", StartedAt: time.Now()},
	}

	byID := func(path, field string) map[string]map[string]interface{} {
		t.Helper()
		resp := h.get(t, PathPrefix+path, withBearer(token))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d", path, resp.StatusCode)
		}
		out := map[string]map[string]interface{}{}
		list, _ := decode(t, resp)[field].([]interface{})
		for _, item := range list {
			m := item.(map[string]interface{})
			out[m["id"].(string)] = m
		}
		return out
	}

	devices := byID("admin/users/"+alice.ID+"/devicekeys", "device_keys")
	if len(devices) != 2 {
		t.Fatalf("device keys = %d, want 2 -- a revoked key must stay listed (CN-061)", len(devices))
	}
	if devices[laptop.ID]["connected"] != true {
		t.Error("the device key holding a channel is not marked connected (CN-062)")
	}
	if devices[desktop.ID]["connected"] != false {
		t.Error("a device key holding no channel is marked connected")
	}
	if s, _ := devices[desktop.ID]["revoked_at"].(string); s == "" {
		t.Error("the revoked device key does not say it is revoked")
	}

	apiKeys := byID("admin/users/"+alice.ID+"/apikeys", "api_keys")
	if apiKeys[ci.ID]["connected"] != true || apiKeys[idle.ID]["connected"] != false {
		t.Errorf("api key connected = %v / %v, want true / false",
			apiKeys[ci.ID]["connected"], apiKeys[idle.ID]["connected"])
	}
}

// --- sessions ---

func TestAdminSessionsFiltersAndValidatesParameters(t *testing.T) {
	h := newReadHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")

	start := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		rec := &routing.SessionRecord{
			ID:              "sess-" + string(rune('a'+i)),
			PrincipalID:     alice.ID,
			AllocatedPrefix: "demo",
			StartedAt:       start.Add(time.Duration(i) * time.Hour),
		}
		if err := h.history.InsertSession(context.Background(), rec); err != nil {
			t.Fatalf("InsertSession: %v", err)
		}
	}

	body := decode(t, h.get(t, PathPrefix+"admin/sessions?principal="+alice.ID, withBearer(token)))
	sessions, _ := body["sessions"].([]interface{})
	if len(sessions) != 3 {
		t.Fatalf("sessions = %d, want 3", len(sessions))
	}

	// The three rows are at 12:00, 13:00 and 14:00, so a 12:30 boundary keeps
	// the last two.
	since := start.Add(30 * time.Minute).Format(time.RFC3339)
	body = decode(t, h.get(t, PathPrefix+"admin/sessions?since="+since, withBearer(token)))
	sessions, _ = body["sessions"].([]interface{})
	if len(sessions) != 2 {
		t.Fatalf("since-filtered sessions = %d, want 2", len(sessions))
	}

	body = decode(t, h.get(t, PathPrefix+"admin/sessions?open=true", withBearer(token)))
	sessions, _ = body["sessions"].([]interface{})
	if len(sessions) != 3 {
		t.Fatalf("open sessions = %d, want 3", len(sessions))
	}

	for _, query := range []string{"?since=yesterday", "?until=soon", "?open=maybe", "?cursor=!!!"} {
		if resp := h.get(t, PathPrefix+"admin/sessions"+query, withBearer(token)); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", query, resp.StatusCode)
		}
	}
}

// --- shape ---

// CN-052: every live-view response names the node it came from.
func TestLiveViewsIdentifyTheirNode(t *testing.T) {
	h := newReadHarness(t)
	p, token := h.admin(t, "root")
	h.live.conns = []Connection{{
		SessionID: "s1", PrincipalID: p.ID, CredentialID: "c1",
		Prefix: "demo", PublicHost: "demo.tunnel.example.com",
		StartedAt: time.Now().Add(-90 * time.Second),
	}}

	for _, path := range []string{"me/connections", "admin/connections"} {
		body := decode(t, h.get(t, PathPrefix+path, withBearer(token)))
		if body["node"] != "node-under-test" {
			t.Errorf("%s node = %v, want node-under-test", path, body["node"])
		}
		if body["poll_interval_seconds"] != float64(5) {
			t.Errorf("%s poll_interval_seconds = %v, want 5", path, body["poll_interval_seconds"])
		}
		conns, _ := body["connections"].([]interface{})
		if len(conns) != 1 {
			t.Fatalf("%s connections = %d, want 1", path, len(conns))
		}
		c := conns[0].(map[string]interface{})
		if elapsed, _ := c["elapsed_seconds"].(float64); elapsed < 80 || elapsed > 200 {
			t.Errorf("%s elapsed_seconds = %v, want about 90", path, c["elapsed_seconds"])
		}
	}
}

// A read endpoint whose source is not wired answers 404 rather than an empty
// list: "no users" and "no user directory" are different answers.
func TestUnwiredReadSourcesAnswerNotFound(t *testing.T) {
	a := newAPIHarness(t)
	p := a.account(t, "root", "correct-horse-battery-staple")
	p.IsAdmin = true
	if err := a.principals.UpdatePrincipal(context.Background(), p); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	handler := &Handler{
		Sessions: a.svc, Local: a.accounts, Logger: discardLogger(),
		// Wired, because this test is about a missing read source and not
		// about authorisation: without it every request stops at the
		// permission check and never reaches the branch under test.
		Roles:       sqlitestore.NewRoleStore(a.db.Ent),
		Permissions: sqlitestore.NewPermissions(a.db.Ent),
	}
	srv := httptest.NewServer(handler.Routes())
	t.Cleanup(srv.Close)
	a.srv = srv

	token := a.post(t, PathPrefix+"auth/login", loginBody("root", "correct-horse-battery-staple"))
	bearer, _ := decode(t, token)["access_token"].(string)

	for _, path := range []string{"admin/users", "admin/sessions", "me/devicekeys", "me/apikeys"} {
		if resp := a.get(t, PathPrefix+path, withBearer(bearer)); resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s with no source wired = %d, want 404", path, resp.StatusCode)
		}
	}
	// The live view is the exception: no registry means no tunnels on this
	// node, which is a true and useful answer.
	if resp := a.get(t, PathPrefix+"me/connections", withBearer(bearer)); resp.StatusCode != http.StatusOK {
		t.Errorf("GET me/connections with no registry = %d, want 200", resp.StatusCode)
	}
}

// TestMeRejectsEveryMethodButGET pins the one endpoint that used to answer
// anything. /v1/console/me is a read, and every other read in the console
// refuses a write method with 405 and an Allow header; this one was registered
// without readOnly, so POST, PUT and DELETE returned 200 and the session
// document. A caller that discovers the contract by trying it would conclude
// that writing to /me does something.
//
// PATCH is served since the account page (account.go) and is covered there;
// every other write method still is not.
func TestMeRejectsEveryMethodButGETAndPATCH(t *testing.T) {
	h := newReadHarness(t)
	_, token := h.admin(t, "root")

	if resp := h.get(t, PathPrefix+"me", withBearer(token)); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET me = %d, want 200", resp.StatusCode)
	}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		req, err := http.NewRequest(method, h.srv.URL+PathPrefix+"me", nil)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s me: %v", method, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s me = %d, want 405 (body %s)", method, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		if allow := resp.Header.Get("Allow"); !strings.Contains(allow, http.MethodGet) || !strings.Contains(allow, http.MethodPatch) {
			t.Errorf("%s me: Allow = %q, want it to name GET and PATCH", method, allow)
		}
	}
}

func TestReadEndpointsRejectTheWrongMethod(t *testing.T) {
	h := newReadHarness(t)
	_, token := h.admin(t, "root")

	// POST is a real method on this path since W3 (create user), so the
	// method that must be refused is one nothing serves.
	req, err := http.NewRequest(http.MethodPut, h.srv.URL+PathPrefix+"admin/users", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT admin/users: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("PUT admin/users = %d, want 405", resp.StatusCode)
	}
	// The Allow header lists everything the path does serve, so a caller does
	// not have to guess which verb it wanted.
	allow := resp.Header.Get("Allow")
	for _, want := range []string{http.MethodGet, http.MethodPost} {
		if !strings.Contains(allow, want) {
			t.Errorf("Allow = %q, missing %s", allow, want)
		}
	}

	// A read-only path still refuses everything but GET.
	if resp := h.post(t, PathPrefix+"admin/sessions", "", withBearer(token)); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST admin/sessions = %d, want 405", resp.StatusCode)
	}
}

// --- CN-083: an administrator reading somebody else's detail ---

func TestAnAdminReadingSomebodyElsesDetailIsAudited(t *testing.T) {
	// Seeing another person's addresses, devices and usage is a power, and
	// exercising it leaves a trace. That is the condition on which CN-051 lets
	// an administrator see the full detail at all.
	h := newReadHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")

	before := h.audit.countOf(auditForeignDetailRead)
	if resp := h.get(t, PathPrefix+"admin/users/"+alice.ID, withBearer(token)); resp.StatusCode != http.StatusOK {
		t.Fatalf("show user = %d", resp.StatusCode)
	}
	if got := h.audit.countOf(auditForeignDetailRead); got != before+1 {
		t.Fatalf("foreign detail reads = %d, want %d: the read left no trace", got, before+1)
	}

	last := h.audit.events[len(h.audit.events)-1]
	if last.detail["subject_id"] != alice.ID {
		t.Errorf("the record does not name who was looked at: %v", last.detail)
	}
	if last.detail["actor_id"] == nil {
		t.Errorf("the record does not name who looked: %v", last.detail)
	}
}

func TestRepeatedReadsInsideTheWindowRecordOnce(t *testing.T) {
	// CN-083 requires the deduplication as part of the requirement, not as an
	// optimisation: the console polls its live view on an interval (CN-075),
	// so an administrator with a detail screen open would otherwise write a
	// row every few seconds and bury the events that matter.
	h := newReadHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")

	before := h.audit.countOf(auditForeignDetailRead)
	for i := 0; i < 5; i++ {
		if resp := h.get(t, PathPrefix+"admin/users/"+alice.ID, withBearer(token)); resp.StatusCode != http.StatusOK {
			t.Fatalf("show user %d = %d", i, resp.StatusCode)
		}
	}
	if got := h.audit.countOf(auditForeignDetailRead); got != before+1 {
		t.Fatalf("five reads inside the window wrote %d records, want 1", got-before)
	}
}

func TestReadingYourOwnDetailIsNotAudited(t *testing.T) {
	// The trail is about the exercise of a power over another person. A row
	// per self-read would bury the ones that matter.
	h := newReadHarness(t)
	root, token := h.admin(t, "root")

	before := h.audit.countOf(auditForeignDetailRead)
	if resp := h.get(t, PathPrefix+"admin/users/"+root.ID, withBearer(token)); resp.StatusCode != http.StatusOK {
		t.Fatalf("show self = %d", resp.StatusCode)
	}
	if got := h.audit.countOf(auditForeignDetailRead); got != before {
		t.Errorf("reading your own detail wrote %d record(s)", got-before)
	}
}

func TestAMisspelledFilterIsRefusedRatherThanIgnored(t *testing.T) {
	// A wrong value of a known parameter was already refused with a message
	// saying what was expected. A wrong parameter *name* was ignored, and the
	// endpoint answered 200 with the unfiltered set -- so the same mistake was
	// caught or silently widened depending on which character went wrong.
	// "List my administrators" answering with everybody is the direction that
	// looks like it worked.
	h := newReadHarness(t)
	_, token := h.admin(t, "root")

	for _, tc := range []struct {
		path string
		want int
	}{
		{"admin/users?role=admin", http.StatusOK},
		{"admin/users?rol=admin", http.StatusBadRequest},
		{"admin/users?limitt=5", http.StatusBadRequest},
		{"admin/sessions?open=true", http.StatusOK},
		{"admin/sessions?activ=true", http.StatusBadRequest},
		{"admin/sessions?principall=root", http.StatusBadRequest},
	} {
		resp := h.get(t, PathPrefix+tc.path, withBearer(token))
		if resp.StatusCode != tc.want {
			t.Errorf("%s = %d, want %d", tc.path, resp.StatusCode, tc.want)
		}
	}
}
