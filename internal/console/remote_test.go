//go:build integration

package console

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/sqlitestore"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_test.go covers Qalum Remote's console API (RM-060, appendix A) at
// the HTTP layer: who may call each route, what it refuses, the shapes the
// frontend reads, and what is audited. The identity service and its database
// are real; the hub is a fake, because which devices are online is the
// channel's business (internal/server) and the end-to-end path with a real
// channel is in internal/bootstrap.

const remotePassword = "correct-horse-battery-staple"

// fakeRemoteHub stands in for internal/server's RemoteHub: devices online by
// fiat, and commands recorded and settled as each test says.
type fakeRemoteHub struct {
	mu       sync.Mutex
	states   map[string]identity.RemoteLiveState
	ops      map[string]*identity.RemoteOp
	commands []identity.RemoteCommand
	revoked  []string
	// fail is what the next Command answers; settle, when set, gives the
	// command its outcome at once.
	fail   error
	settle func(*identity.RemoteOp)
}

func newFakeRemoteHub() *fakeRemoteHub {
	return &fakeRemoteHub{states: map[string]identity.RemoteLiveState{}, ops: map[string]*identity.RemoteOp{}}
}

func (f *fakeRemoteHub) online(deviceID string, conns ...protocol.RemoteConnection) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states[deviceID] = identity.RemoteLiveState{Online: true, Synced: true, Generation: 1, Connections: conns}
}

func (f *fakeRemoteHub) State(deviceID string) identity.RemoteLiveState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.states[deviceID]
}

func (f *fakeRemoteHub) Command(_ context.Context, c identity.RemoteCommand) (*identity.RemoteOp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	f.commands = append(f.commands, c)
	key := c.DeviceID + "/" + c.OpID
	op, ok := f.ops[key]
	if !ok {
		op = &identity.RemoteOp{OpID: c.OpID, DeviceID: c.DeviceID, ConnectionID: c.ConnectionID, Action: c.Action,
			OwnerID: c.OwnerID, OperatorID: c.OperatorID, State: identity.RemoteOpPending, CreatedAt: time.Now()}
		f.ops[key] = op
		if f.settle != nil {
			f.settle(op)
		}
	}
	cp := *op
	return &cp, nil
}

func (f *fakeRemoteHub) Await(ctx context.Context, deviceID, opID string) (*identity.RemoteOp, bool) {
	for {
		op, ok := f.Op(deviceID, opID)
		if !ok || op.State != identity.RemoteOpPending {
			return op, ok
		}
		select {
		case <-ctx.Done():
			return op, ok
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (f *fakeRemoteHub) Op(deviceID, opID string) (*identity.RemoteOp, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	op, ok := f.ops[deviceID+"/"+opID]
	if !ok {
		return nil, false
	}
	cp := *op
	return &cp, true
}

func (f *fakeRemoteHub) Revoke(deviceID, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revoked = append(f.revoked, deviceID+"/"+reason)
}

func (f *fakeRemoteHub) told() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.revoked...)
}

func (f *fakeRemoteHub) sent() []identity.RemoteCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]identity.RemoteCommand(nil), f.commands...)
}

type remoteHarness struct {
	*writeHarness
	remote *identity.RemoteService
	rstore *sqlitestore.RemoteStore
	hub    *fakeRemoteHub
	auth   *identity.TunnelAuthService
}

// testKey is a device key whose private half the test holds, so it can sign
// as the CLI does (AUTH-100).
type testKey struct {
	id   string
	priv ed25519.PrivateKey
}

func newRemoteHarness(t *testing.T) *remoteHarness {
	t.Helper()
	w := newWriteHarness(t)
	// The httptest server is addressed as 127.0.0.1, and that is the name a
	// signature is made for.
	auth := &identity.TunnelAuthService{
		Keys: w.keys, APIKeys: w.keys, Principals: w.principals, Channels: w.channelMap,
		Challenges: identity.NewMemoryChallengeStore(), Audience: "127.0.0.1",
	}
	_, signing, _ := ed25519.GenerateKey(rand.Reader)
	rstore := sqlitestore.NewRemoteStore(w.db.Ent)
	hub := newFakeRemoteHub()
	svc := &identity.RemoteService{
		Store: rstore, Principals: w.principals, Keys: w.keys, Challenges: auth.Challenges,
		Audience: "control.example.com", SigningKey: signing, Link: hub, Now: w.clock.now,
		Permissions: sqlitestore.NewPermissions(w.db.Ent),
	}
	w.handler.DeviceAuth = auth
	w.handler.TunnelAuth = auth
	w.handler.Remote = svc
	w.handler.RemoteHub = hub
	w.handler.TunnelHost = "tunnel.example.com"
	w.handler.BaseURL = "https://control.example.com"
	w.handler.RemoteWait = 50 * time.Millisecond
	return &remoteHarness{writeHarness: w, remote: svc, rstore: rstore, hub: hub, auth: auth}
}

// user makes a local account holding the user role, a device key for it, and
// a session token.
func (h *remoteHarness) user(t *testing.T, name string) (*identity.Principal, testKey, string) {
	t.Helper()
	p := h.account(t, name, remotePassword)
	return p, h.key(t, p.ID), h.tokenFor(t, name)
}

func (h *remoteHarness) key(t *testing.T, principalID string) testKey {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	id, _ := randomID()
	if err := h.keys.CreateDeviceKey(context.Background(), &identity.DeviceKey{
		ID: id, PrincipalID: principalID, PublicKey: pub, Hostname: "devbox", Label: "laptop",
		CreatedAt: time.Now().UTC(), RegisteredFrom: "198.51.100.7",
	}); err != nil {
		t.Fatalf("CreateDeviceKey: %v", err)
	}
	return testKey{id: id, priv: priv}
}

func (h *remoteHarness) setDefault(t *testing.T, v identity.RemoteAccess) {
	t.Helper()
	if _, _, err := h.remote.SetDefault(context.Background(), v, "test"); err != nil {
		t.Fatal(err)
	}
}

