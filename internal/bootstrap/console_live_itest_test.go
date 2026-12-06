//go:build integration

package bootstrap

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/config"
)

// console_live_itest_test.go drives the live connection view with a real
// tunnel: a real server, the real client from internal/cli/client, and the
// console API reading what the node is actually serving.
//
// A fake registry would prove the handler renders a struct. The requirement
// (CN-050) is that the view comes from the channels this process is serving,
// which only a real channel can establish.

// liveConsole is a running server plus a console session to query it with.
type liveConsole struct {
	*liveServer
	token   string
	adminID string
}

// startLiveConsole starts a server, seeds an admin, and logs into the console.
//
// The server answers to 127.0.0.1 because its tunnels are opened with device
// keys, the credential a device login is (AUTH-002), and a device key signs
// for the host it dials (AUTH-033): a server answering to any other name would
// rightly refuse the signature.
func startLiveConsole(t *testing.T, tweak func(*config.Config)) *liveConsole {
	t.Helper()
	ls := startServer(t, func(c *config.Config) {
		c.Control.Host = "127.0.0.1"
		if tweak != nil {
			tweak(c)
		}
	})
	if ls.deps.LocalAccounts == nil {
		t.Fatal("local accounts not wired")
	}
	// Created once, with the display name the tests assert on:
	// CreateOrUpdateAccount sets the display name only when it creates the
	// account, so seeding twice would leave the first one in place.
	p, err := ls.deps.LocalAccounts.CreateOrUpdateAccount(
		context.Background(), "admin", "correct-horse-battery-staple", "Admin")
	if err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	// ID-050: administration is the admin flag on the principal.
	p.IsAdmin = true
	if err := ls.deps.Principals.UpdatePrincipal(context.Background(), p); err != nil {
		t.Fatalf("grant admin: %v", err)
	}

	_, body := ls.do(t, http.MethodPost, consoleAPI+"auth/login", ls.host,
		map[string]string{"username": "admin", "password": "correct-horse-battery-staple"})
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("login: %v (%s)", err, body)
	}
	return &liveConsole{liveServer: ls, token: out.AccessToken, adminID: p.ID}
}

// api issues an authenticated console GET and decodes the JSON body.
func (c *liveConsole) api(t *testing.T, path string) map[string]interface{} {
	t.Helper()
	resp, body := c.authed(t, http.MethodGet, path, c.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d (%s)", path, resp.StatusCode, body)
	}
	var out map[string]interface{}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("GET %s: not JSON: %v (%s)", path, err, body)
	}
	return out
}

func (c *liveConsole) authed(t *testing.T, method, path, token string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, c.base+path, nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Host = c.host
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

// deviceKey registers a device key for principalID, as an approved `qalum
// login` on a machine called hostname leaves one, and returns what the client
// needs to sign with it.
func (c *liveConsole) deviceKey(t *testing.T, principalID, hostname string) *client.DeviceKeyAuth {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	key, err := c.deps.DeviceLogin.RegisterDirect(context.Background(), principalID, pub, hostname, "")
	if err != nil {
		t.Fatalf("RegisterDirect: %v", err)
	}
	return &client.DeviceKeyAuth{
		KeyID:      key.ID,
		PrivateKey: priv,
		Challenge: func(ctx context.Context, keyID string) ([]byte, error) {
			nonce, _, err := c.deps.TunnelAuth.IssueChallenge(ctx, keyID)
			return nonce, err
		},
	}
}

// openTunnel dials a real Control Channel for principalID with a new device key
// for a machine called hostname, and returns once the server has allocated a
// prefix. Cancelling the returned func closes it.
func (c *liveConsole) openTunnel(t *testing.T, principalID, hostname, prefix string) (allocated string, stop func()) {
	t.Helper()
	key := c.deviceKey(t, principalID, hostname)

	// A minimal upstream, so the tunnel has something real to forward to.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("upstream ok"))
	}))
	port := upstreamPort(t, upstream.URL)

	ctx, cancel := context.WithCancel(context.Background())
	established := make(chan client.Established, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = client.DialAndRun(ctx, client.ConnectOptions{
			ServerURL:       "ws://" + strings.TrimPrefix(c.base, "http://") + "/connect",
			DeviceKey:       key,
			Upstream:        client.Upstream{Port: port, Protocol: "http"},
			RequestedPrefix: prefix,
			Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
			OnEstablished:   func(e client.Established) { established <- e },
		})
	}()

	select {
	case e := <-established:
		allocated = e.Allocated
	case <-time.After(5 * time.Second):
		cancel()
		upstream.Close()
		t.Fatal("tunnel did not establish within 5s")
	}
	return allocated, func() {
		cancel()
		upstream.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
}

func upstreamPort(t *testing.T, rawURL string) int {
	t.Helper()
	idx := strings.LastIndex(rawURL, ":")
	if idx < 0 {
		t.Fatalf("no port in %q", rawURL)
	}
	n := 0
	for _, ch := range rawURL[idx+1:] {
		if ch < '0' || ch > '9' {
			t.Fatalf("bad port in %q", rawURL)
		}
		n = n*10 + int(ch-'0')
	}
	return n
}

// connections pulls the connection array out of a live-view response.
func connections(t *testing.T, body map[string]interface{}) []map[string]interface{} {
	t.Helper()
	raw, ok := body["connections"].([]interface{})
	if !ok {
		t.Fatalf("no connections array in %v", body)
	}
	out := make([]map[string]interface{}, 0, len(raw))
	for _, r := range raw {
		m, ok := r.(map[string]interface{})
		if !ok {
			t.Fatalf("connection is not an object: %v", r)
		}
		out = append(out, m)
	}
	return out
}

// CN-050/CN-051: a live tunnel appears in the admin view with the fields
// ID-060 asks for, and disappears when it closes.
func TestALiveTunnelAppearsInTheAdminConnectionView(t *testing.T) {
	c := startLiveConsole(t, nil)

	before := connections(t, c.api(t, consoleAPI+"admin/connections"))
	if len(before) != 0 {
		t.Fatalf("connections before any tunnel = %d, want 0", len(before))
	}

	allocated, stop := c.openTunnel(t, c.adminID, "laptop", "demo")

	body := c.api(t, consoleAPI+"admin/connections")
	// CN-052: the response names the node it came from.
	if node, _ := body["node"].(string); node == "" {
		t.Error("the live view does not identify its node (CN-052)")
	}
	live := connections(t, body)
	if len(live) != 1 {
		t.Fatalf("connections = %d, want 1", len(live))
	}
	conn := live[0]
	for field, want := range map[string]interface{}{
		"prefix":         allocated,
		"principal_id":   c.adminID,
		"principal_name": "Admin",
	} {
		if conn[field] != want {
			t.Errorf("%s = %v, want %v", field, conn[field], want)
		}
	}
	for _, field := range []string{"session_id", "credential_id", "started_at", "public_host"} {
		if s, _ := conn[field].(string); s == "" {
			t.Errorf("%s is empty; ID-060 needs it to identify the tunnel", field)
		}
	}
	if conn["credential_label"] != "laptop" {
		t.Errorf("credential_label = %v, want laptop -- the view must say which device", conn["credential_label"])
	}
	if _, ok := conn["elapsed_seconds"].(float64); !ok {
		t.Error("elapsed_seconds missing; ID-060 asks for the duration, not just the start")
	}

	// The session id names a row in the history too, so the live view and the
	// audit trail agree about what this tunnel is called.
	sid, _ := conn["session_id"].(string)
	rec, err := c.deps.Sessions.SessionByID(context.Background(), sid)
	if err != nil {
		t.Fatalf("the live session id does not name a session row: %v", err)
	}
	if rec.AllocatedPrefix != allocated {
		t.Fatalf("session row prefix = %q, want %q", rec.AllocatedPrefix, allocated)
	}

	stop()

	// CN-050: the view is the channels being served, so a closed tunnel leaves
	// it -- unlike the session row, which stays as history.
	deadline := time.Now().Add(3 * time.Second)
	for {
		if len(connections(t, c.api(t, consoleAPI+"admin/connections"))) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a closed tunnel is still listed as live (CN-050)")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// And the history kept it.
	if _, err := c.deps.Sessions.SessionByID(context.Background(), sid); err != nil {
		t.Fatalf("the session row vanished with the tunnel: %v", err)
	}
}

// CN-022: /me is scoped to the caller. The test that matters is not that the
// filter works, but that another user's live tunnel is invisible.
func TestMyConnectionsShowsOnlyMyOwn(t *testing.T) {
	c := startLiveConsole(t, nil)

	other, err := c.deps.LocalAccounts.CreateOrUpdateAccount(
		context.Background(), "bob", "correct-horse-battery-staple", "Bob")
	if err != nil {
		t.Fatalf("seed bob: %v", err)
	}

	_, stopMine := c.openTunnel(t, c.adminID, "my-laptop", "mine")
	defer stopMine()
	_, stopTheirs := c.openTunnel(t, other.ID, "their-laptop", "theirs")
	defer stopTheirs()

	// The admin view sees both.
	if got := len(connections(t, c.api(t, consoleAPI+"admin/connections"))); got != 2 {
		t.Fatalf("admin connections = %d, want 2", got)
	}

	// The user view sees one: its own.
	mine := connections(t, c.api(t, consoleAPI+"me/connections"))
	if len(mine) != 1 {
		t.Fatalf("me/connections = %d, want 1", len(mine))
	}
	if mine[0]["principal_id"] != c.adminID {
		t.Fatalf("me/connections returned principal %v, want %v", mine[0]["principal_id"], c.adminID)
	}
	if mine[0]["prefix"] != "mine" {
		t.Fatalf("me/connections prefix = %v, want mine", mine[0]["prefix"])
	}

	// Bob logs in and sees his, not the admin's.
	_, body := c.do(t, http.MethodPost, consoleAPI+"auth/login", c.host,
		map[string]string{"username": "bob", "password": "correct-horse-battery-staple"})
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("bob login: %v (%s)", err, body)
	}
	resp, raw := c.authed(t, http.MethodGet, consoleAPI+"me/connections", out.AccessToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob me/connections = %d (%s)", resp.StatusCode, raw)
	}
	var bobBody map[string]interface{}
	if err := json.Unmarshal(raw, &bobBody); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	bobConns := connections(t, bobBody)
	if len(bobConns) != 1 || bobConns[0]["principal_id"] != other.ID {
		t.Fatalf("bob sees %d connections owned by %v; a user must see only their own (CN-022)",
			len(bobConns), bobConns)
	}

	// And an ordinary user cannot reach the admin view at all (CN-021).
	adminResp, _ := c.authed(t, http.MethodGet, consoleAPI+"admin/connections", out.AccessToken)
	if adminResp.StatusCode != http.StatusForbidden {
		t.Fatalf("bob on admin/connections = %d, want 403", adminResp.StatusCode)
	}
}