// signed sends a request signed with k, as `qalum` does.
func (h *remoteHarness) signed(t *testing.T, k testKey, method, path, body string) *http.Response {
	t.Helper()
	nonce, _, err := h.auth.IssueChallenge(context.Background(), k.id)
	if err != nil {
		t.Fatalf("IssueChallenge: %v", err)
	}
	req, _ := http.NewRequest(method, h.srv.URL+path, bytes.NewReader([]byte(body)))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	protocol.SignRequest(req, []byte(body), k.id, k.priv, nonce)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// start begins a pairing with k and returns the 201 body.
func (h *remoteHarness) start(t *testing.T, k testKey) map[string]interface{} {
	t.Helper()
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	resp := h.signed(t, k, http.MethodPost, PathPrefix+"me/remote/pairings",
		`{"remote_public_key":"`+protocol.EncodeKey(pub)+`","hostname":"devbox"}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start pairing = %d %v", resp.StatusCode, decode(t, resp))
	}
	return decode(t, resp)
}

// pair starts and confirms a pairing; the device is then active.
func (h *remoteHarness) pair(t *testing.T, k testKey, token string) string {
	t.Helper()
	body := h.start(t, k)
	id := body["device_id"].(string)
	resp := h.do(t, http.MethodPost, PathPrefix+"me/remote/pairings/"+id+"/confirm",
		`{"code":"`+body["code"].(string)+`","password":"`+remotePassword+`"}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("confirm = %d %v", resp.StatusCode, decode(t, resp))
	}
	return id
}

func errorCode(t *testing.T, resp *http.Response) string {
	t.Helper()
	code, _ := decode(t, resp)["error"].(string)
	return code
}

func (h *remoteHarness) events(kind string) []recordedEvent {
	var out []recordedEvent
	for _, e := range h.audit.events {
		if e.eventType == kind {
			out = append(out, e)
		}
	}
	return out
}

// --- RM-010 ---

func TestTheConfirmURLCarriesThePortTheServerIsReachedOn(t *testing.T) {
	// A control host configured without a port and served on one -- a local
	// server on 127.0.0.1:18911 -- is not reached at :80. The URL follows the
	// login URL's rule (AUTH-012), found on real binaries.
	h := newRemoteHarness(t)
	_, key, _ := h.user(t, "alice")
	h.setDefault(t, identity.RemoteAllow)
	h.handler.BaseURL = "http://127.0.0.1"
	got := h.start(t, key)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(h.srv.URL, "http://"))
	if want := "http://127.0.0.1:" + port + "/console/remote/pair/" + got["device_id"].(string); got["confirm_url"] != want {
		t.Fatalf("confirm_url = %v, want %s", got["confirm_url"], want)
	}
}

func TestAPairingIsStartedOnlyByADeviceKeyThatIsAllowed(t *testing.T) {
	h := newRemoteHarness(t)
	alice, key, token := h.user(t, "alice")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	body := `{"remote_public_key":"` + protocol.EncodeKey(pub) + `","hostname":"devbox"}`

	// A browser has no device key to own the pairing.
	if resp := h.do(t, http.MethodPost, PathPrefix+"me/remote/pairings", body, withBearer(token)); resp.StatusCode != http.StatusForbidden ||
		errorCode(t, resp) != "forbidden" {
		t.Fatalf("from a browser = %d", resp.StatusCode)
	}
	// RM-001: a new installation's default is deny.
	if resp := h.signed(t, key, http.MethodPost, PathPrefix+"me/remote/pairings", body); resp.StatusCode != http.StatusForbidden ||
		errorCode(t, resp) != "remote_not_allowed" {
		t.Fatalf("under the deny default = %d", resp.StatusCode)
	}
	h.setDefault(t, identity.RemoteAllow)
	got := h.start(t, key)
	id, _ := got["device_id"].(string)
	if !strings.HasPrefix(id, "rd_") || got["pairing_version"] != float64(1) {
		t.Fatalf("201 = %v", got)
	}
	if code, _ := got["code"].(string); len(code) != 9 || code[4] != '-' || strings.ToUpper(code) != code {
		t.Errorf("code = %q, want XXXX-XXXX", code)
	}
	if got["confirm_url"] != "https://control.example.com/console/remote/pair/"+id {
		t.Errorf("confirm_url = %v", got["confirm_url"])
	}
	if exp, err := time.Parse(time.RFC3339, got["expires_at"].(string)); err != nil || !exp.Equal(h.clock.now().Add(10*time.Minute).Truncate(time.Second)) {
		t.Errorf("expires_at = %v (%v)", got["expires_at"], err)
	}
	if spk, err := protocol.DecodeKey(got["server_public_key"].(string)); err != nil || !ed25519.PublicKey(spk).Equal(h.remote.ServerPublicKey()) {
		t.Errorf("server_public_key = %v", got["server_public_key"])
	}
	if ev := h.events("remote_pairing_started"); len(ev) != 1 || ev[0].principalID != alice.ID || ev[0].detail["device_id"] != id {
		t.Errorf("audit = %+v", ev)
	}

	// RM-003: without remote:enable, the same request is not allowed.
	if err := h.handler.Roles.RevokeRole(context.Background(), alice.ID, identity.RoleUser); err != nil {
		t.Fatal(err)
	}
	if resp := h.signed(t, key, http.MethodPost, PathPrefix+"me/remote/pairings", body); resp.StatusCode != http.StatusForbidden ||
		errorCode(t, resp) != "remote_not_allowed" {
		t.Fatalf("without remote:enable = %d", resp.StatusCode)
	}
}

// holdOnly takes the user role away from p and gives it a role made for the
// test, granted exactly perms. Effective permissions are the union of the
// roles held, so p then holds perms and nothing else.
func (h *remoteHarness) holdOnly(t *testing.T, p *identity.Principal, role string, perms ...identity.Permission) {
	t.Helper()
	ctx := context.Background()
	if err := h.handler.Roles.RevokeRole(ctx, p.ID, identity.RoleUser); err != nil {
		t.Fatal(err)
	}
	if role == "" {
		return
	}
	if err := h.db.Ent.Role.Create().SetID(role).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, perm := range perms {
		if err := h.db.Ent.PermissionGrant.Create().SetPermission(string(perm)).
			SetProvider(identity.ProviderRole).SetProviderKey(role).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.handler.Roles.GrantRole(ctx, p.ID, role, ""); err != nil {
		t.Fatal(err)
	}
}

// RM-003, RM-060: remote:enable pairs, remote:use operates, listing one's
// devices takes either, and revoking one's own pairing takes neither.
func TestRemoteEnablePairsAndRemoteUseOperates(t *testing.T) {
	h := newRemoteHarness(t)
	h.setDefault(t, identity.RemoteAllow)
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	startBody := `{"remote_public_key":"` + protocol.EncodeKey(pub) + `","hostname":"devbox"}`
	devices := PathPrefix + "me/remote/devices"

	// remote:enable alone: pairs and lists, but cannot operate.
	alice, aliceKey, aliceToken := h.user(t, "alice")
	aliceDevice := h.pair(t, aliceKey, aliceToken)
	h.holdOnly(t, alice, "enabler", identity.PermRemoteEnable)
	if resp := h.do(t, http.MethodGet, devices, "", withBearer(aliceToken)); resp.StatusCode != http.StatusOK {
		t.Errorf("listing with remote:enable = %d", resp.StatusCode)
	}
	resp := h.do(t, http.MethodPost, devices+"/"+aliceDevice+"/connections/web/open",
		`{"op_id":"op-1","config_version":1}`, withBearer(aliceToken))
	if body := decode(t, resp); resp.StatusCode != http.StatusForbidden || !strings.Contains(body["message"].(string), "remote:use") {
		t.Errorf("opening with remote:enable only = %d %v", resp.StatusCode, body)
	}
	if resp := h.signed(t, aliceKey, http.MethodPost, PathPrefix+"me/remote/pairings", startBody); resp.StatusCode != http.StatusCreated {
		t.Errorf("starting a pairing with remote:enable = %d", resp.StatusCode)
	}

	// remote:use alone: lists, but cannot pair.
	bob, bobKey, bobToken := h.user(t, "bob")
	h.pair(t, bobKey, bobToken)
	h.holdOnly(t, bob, "operator", identity.PermRemoteUse)
	if resp := h.do(t, http.MethodGet, devices, "", withBearer(bobToken)); resp.StatusCode != http.StatusOK {
		t.Errorf("listing with remote:use = %d", resp.StatusCode)
	}
	if resp := h.signed(t, bobKey, http.MethodPost, PathPrefix+"me/remote/pairings", startBody); resp.StatusCode != http.StatusForbidden ||
		errorCode(t, resp) != "remote_not_allowed" {
		t.Errorf("starting a pairing with remote:use only = %d", resp.StatusCode)
	}

	// Neither: no list, but the owner still revokes their own pairing.
	carol, carolKey, carolToken := h.user(t, "carol")
	carolDevice := h.pair(t, carolKey, carolToken)
	h.holdOnly(t, carol, "")
	if resp := h.do(t, http.MethodGet, devices, "", withBearer(carolToken)); resp.StatusCode != http.StatusForbidden {
		t.Errorf("listing with no Remote permission = %d", resp.StatusCode)
	}
	if resp := h.do(t, http.MethodDelete, devices+"/"+aliceDevice, "", withBearer(carolToken)); resp.StatusCode != http.StatusNotFound {
		t.Errorf("revoking somebody else's pairing = %d, want 404", resp.StatusCode)
	}
	if resp := h.do(t, http.MethodDelete, devices+"/"+carolDevice, "", withBearer(carolToken)); resp.StatusCode != http.StatusOK {
		t.Errorf("revoking one's own pairing with no Remote permission = %d", resp.StatusCode)
	}
}

// --- RM-011, RM-012 ---

func TestAPairingIsSeenAndConfirmedOnlyByItsOwner(t *testing.T) {
	h := newRemoteHarness(t)
	h.setDefault(t, identity.RemoteAllow)
	_, key, token := h.user(t, "alice")
	_, bobKey, bobToken := h.user(t, "bob")
	started := h.start(t, key)
	id := started["device_id"].(string)
	path := PathPrefix + "me/remote/pairings/" + id

	// The CLI polls with its key and sees the status only.
	resp := h.signed(t, key, http.MethodGet, path, "")
	p, _ := decode(t, resp)["pairing"].(map[string]interface{})
	if resp.StatusCode != http.StatusOK || p["status"] != "pending" || p["pairing_version"] != float64(1) {
		t.Fatalf("CLI poll = %d %v", resp.StatusCode, p)
	}
	if _, ok := p["device_key"]; ok {
		t.Error("the CLI was sent the confirmation page's detail")
	}
	// The owner's browser sees the confirmation page's detail.
	resp = h.get(t, path, withBearer(token))
	p, _ = decode(t, resp)["pairing"].(map[string]interface{})
	dk, _ := p["device_key"].(map[string]interface{})
	if p["needs_password"] != true || p["reauth_ok"] != true || dk["id"] != key.id || dk["label"] != "laptop" ||
		dk["hostname"] != "devbox" || !strings.HasPrefix(dk["fingerprint"].(string), "SHA256:") || dk["registered_from"] != "198.51.100.7" {
		t.Fatalf("owner's view = %v", p)
	}
	// Anybody else gets nothing, by key or by session.
	for name, resp := range map[string]*http.Response{
		"bob's key":     h.signed(t, bobKey, http.MethodGet, path, ""),
		"bob's session": h.get(t, path, withBearer(bobToken)),
		"bob confirming": h.do(t, http.MethodPost, path+"/confirm",
			`{"code":"`+started["code"].(string)+`","password":"`+remotePassword+`"}`, withBearer(bobToken)),
	} {
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", name, resp.StatusCode)
		}
	}
	// A device key cannot confirm: that is a person at a browser.
	if resp := h.signed(t, key, http.MethodPost, path+"/confirm", `{"code":"x"}`); resp.StatusCode != http.StatusForbidden {
		t.Errorf("confirming with the device key = %d", resp.StatusCode)
	}
	if got, _ := h.rstore.RemoteDeviceByID(context.Background(), id); got.Status != identity.RemotePending {
		t.Fatalf("the pairing is %s after everybody else tried", got.Status)
	}
}

func TestConfirmingNeedsTheAccountsPasswordAndTheCode(t *testing.T) {
	h := newRemoteHarness(t)
	h.setDefault(t, identity.RemoteAllow)
	alice, key, token := h.user(t, "alice")
	started := h.start(t, key)
	id, code := started["device_id"].(string), started["code"].(string)
	confirm := func(body string) *http.Response {
		return h.do(t, http.MethodPost, PathPrefix+"me/remote/pairings/"+id+"/confirm", body, withBearer(token))
	}

	if resp := confirm(`{"code":"` + code + `"}`); resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "wrong_password" {
		t.Fatalf("without the password = %d", resp.StatusCode)
	}
	if resp := confirm(`{"code":"` + code + `","password":"not-it"}`); resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "wrong_password" {
		t.Fatalf("a wrong password = %d", resp.StatusCode)
	}
	// A wrong password did not cost a code attempt.
	resp := confirm(`{"code":"AAAA-AAAA","password":"` + remotePassword + `"}`)
	body := decode(t, resp)
	if resp.StatusCode != http.StatusBadRequest || body["error"] != "bad_code" || body["attempts_left"] != float64(4) {
		t.Fatalf("a wrong code = %d %v", resp.StatusCode, body)
	}
	resp = confirm(`{"code":"` + code + `","password":"` + remotePassword + `"}`)
	p, _ := decode(t, resp)["pairing"].(map[string]interface{})
	if resp.StatusCode != http.StatusOK || p["status"] != "active" || p["device_id"] != id {
		t.Fatalf("confirm = %d %v", resp.StatusCode, p)
	}
	if ev := h.events("remote_paired"); len(ev) != 1 || ev[0].principalID != alice.ID || ev[0].detail["actor_id"] != alice.ID {
		t.Errorf("remote_paired = %+v", ev)
	}
	failures := h.events("remote_pairing_failure")
	var reasons []string
	for _, e := range failures {
		reasons = append(reasons, e.detail["reason"].(string))
	}
	if !slices.Equal(reasons, []string{"wrong_password", "invalid_credentials", "bad_code"}) {
		t.Errorf("failure reasons = %v", reasons)
	}
}