// CN-062: the device list says which device key is connected right now, which
// is how a user identifies the machine in front of them. The owner's list and
// an administrator's view of it say the same.
func TestDeviceListReportsWhichDeviceIsConnected(t *testing.T) {
	c := startLiveConsole(t, nil)

	idle := c.deviceKey(t, c.adminID, "desktop")
	_, stop := c.openTunnel(t, c.adminID, "laptop", "demo")
	defer stop()

	byHostname := func(path string) map[string]map[string]interface{} {
		t.Helper()
		keys, _ := c.api(t, path)["device_keys"].([]interface{})
		out := map[string]map[string]interface{}{}
		for _, k := range keys {
			m := k.(map[string]interface{})
			out[m["hostname"].(string)] = m
		}
		return out
	}
	for _, path := range []string{consoleAPI + "me/devicekeys", consoleAPI + "admin/users/" + c.adminID + "/devicekeys"} {
		keys := byHostname(path)
		if len(keys) != 2 {
			t.Fatalf("%s: device keys = %d, want 2", path, len(keys))
		}
		if keys["laptop"]["connected"] != true {
			t.Errorf("%s: the connected device is not marked connected (CN-062)", path)
		}
		if keys["desktop"]["connected"] != false {
			t.Errorf("%s: an idle device is marked connected", path)
		}
		if keys["desktop"]["id"] != idle.KeyID {
			t.Errorf("%s: device id = %v, want %v", path, keys["desktop"]["id"], idle.KeyID)
		}
	}

	// CN-061: revocation is not deletion, and the list says so rather than
	// dropping the row.
	if err := c.deps.TunnelAuth.RevokeDeviceKey(context.Background(), idle.KeyID, "test"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	keys := byHostname(consoleAPI + "me/devicekeys")
	if len(keys) != 2 {
		t.Fatalf("device keys after revocation = %d, want 2 -- a revoked device must stay visible (CN-061)", len(keys))
	}
	if s, _ := keys["desktop"]["revoked_at"].(string); s == "" {
		t.Error("revoked_at is empty on a revoked device")
	}
}

// The admin user view is the one that answers "can I delete this account"
// (ID-051), so its counts have to be real.
func TestAdminUserDetailCountsDevicesAndLiveTunnels(t *testing.T) {
	c := startLiveConsole(t, nil)
	_, stop := c.openTunnel(t, c.adminID, "laptop", "demo")
	defer stop()

	body := c.api(t, consoleAPI+"admin/users/"+c.adminID)
	if got, _ := body["live_connections"].(float64); got != 1 {
		t.Errorf("live_connections = %v, want 1", body["live_connections"])
	}
	// The device key the tunnel was opened with. Counting the credential table
	// AUTH-001 replaced, as this view used to, gave 0 here.
	if got, _ := body["devices"].(float64); got != 1 {
		t.Errorf("devices = %v, want 1", body["devices"])
	}
	if got, _ := body["sessions"].(float64); got != 1 {
		t.Errorf("sessions = %v, want 1", body["sessions"])
	}
	principal, _ := body["principal"].(map[string]interface{})
	roles, _ := principal["roles"].([]interface{})
	found := false
	for _, r := range roles {
		if r == "admin" {
			found = true
		}
	}
	if !found {
		t.Errorf("the detail view reports roles %v, want the admin role among them", roles)
	}
}

// ID-060 read side: the history keeps what the live view drops.
func TestSessionHistoryOutlivesTheTunnel(t *testing.T) {
	c := startLiveConsole(t, nil)
	_, stop := c.openTunnel(t, c.adminID, "laptop", "demo")
	stop()

	deadline := time.Now().Add(3 * time.Second)
	for {
		body := c.api(t, consoleAPI+"admin/sessions")
		sessions, _ := body["sessions"].([]interface{})
		if len(sessions) == 1 {
			s := sessions[0].(map[string]interface{})
			if ended, _ := s["ended_at"].(string); ended != "" {
				if s["allocated_prefix"] != "demo" {
					t.Fatalf("allocated_prefix = %v, want demo", s["allocated_prefix"])
				}
				if reason, _ := s["end_reason"].(string); reason == "" {
					t.Error("end_reason is empty; AUD-002 asks the row to say how it ended")
				}
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the closed tunnel never appeared as a closed session row")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