func TestFiveWrongCodesExpireThePairing(t *testing.T) {
	h := newRemoteHarness(t)
	h.setDefault(t, identity.RemoteAllow)
	_, key, token := h.user(t, "alice")
	started := h.start(t, key)
	id, code := started["device_id"].(string), started["code"].(string)
	confirm := func(c string) *http.Response {
		return h.do(t, http.MethodPost, PathPrefix+"me/remote/pairings/"+id+"/confirm",
			`{"code":"`+c+`","password":"`+remotePassword+`"}`, withBearer(token))
	}
	for left := 4; left >= 1; left-- {
		resp := confirm("AAAA-AAAA")
		if body := decode(t, resp); resp.StatusCode != http.StatusBadRequest || body["attempts_left"] != float64(left) {
			t.Fatalf("wrong code with %d left = %d %v", left, resp.StatusCode, body)
		}
	}
	if resp := confirm("AAAA-AAAA"); resp.StatusCode != http.StatusGone || errorCode(t, resp) != "expired" {
		t.Fatalf("the fifth wrong code = %d", resp.StatusCode)
	}
	if resp := confirm(code); resp.StatusCode != http.StatusGone || errorCode(t, resp) != "expired" {
		t.Fatalf("the right code after five wrong ones = %d", resp.StatusCode)
	}
	resp := h.signed(t, key, http.MethodGet, PathPrefix+"me/remote/pairings/"+id, "")
	if p, _ := decode(t, resp)["pairing"].(map[string]interface{}); p["status"] != "expired" {
		t.Fatalf("status = %v", p["status"])
	}
}

func TestWithoutAPasswordTheSessionHasToBeNew(t *testing.T) {
	h := newRemoteHarness(t)
	h.setDefault(t, identity.RemoteAllow)
	ctx := context.Background()
	// An account made through an identity provider has no password.
	carol := &identity.Principal{ID: "p-carol", Issuer: "https://idp.example.com", Subject: "carol",
		DisplayName: "Carol", Status: identity.StatusActive, CreatedAt: h.clock.now()}
	if err := h.principals.CreatePrincipal(ctx, carol); err != nil {
		t.Fatal(err)
	}
	key := h.key(t, carol.ID)
	old, err := h.svc.Login(ctx, carol, SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	h.clock.add(identity.RemoteReauthWindow + time.Minute)
	// The same session, with a new access token.
	stale, err := h.svc.Refresh(ctx, old.RefreshToken, SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	started := h.start(t, key)
	id, code := started["device_id"].(string), started["code"].(string)
	path := PathPrefix + "me/remote/pairings/" + id

	p, _ := decode(t, h.get(t, path, withBearer(stale.AccessToken)))["pairing"].(map[string]interface{})
	if p["needs_password"] != false || p["reauth_ok"] != false {
		t.Fatalf("a stale session's view = %v", p)
	}
	resp := h.do(t, http.MethodPost, path+"/confirm", `{"code":"`+code+`"}`, withBearer(stale.AccessToken))
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "reauth_required" {
		t.Fatalf("a session older than ten minutes = %d", resp.StatusCode)
	}
	fresh, err := h.svc.Login(ctx, carol, SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	p, _ = decode(t, h.get(t, path, withBearer(fresh.AccessToken)))["pairing"].(map[string]interface{})
	if p["reauth_ok"] != true {
		t.Fatalf("a new session's view = %v", p)
	}
	resp = h.do(t, http.MethodPost, path+"/confirm", `{"code":"`+code+`"}`, withBearer(fresh.AccessToken))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a new session = %d %v", resp.StatusCode, decode(t, resp))
	}
}

// --- the owner's devices ---

func TestMyDevicesAreMineWithTheListTheyReported(t *testing.T) {
	h := newRemoteHarness(t)
	h.setDefault(t, identity.RemoteAllow)
	_, key, token := h.user(t, "alice")
	_, bobKey, bobToken := h.user(t, "bob")
	id := h.pair(t, key, token)
	bobs := h.pair(t, bobKey, bobToken)
	// A second key of alice's with a pairing still pending is not a device yet.
	h.start(t, h.key(t, mustPrincipal(t, h, "alice").ID))
	h.hub.online(id,
		protocol.RemoteConnection{ID: "c1", Name: "web", Scope: "local", Dir: "shop", Version: "v1",
			Target: "127.0.0.1:3000", Prefix: "shop-web", State: "running", Origin: "local", InstanceID: "i1",
			PublicURL: "https://shop-web.tunnel.example.com"},
		protocol.RemoteConnection{ID: "c2", Name: "nas", Scope: "global", Version: "v2", Target: "10.0.0.5:5000", State: "closed"})
	h.hub.online(bobs)

	resp := h.get(t, PathPrefix+"me/remote/devices", withBearer(token))
	body := decode(t, resp)
	devices, _ := body["devices"].([]interface{})
	if resp.StatusCode != http.StatusOK || len(devices) != 1 || body["allowed"] != true {
		t.Fatalf("devices = %d %v", resp.StatusCode, body)
	}
	d := devices[0].(map[string]interface{})
	if d["id"] != id || d["status"] != "active" || d["online"] != true || d["synced"] != true ||
		d["node"] != "node-under-test" || d["hostname"] != "devbox" {
		t.Fatalf("device = %v", d)
	}
	if dk, _ := d["device_key"].(map[string]interface{}); dk["id"] != key.id || dk["label"] != "laptop" {
		t.Errorf("device_key = %v", d["device_key"])
	}
	conns, _ := d["connections"].([]interface{})
	if len(conns) != 2 {
		t.Fatalf("connections = %v", conns)
	}
	c1, c2 := conns[0].(map[string]interface{}), conns[1].(map[string]interface{})
	if c1["expected_url"] != "https://shop-web.tunnel.example.com" || c1["origin"] != "local" || c1["instance_id"] != "i1" {
		t.Errorf("c1 = %v", c1)
	}
	if c2["expected_url"] != "" || c2["prefix"] != "" {
		t.Errorf("a connection with no name has an expected_url: %v", c2)
	}
	// Offline: no list, and an empty one rather than none.
	h.hub.mu.Lock()
	delete(h.hub.states, id)
	h.hub.mu.Unlock()
	d = decode(t, h.get(t, PathPrefix+"me/remote/devices", withBearer(token)))["devices"].([]interface{})[0].(map[string]interface{})
	if d["online"] != false || d["node"] != "" {
		t.Errorf("offline device = %v", d)
	}
	if conns, ok := d["connections"].([]interface{}); !ok || len(conns) != 0 {
		t.Errorf("offline connections = %v", d["connections"])
	}
}

func mustPrincipal(t *testing.T, h *remoteHarness, name string) *identity.Principal {
	t.Helper()
	p, err := h.principals.PrincipalByKey(context.Background(), "local", name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTheOwnerRevokesTheirDevice(t *testing.T) {
	h := newRemoteHarness(t)
	h.setDefault(t, identity.RemoteAllow)
	_, key, token := h.user(t, "alice")
	_, _, bobToken := h.user(t, "bob")
	id := h.pair(t, key, token)

	if resp := h.do(t, http.MethodDelete, PathPrefix+"me/remote/devices/"+id, "", withBearer(bobToken)); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("bob revoking alice's device = %d", resp.StatusCode)
	}
	resp := h.do(t, http.MethodDelete, PathPrefix+"me/remote/devices/"+id, "", withBearer(token))
	if body := decode(t, resp); resp.StatusCode != http.StatusOK || body["revoked"] != id {
		t.Fatalf("revoke = %d %v", resp.StatusCode, body)
	}
	if got := h.hub.told(); !slices.Equal(got, []string{id + "/revoked_by_owner"}) {
		t.Errorf("hub told %v", got)
	}
	if ev := h.events("remote_pairing_revoked"); len(ev) != 1 || ev[0].detail["reason"] != "revoked_by_owner" {
		t.Errorf("audit = %+v", ev)
	}
	resp = h.do(t, http.MethodDelete, PathPrefix+"me/remote/devices/"+id, "", withBearer(token))
	if body := decode(t, resp); resp.StatusCode != http.StatusOK || body["already"] != true {
		t.Fatalf("revoking twice = %d %v", resp.StatusCode, body)
	}
	if len(h.events("remote_pairing_revoked")) != 1 {
		t.Error("revoking twice was audited twice")
	}
}

// --- RM-040..RM-043, RM-061 ---

func TestOpenAndCloseGoToTheDeviceAndWaitForItsResult(t *testing.T) {
	h := newRemoteHarness(t)
	h.setDefault(t, identity.RemoteAllow)
	alice, key, token := h.user(t, "alice")
	id := h.pair(t, key, token)
	h.hub.online(id)
	base := PathPrefix + "me/remote/devices/" + id

	h.hub.settle = func(op *identity.RemoteOp) {
		op.State, op.PublicURL, op.InstanceID, op.FinishedAt = identity.RemoteOpDone, "https://web.tunnel.example.com", "i9", time.Now()
	}
	resp := h.do(t, http.MethodPost, base+"/connections/c1/open", `{"op_id":"op-1","config_version":"v1"}`, withBearer(token))
	op, _ := decode(t, resp)["op"].(map[string]interface{})
	if resp.StatusCode != http.StatusOK || op["state"] != "done" || op["public_url"] != "https://web.tunnel.example.com" ||
		op["op_id"] != "op-1" || op["action"] != "open" || op["connection_id"] != "c1" || op["device_id"] != id {
		t.Fatalf("open = %d %v", resp.StatusCode, op)
	}
	sent := h.hub.sent()
	if len(sent) != 1 || sent[0].OwnerID != alice.ID || sent[0].OperatorID != alice.ID || sent[0].ConfigVersion != "v1" ||
		sent[0].ConnectionID != "c1" || sent[0].DeviceID != id {
		t.Fatalf("command = %+v", sent)
	}

	// No result in time: 202 with the operation pending, and the op route
	// answers the same until it settles.
	h.hub.settle = nil
	resp = h.do(t, http.MethodPost, base+"/connections/c1/close", `{"op_id":"op-2","instance_id":"i9"}`, withBearer(token))
	op, _ = decode(t, resp)["op"].(map[string]interface{})
	if resp.StatusCode != http.StatusAccepted || op["state"] != "pending" || op["action"] != "close" {
		t.Fatalf("close = %d %v", resp.StatusCode, op)
	}
	if sent := h.hub.sent(); sent[1].InstanceID != "i9" || sent[1].Action != "close" {
		t.Errorf("close command = %+v", sent[1])
	}
	if resp := h.get(t, base+"/ops/op-2", withBearer(token)); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("a pending op = %d", resp.StatusCode)
	}
	h.hub.mu.Lock()
	h.hub.ops[id+"/op-2"].State = identity.RemoteOpFailed
	h.hub.ops[id+"/op-2"].Code = "connection_changed"
	h.hub.mu.Unlock()
	resp = h.get(t, base+"/ops/op-2", withBearer(token))
	op, _ = decode(t, resp)["op"].(map[string]interface{})
	if resp.StatusCode != http.StatusOK || op["state"] != "failed" || op["code"] != "connection_changed" {
		t.Fatalf("the settled op = %d %v", resp.StatusCode, op)
	}
	if resp := h.get(t, base+"/ops/op-nope", withBearer(token)); resp.StatusCode != http.StatusNotFound {
		t.Errorf("an op this node does not remember = %d", resp.StatusCode)
	}

	// Malformed requests never reach the device.
	for _, body := range []string{
		`{"op_id":"","config_version":"v1"}`,
		`{"op_id":"has a space","config_version":"v1"}`,
		`{"op_id":"op-3"}`,
	} {
		if resp := h.do(t, http.MethodPost, base+"/connections/c1/open", body, withBearer(token)); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", body, resp.StatusCode)
		}
	}
	if resp := h.do(t, http.MethodPost, base+"/connections/c1/close", `{"op_id":"op-3"}`, withBearer(token)); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a close without instance_id = %d", resp.StatusCode)
	}
	if n := len(h.hub.sent()); n != 2 {
		t.Errorf("%d commands sent, want 2", n)
	}
}

func TestTheHubsRefusalsAreTheCodesThePageTranslates(t *testing.T) {
	h := newRemoteHarness(t)
	h.setDefault(t, identity.RemoteAllow)
	alice, key, token := h.user(t, "alice")
	id := h.pair(t, key, token)
	path := PathPrefix + "me/remote/devices/" + id + "/connections/c1/open"
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		identity.ErrRemoteOffline:           {http.StatusConflict, "device_offline"},
		identity.ErrRemoteNotSynced:         {http.StatusConflict, "device_not_synced"},
		identity.ErrRemoteConnectionChanged: {http.StatusConflict, "connection_changed"},
		identity.ErrRemoteBusy:              {http.StatusTooManyRequests, "remote_busy"},
		identity.ErrRemoteOpConflict:        {http.StatusConflict, "conflict"},
	} {
		h.hub.fail = err
		resp := h.do(t, http.MethodPost, path, `{"op_id":"op-1","config_version":"v1"}`, withBearer(token))
		if code := errorCode(t, resp); resp.StatusCode != want.status || code != want.code {
			t.Errorf("%v = %d %s, want %d %s", err, resp.StatusCode, code, want.status, want.code)
		}
	}
	h.hub.fail = nil
	refused := h.events("remote_command")
	if len(refused) != 5 || refused[0].detail["result"] != "refused" || refused[0].principalID != alice.ID ||
		refused[0].detail["actor_id"] != alice.ID || refused[0].detail["owner_id"] != alice.ID {
		t.Fatalf("refusals audited = %+v", refused)
	}

	// RM-061: the account's effective result is checked on the request. Set
	// behind the service's back, so the pairing is still active and only the
	// check stands between the click and the device.
	if err := h.rstore.SetRemoteAccess(context.Background(), alice.ID, identity.RemoteDeny); err != nil {
		t.Fatal(err)
	}
	resp := h.do(t, http.MethodPost, path, `{"op_id":"op-2","config_version":"v1"}`, withBearer(token))
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "remote_not_allowed" {
		t.Fatalf("not allowed = %d", resp.StatusCode)
	}
	if len(h.hub.sent()) != 0 {
		t.Fatal("a command reached the hub for an account that is not allowed")
	}
}

// --- RM-080..RM-082 ---

// Adding, changing and removing a device's connection is remote:configure's,
// which the user role does not hold; each request reaches the hub with the
// settings and the version the page showed, and the hub's refusals are the
// codes the page translates.
func TestChangingADevicesConnectionsNeedsRemoteConfigure(t *testing.T) {
	h := newRemoteHarness(t)
	h.setDefault(t, identity.RemoteAllow)
	alice, key, token := h.user(t, "alice")
	id := h.pair(t, key, token)
	h.hub.mu.Lock()
	h.hub.states[id] = identity.RemoteLiveState{Online: true, Synced: true, Generation: 1, ManageConnections: true,
		Connections: []protocol.RemoteConnection{{ID: "c1", Name: "web", Scope: "global", Version: "v1",
			Target: "127.0.0.1:3000", State: "closed",
			Settings: &protocol.RemoteSettings{Name: "web", ServiceHost: "127.0.0.1", ServicePort: 3000, ServiceProtocol: "http"}}}}
	h.hub.mu.Unlock()
	base := PathPrefix + "me/remote/devices/" + id + "/connections"
	create := `{"op_id":"op-1","settings":{"name":"api","service_host":"127.0.0.1","service_port":5000}}`

	// The page reads the switch and the settings from the list.
	d := decode(t, h.get(t, PathPrefix+"me/remote/devices", withBearer(token)))["devices"].([]interface{})[0].(map[string]interface{})
	c := d["connections"].([]interface{})[0].(map[string]interface{})
	if s, _ := c["settings"].(map[string]interface{}); d["manage_connections"] != true || s["name"] != "web" || s["service_port"] != float64(3000) {
		t.Fatalf("device = %v", d)
	}

	// The user role holds remote:use, not remote:configure.
	for _, r := range []struct{ method, path, body string }{
		{http.MethodPost, base, create},
		{http.MethodPut, base + "/c1", `{"op_id":"op-1","config_version":"v1","settings":{"name":"web","service_port":3001}}`},
		{http.MethodDelete, base + "/c1", `{"op_id":"op-1","config_version":"v1"}`},
	} {
		resp := h.do(t, r.method, r.path, r.body, withBearer(token))
		if body := decode(t, resp); resp.StatusCode != http.StatusForbidden || !strings.Contains(body["message"].(string), "remote:configure") {
			t.Errorf("%s %s as a user = %d %v", r.method, r.path, resp.StatusCode, body)
		}
	}
	if len(h.hub.sent()) != 0 {
		t.Fatal("a command reached the hub without remote:configure")
	}

	h.holdOnly(t, alice, "configurer", identity.PermRemoteEnable, identity.PermRemoteUse, identity.PermRemoteConfigure)
	h.hub.settle = func(op *identity.RemoteOp) { op.State, op.FinishedAt = identity.RemoteOpDone, time.Now() }
	resp := h.do(t, http.MethodPost, base, create, withBearer(token))
	if op, _ := decode(t, resp)["op"].(map[string]interface{}); resp.StatusCode != http.StatusOK || op["state"] != "done" || op["action"] != "create" {
		t.Fatalf("create = %d %v", resp.StatusCode, op)
	}
	resp = h.do(t, http.MethodPut, base+"/c1", `{"op_id":"op-2","config_version":"v1","settings":{"name":"web","service_port":3001}}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update = %d", resp.StatusCode)
	}
	resp = h.do(t, http.MethodDelete, base+"/c1", `{"op_id":"op-3","config_version":"v1"}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete = %d", resp.StatusCode)
	}
	sent := h.hub.sent()
	if len(sent) != 3 ||
		sent[0].Action != "create" || sent[0].ConnectionID != "" || sent[0].Settings == nil || sent[0].Settings.Name != "api" || sent[0].Settings.ServicePort != 5000 ||
		sent[1].Action != "update" || sent[1].ConnectionID != "c1" || sent[1].ConfigVersion != "v1" || sent[1].Settings.ServicePort != 3001 ||
		sent[2].Action != "delete" || sent[2].ConnectionID != "c1" || sent[2].ConfigVersion != "v1" || sent[2].Settings != nil ||
		sent[0].OwnerID != alice.ID || sent[0].OperatorID != alice.ID {
		t.Fatalf("commands = %+v", sent)
	}

	// Malformed requests never reach the device.
	for _, r := range []struct{ method, path, body string }{
		{http.MethodPost, base, `{"op_id":"op-4"}`},
		{http.MethodPost, base, `{"op_id":"op-4","settings":{"name":""}}`},
		{http.MethodPost, base, `{"op_id":"op 4","settings":{"name":"x"}}`},
		{http.MethodPut, base + "/c1", `{"op_id":"op-4","settings":{"name":"web"}}`},
		{http.MethodPut, base + "/c1", `{"op_id":"op-4","config_version":"v1"}`},
		{http.MethodDelete, base + "/c1", `{"op_id":"op-4"}`},
	} {
		if resp := h.do(t, r.method, r.path, r.body, withBearer(token)); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s %s %s = %d, want 400", r.method, r.path, r.body, resp.StatusCode)
		}
	}
	if n := len(h.hub.sent()); n != 3 {
		t.Errorf("%d commands sent, want 3", n)
	}

	for err, want := range map[error]struct {
		status int
		code   string
	}{
		identity.ErrRemoteManageDisabled:   {http.StatusConflict, "manage_disabled"},
		identity.ErrRemoteConnectionExists: {http.StatusConflict, "connection_exists"},
		identity.ErrRemoteNotEditable:      {http.StatusBadRequest, "bad_request"},
	} {
		h.hub.fail = err
		resp := h.do(t, http.MethodPost, base, `{"op_id":"op-5","settings":{"name":"api"}}`, withBearer(token))
		if code := errorCode(t, resp); resp.StatusCode != want.status || code != want.code {
			t.Errorf("%v = %d %s, want %d %s", err, resp.StatusCode, code, want.status, want.code)
		}
	}
	h.hub.fail = nil
	refused := h.events("remote_command")
	if len(refused) != 3 || refused[0].detail["connection_name"] != "api" || refused[0].detail["action"] != "create" ||
		refused[0].detail["result"] != "refused" {
		t.Fatalf("refusals audited = %+v", refused)
	}
}

func TestNobodyOperatesAnotherPersonsDevice(t *testing.T) {
	h := newRemoteHarness(t)
	h.setDefault(t, identity.RemoteAllow)
	_, key, token := h.user(t, "alice")
	_, _, bobToken := h.user(t, "bob")
	id := h.pair(t, key, token)
	h.hub.online(id)
	h.hub.settle = func(op *identity.RemoteOp) { op.State = identity.RemoteOpDone }
	if resp := h.do(t, http.MethodPost, PathPrefix+"me/remote/devices/"+id+"/connections/c1/open",
		`{"op_id":"op-1","config_version":"v1"}`, withBearer(token)); resp.StatusCode != http.StatusOK {
		t.Fatal("alice could not open her own")
	}
	for name, resp := range map[string]*http.Response{
		"open": h.do(t, http.MethodPost, PathPrefix+"me/remote/devices/"+id+"/connections/c1/open",
			`{"op_id":"op-2","config_version":"v1"}`, withBearer(bobToken)),
		"close": h.do(t, http.MethodPost, PathPrefix+"me/remote/devices/"+id+"/connections/c1/close",
			`{"op_id":"op-3","instance_id":"i1"}`, withBearer(bobToken)),
		"read op": h.get(t, PathPrefix+"me/remote/devices/"+id+"/ops/op-1", withBearer(bobToken)),
	} {
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("bob's %s on alice's device = %d, want 404", name, resp.StatusCode)
		}
	}
	if n := len(h.hub.sent()); n != 1 {
		t.Fatalf("%d commands reached the hub, want alice's one", n)
	}
	// bob lists his devices and sees none of alice's.
	if devices := decode(t, h.get(t, PathPrefix+"me/remote/devices", withBearer(bobToken)))["devices"].([]interface{}); len(devices) != 0 {
		t.Errorf("bob sees %v", devices)
	}
}

func TestRecordRemoteOpWritesTheOperatorAndTheOwnerApart(t *testing.T) {
	h := newRemoteHarness(t)
	h.handler.RecordRemoteOp(identity.RemoteOp{OpID: "op-1", DeviceID: "rd_a", ConnectionID: "c1", Action: "open",
		OwnerID: "p-owner", OperatorID: "p-operator", State: identity.RemoteOpUnknown, Code: identity.RemoteOpCodeTimeout})
	ev := h.events("remote_command")
	if len(ev) != 1 || ev[0].principalID != "p-owner" || ev[0].detail["actor_id"] != "p-operator" ||
		ev[0].detail["owner_id"] != "p-owner" || ev[0].detail["self"] != false || ev[0].detail["result"] != "unknown" ||
		ev[0].detail["code"] != "timeout" || ev[0].detail["op_id"] != "op-1" {
		t.Fatalf("remote_command = %+v", ev)
	}
}

// --- RM-002, RM-013 from elsewhere in the console ---

func TestSuspendingDeletingOrRevokingTheKeyEndsThePairing(t *testing.T) {
	h := newRemoteHarness(t)
	h.setDefault(t, identity.RemoteAllow)
	_, adminToken := h.admin(t, "root")
	ctx := context.Background()

	alice, aliceKey, aliceToken := h.user(t, "alice")
	aliceDevice := h.pair(t, aliceKey, aliceToken)
	if resp := h.do(t, http.MethodPost, PathPrefix+"admin/users/"+alice.ID+"/suspend", "", withBearer(adminToken)); resp.StatusCode != http.StatusOK {
		t.Fatalf("suspend = %d", resp.StatusCode)
	}
	if d, _ := h.rstore.RemoteDeviceByID(ctx, aliceDevice); d.Status != identity.RemoteRevoked || d.RevokeReason != "principal_suspended" {
		t.Errorf("after suspension: %+v", d)
	}

	_, bobKey, bobToken := h.user(t, "bob")
	bobDevice := h.pair(t, bobKey, bobToken)
	if resp := h.do(t, http.MethodDelete, PathPrefix+"me/devicekeys/"+bobKey.id, "", withBearer(bobToken)); resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke device key = %d", resp.StatusCode)
	}
	if d, _ := h.rstore.RemoteDeviceByID(ctx, bobDevice); d.Status != identity.RemoteRevoked || d.RevokeReason != "device_key_revoked" {
		t.Errorf("after the device key was revoked: %+v", d)
	}

	carol, carolKey, carolToken := h.user(t, "carol")
	carolDevice := h.pair(t, carolKey, carolToken)
	if resp := h.do(t, http.MethodDelete, PathPrefix+"admin/users/"+carol.ID, "", withBearer(adminToken)); resp.StatusCode != http.StatusOK {
		t.Fatalf("delete user = %d", resp.StatusCode)
	}
	if _, err := h.rstore.RemoteDeviceByID(ctx, carolDevice); err == nil {
		t.Error("a deleted account's pairing is still there")
	}

	want := []string{aliceDevice + "/principal_suspended", bobDevice + "/device_key_revoked", carolDevice + "/principal_deleted"}
	if got := h.hub.told(); !slices.Equal(got, want) {
		t.Errorf("hub told %v, want %v", got, want)
	}
	var reasons []string
	for _, e := range h.events("remote_pairing_revoked") {
		reasons = append(reasons, e.detail["reason"].(string))
	}
	if !slices.Equal(reasons, []string{"principal_suspended", "device_key_revoked", "principal_deleted"}) {
		t.Errorf("audited revocations = %v", reasons)
	}
}

// --- administration ---

func TestTheRemoteAdminRoutesNeedRemoteManage(t *testing.T) {
	h := newRemoteHarness(t)
	_, _, token := h.user(t, "alice")
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "admin/remote/policy", ""},
		{http.MethodPut, "admin/remote/policy", `{"default":"allow"}`},
		{http.MethodGet, "admin/remote/users", ""},
		{http.MethodPut, "admin/users/whoever/remote", `{"access":"allow"}`},
		{http.MethodGet, "admin/remote/devices", ""},
		{http.MethodDelete, "admin/remote/devices/rd_x", ""},
	} {
		if resp := h.do(t, c.method, PathPrefix+c.path, c.body, withBearer(token)); resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s as a user = %d, want 403", c.method, c.path, resp.StatusCode)
		}
	}
	if def, _ := h.remote.Default(context.Background()); def != identity.RemoteDeny {
		t.Fatalf("a user changed the default to %s", def)
	}
}

func TestAnAdministratorSetsThePolicyAndTheAccountsAndCleansUpDevices(t *testing.T) {
	h := newRemoteHarness(t)
	root, adminToken := h.admin(t, "root")
	alice, aliceKey, aliceToken := h.user(t, "alice")
	bob, bobKey, bobToken := h.user(t, "bob")
	as := withBearer(adminToken)

	if body := decode(t, h.get(t, PathPrefix+"admin/remote/policy", as)); body["default"] != "deny" {
		t.Fatalf("a new installation's policy = %v", body)
	}
	if resp := h.do(t, http.MethodPut, PathPrefix+"admin/remote/policy", `{"default":"maybe"}`, as); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("default maybe = %d", resp.StatusCode)
	}
	resp := h.do(t, http.MethodPut, PathPrefix+"admin/remote/policy", `{"default":"allow"}`, as)
	if body := decode(t, resp); resp.StatusCode != http.StatusOK || body["default"] != "allow" || body["revoked_pairings"] != float64(0) {
		t.Fatalf("PUT allow = %d %v", resp.StatusCode, body)
	}
	aliceDevice := h.pair(t, aliceKey, aliceToken)
	bobDevice := h.pair(t, bobKey, bobToken)
	h.hub.online(bobDevice)

	// Per account: bob is denied while the default allows.
	resp = h.do(t, http.MethodPut, PathPrefix+"admin/users/"+bob.ID+"/remote", `{"access":"deny"}`, as)
	body := decode(t, resp)
	if resp.StatusCode != http.StatusOK || body["principal_id"] != bob.ID || body["access"] != "deny" ||
		body["effective"] != "deny" || body["revoked_pairings"] != float64(1) {
		t.Fatalf("PUT bob deny = %d %v", resp.StatusCode, body)
	}
	if resp := h.do(t, http.MethodPut, PathPrefix+"admin/users/nobody/remote", `{"access":"deny"}`, as); resp.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown account = %d", resp.StatusCode)
	}
	if resp := h.do(t, http.MethodPut, PathPrefix+"admin/users/"+bob.ID+"/remote", `{"access":"sometimes"}`, as); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("access sometimes = %d", resp.StatusCode)
	}

	users := decode(t, h.get(t, PathPrefix+"admin/remote/users?limit=50", as))
	if users["default"] != "allow" {
		t.Fatalf("users default = %v", users["default"])
	}
	seen := map[string]string{}
	for _, raw := range users["users"].([]interface{}) {
		u := raw.(map[string]interface{})
		p := u["principal"].(map[string]interface{})
		seen[p["id"].(string)] = u["access"].(string) + "/" + u["effective"].(string) + "/" + u["source"].(string)
	}
	if seen[alice.ID] != "follow/allow/default" || seen[bob.ID] != "deny/deny/account" || seen[root.ID] != "follow/allow/default" {
		t.Fatalf("users = %v", seen)
	}

	// The device list, filtered by last seen; the frontend sends milliseconds.
	if err := h.rstore.TouchRemoteDevice(context.Background(), aliceDevice, time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if err := h.rstore.TouchRemoteDevice(context.Background(), bobDevice, time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	resp = h.get(t, PathPrefix+"admin/remote/devices?seen_before=2026-11-20T16:00:00.000Z", as)
	list := decode(t, resp)
	devices, _ := list["devices"].([]interface{})
	if resp.StatusCode != http.StatusOK || len(devices) != 1 {
		t.Fatalf("seen before = %d %v", resp.StatusCode, list)
	}
	d := devices[0].(map[string]interface{})
	if d["id"] != aliceDevice || d["principal_id"] != alice.ID || d["principal_name"] != "alice" || d["status"] != "active" ||
		d["online"] != false || d["last_seen_at"] != "2026-11-20T12:00:00Z" || d["hostname"] != "devbox" {
		t.Fatalf("device = %v", d)
	}
	all := decode(t, h.get(t, PathPrefix+"admin/remote/devices", as))["devices"].([]interface{})
	statuses := map[string]string{}
	for _, raw := range all {
		d := raw.(map[string]interface{})
		statuses[d["id"].(string)] = d["status"].(string)
	}
	if statuses[aliceDevice] != "active" || statuses[bobDevice] != "revoked" {
		t.Fatalf("statuses = %v", statuses)
	}
	if resp := h.get(t, PathPrefix+"admin/remote/devices?seen_before=yesterday", as); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a bad seen_before = %d", resp.StatusCode)
	}
	if resp := h.get(t, PathPrefix+"admin/remote/devices?seenbefore=x", as); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a misspelled parameter = %d", resp.StatusCode)
	}

	resp = h.do(t, http.MethodDelete, PathPrefix+"admin/remote/devices/"+aliceDevice, "", as)
	if body := decode(t, resp); resp.StatusCode != http.StatusOK || body["deleted"] != aliceDevice {
		t.Fatalf("delete = %d %v", resp.StatusCode, body)
	}
	if resp := h.do(t, http.MethodDelete, PathPrefix+"admin/remote/devices/"+aliceDevice, "", as); resp.StatusCode != http.StatusNotFound {
		t.Errorf("deleting twice = %d", resp.StatusCode)
	}

	// Turning the default to deny reaches the followers only.
	_, carolKey, carolToken := h.user(t, "carol")
	carolDevice := h.pair(t, carolKey, carolToken)
	resp = h.do(t, http.MethodPut, PathPrefix+"admin/remote/policy", `{"default":"deny"}`, as)
	if body := decode(t, resp); body["revoked_pairings"] != float64(1) {
		t.Fatalf("PUT deny = %v", body)
	}
	want := []string{bobDevice + "/not_allowed", aliceDevice + "/device_deleted", carolDevice + "/not_allowed"}
	if got := h.hub.told(); !slices.Equal(got, want) {
		t.Errorf("hub told %v, want %v", got, want)
	}

	// The trail: who did each, and to whom.
	for kind, n := range map[string]int{
		"remote_policy_changed": 2, "remote_access_changed": 1, "remote_device_deleted": 1, "remote_pairing_revoked": 2,
	} {
		if got := len(h.events(kind)); got != n {
			t.Errorf("%s events = %d, want %d", kind, got, n)
		}
	}
	access := h.events("remote_access_changed")[0]
	if access.principalID != bob.ID || access.detail["actor_id"] != root.ID || access.detail["from"] != "follow" || access.detail["to"] != "deny" {
		t.Errorf("remote_access_changed = %+v", access)
	}
	deleted := h.events("remote_device_deleted")[0]
	if deleted.principalID != alice.ID || deleted.detail["actor_id"] != root.ID {
		t.Errorf("remote_device_deleted = %+v", deleted)
	}
}

func TestTheRemoteRoutesAre404WithoutRemote(t *testing.T) {
	h := newRemoteHarness(t)
	h.handler.Remote = nil
	_, _, token := h.user(t, "alice")
	if resp := h.get(t, PathPrefix+"me/remote/devices", withBearer(token)); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("without Remote = %d", resp.StatusCode)
	}
}
