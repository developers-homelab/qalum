//go:build integration

package bootstrap

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/developers-homelab/qalum/internal/audit"
	"github.com/developers-homelab/qalum/internal/console"
	"github.com/developers-homelab/qalum/internal/identity"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_itest_test.go runs Qalum Remote through the server as it is wired
// for production: the CLI's signed pairing request, the owner's confirmation
// in a console session, a device opening its Remote channel on the Control
// Host, a command the console sends and the device verifies with the server
// key it was given at pairing, and a policy change that revokes it
// (DESIGN.qalum-remote.md).

// remoteOwner is an account with a device key, as `qalum login` leaves one,
// and a fresh console session.
type remoteOwner struct {
	*adminClient
	token string
}

func newRemoteOwner(t *testing.T) *remoteOwner {
	t.Helper()
	return newRemoteOwnerHolding(t, identity.RoleAdmin, identity.RoleUser)
}

// newRemoteOwnerHolding is newRemoteOwner for an account that holds exactly
// these roles.
func newRemoteOwnerHolding(t *testing.T, roles ...string) *remoteOwner {
	t.Helper()
	a := newAdminClient(t, roles...)
	p, err := a.deps.Principals.PrincipalByID(context.Background(), "p-admin")
	if err != nil {
		t.Fatal(err)
	}
	// p-admin has no password, so confirming needs a session younger than
	// ten minutes (RM-011): this one is.
	issued, err := a.deps.ConsoleSessions.Login(context.Background(), p, console.SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	return &remoteOwner{adminClient: a, token: issued.AccessToken}
}

// session sends a console request with the browser session.
func (o *remoteOwner) session(method, path, body string) (*http.Response, map[string]interface{}) {
	o.t.Helper()
	req, _ := http.NewRequest(method, o.base+path, strings.NewReader(body))
	req.Host = controlHost
	req.Header.Set("Authorization", "Bearer "+o.token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		o.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]interface{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func (o *remoteOwner) signedJSON(method, path, body string) (*http.Response, map[string]interface{}) {
	o.t.Helper()
	var raw []byte
	if body != "" {
		raw = []byte(body)
	}
	resp, answer := o.doBody(method, path, raw)
	var out map[string]interface{}
	_ = json.Unmarshal(answer, &out)
	return resp, out
}

// remotePairing is what a device keeps after RM-012.
type remotePairing struct {
	deviceID  string
	version   int
	priv      ed25519.PrivateKey
	serverKey ed25519.PublicKey
}

// pairDevice runs RM-010..RM-012 the way the CLI and the console do.
func (o *remoteOwner) pairDevice() remotePairing {
	o.t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	resp, started := o.signedJSON(http.MethodPost, "/v1/console/me/remote/pairings",
		`{"remote_public_key":"`+wire.EncodeKey(pub)+`","hostname":"devbox"}`)
	if resp.StatusCode != http.StatusCreated {
		o.t.Fatalf("start pairing = %d %v", resp.StatusCode, started)
	}
	id := started["device_id"].(string)
	if started["confirm_url"] != "https://"+controlHost+"/console/remote/pair/"+id {
		o.t.Errorf("confirm_url = %v", started["confirm_url"])
	}
	resp, body := o.session(http.MethodPost, "/v1/console/me/remote/pairings/"+id+"/confirm",
		`{"code":"`+started["code"].(string)+`"}`)
	if resp.StatusCode != http.StatusOK {
		o.t.Fatalf("confirm = %d %v", resp.StatusCode, body)
	}
	resp, polled := o.signedJSON(http.MethodGet, "/v1/console/me/remote/pairings/"+id, "")
	p, _ := polled["pairing"].(map[string]interface{})
	if resp.StatusCode != http.StatusOK || p["status"] != "active" {
		o.t.Fatalf("poll = %d %v", resp.StatusCode, polled)
	}
	server, err := wire.DecodeKey(started["server_public_key"].(string))
	if err != nil {
		o.t.Fatal(err)
	}
	return remotePairing{deviceID: id, version: int(p["pairing_version"].(float64)), priv: priv, serverKey: server}
}

// challenge asks for a nonce as a device does, and returns the status.
func (o *remoteOwner) challenge(deviceID string) (int, []byte) {
	o.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, o.base+wire.RemoteChallengePath,
		strings.NewReader(`{"device_id":"`+deviceID+`"}`))
	req.Host = controlHost
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		o.t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Nonce string `json:"nonce"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	nonce, _ := wire.DecodeKey(body.Nonce)
	return resp.StatusCode, nonce
}

// dial opens the Remote channel; on refusal it returns the status and the
// error code instead.
func (o *remoteOwner) dial(p remotePairing) (*websocket.Conn, int, string) {
	o.t.Helper()
	status, nonce := o.challenge(p.deviceID)
	if status != http.StatusOK {
		o.t.Fatalf("challenge = %d", status)
	}
	h := http.Header{}
	h.Set(wire.HeaderRemoteDevice, p.deviceID)
	h.Set(wire.HeaderChallenge, wire.EncodeKey(nonce))
	h.Set(wire.HeaderSignature, wire.SignRemoteChallenge(p.priv, controlHost, p.deviceID, nonce))
	ws, resp, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(o.base, "http")+wire.RemoteConnectPath,
		&websocket.DialOptions{HTTPHeader: h, Host: controlHost})
	if err != nil {
		if resp == nil {
			o.t.Fatalf("dial: %v", err)
		}
		raw, _ := io.ReadAll(resp.Body)
		var body struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &body)
		return nil, resp.StatusCode, body.Error
	}
	o.t.Cleanup(func() { _ = ws.CloseNow() })
	return ws, http.StatusSwitchingProtocols, ""
}

func readRemote(t *testing.T, ws *websocket.Conn) (wire.RemoteMessage, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, b, err := ws.Read(ctx)
	if err != nil {
		return wire.RemoteMessage{}, err
	}
	var m wire.RemoteMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m, nil
}

func writeRemote(t *testing.T, ws *websocket.Conn, m wire.RemoteMessage) {
	t.Helper()
	b, _ := json.Marshal(m)
	if err := ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

func TestRemotePairsConnectsRunsACommandAndIsRevokedEndToEnd(t *testing.T) {
	o := newRemoteOwner(t)
	ctx := context.Background()

	if resp, body := o.signedJSON(http.MethodPut, "/v1/console/admin/remote/policy", `{"default":"allow"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("policy allow = %d %v", resp.StatusCode, body)
	}
	p := o.pairDevice()

	ws, status, code := o.dial(p)
	if ws == nil {
		t.Fatalf("connect = %d %s", status, code)
	}
	hello, err := readRemote(t, ws)
	if err != nil || hello.T != wire.RemoteHello || hello.DeviceID != p.deviceID || hello.PairingVersion != p.version {
		t.Fatalf("hello = %+v (%v)", hello, err)
	}
	writeRemote(t, ws, wire.RemoteMessage{T: wire.RemoteSnapshot, Generation: hello.Generation, Seq: 1,
		Connections: []wire.RemoteConnection{{ID: "c1", Name: "web", Scope: wire.RemoteScopeLocal, Dir: "shop",
			Version: "v1", Target: "127.0.0.1:3000", Prefix: "shop-web", State: wire.RemoteStateClosed}}})

	// The owner's page: online, synced, and where the connection will answer.
	var conn map[string]interface{}
	deadline := time.Now().Add(5 * time.Second)
	for conn == nil {
		_, list := o.session(http.MethodGet, "/v1/console/me/remote/devices", "")
		if devices, _ := list["devices"].([]interface{}); len(devices) == 1 {
			d := devices[0].(map[string]interface{})
			if conns, _ := d["connections"].([]interface{}); d["synced"] == true && len(conns) == 1 {
				conn = conns[0].(map[string]interface{})
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the device never showed synced: %v", list)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if conn["expected_url"] != "https://shop-web.tunnel.example.com" {
		t.Errorf("expected_url = %v", conn["expected_url"])
	}

	// The device answers the command, having checked the signature with the
	// key it was given at pairing (RM-041).
	verified := make(chan bool, 1)
	go func() {
		m, err := readRemote(t, ws)
		if err != nil || m.T != wire.RemoteCmd {
			verified <- false
			return
		}
		ok := wire.VerifyCommand(p.serverKey, controlHost, m) && m.DeviceID == p.deviceID &&
			m.PairingVersion == p.version && m.ConnectionID == "c1" && m.ConfigVersion == "v1"
		verified <- ok
		b, _ := json.Marshal(wire.RemoteMessage{T: wire.RemoteResult, OpID: m.OpID, OK: true,
			InstanceID: "inst-1", PublicURL: "https://shop-web.tunnel.example.com"})
		_ = ws.Write(context.Background(), websocket.MessageText, b)
	}()
	resp, body := o.session(http.MethodPost, "/v1/console/me/remote/devices/"+p.deviceID+"/connections/c1/open",
		`{"op_id":"op-e2e-1","config_version":"v1"}`)
	op, _ := body["op"].(map[string]interface{})
	if resp.StatusCode != http.StatusOK || op["state"] != "done" || op["public_url"] != "https://shop-web.tunnel.example.com" {
		t.Fatalf("open = %d %v", resp.StatusCode, body)
	}
	if !<-verified {
		t.Fatal("the command the device received does not verify with the pairing's server key")
	}
	// RM-070: the outcome is on the trail, operator and owner apart.
	deadline = time.Now().Add(5 * time.Second)
	for {
		page, err := o.deps.Audit.Read(ctx, audit.Query{Filter: audit.ExportFilter{EventTypes: []string{"remote_command"}}})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Records) == 1 {
			var d map[string]interface{}
			_ = json.Unmarshal([]byte(page.Records[0].Detail), &d)
			if d["result"] != "done" || d["actor_id"] != "p-admin" || d["owner_id"] != "p-admin" || d["op_id"] != "op-e2e-1" {
				t.Errorf("remote_command = %v", d)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("remote_command records = %d", len(page.Records))
		}
		time.Sleep(20 * time.Millisecond)
	}

	// RM-002: the default turns to deny and the account follows it. The
	// device is told, and closed with 4003.
	if resp, body := o.signedJSON(http.MethodPut, "/v1/console/admin/remote/policy", `{"default":"deny"}`); resp.StatusCode != http.StatusOK ||
		body["revoked_pairings"] != float64(1) {
		t.Fatalf("policy deny = %d %v", resp.StatusCode, body)
	}
	m, err := readRemote(t, ws)
	if err != nil || m.T != wire.RemoteRevoke || m.Reason != identity.RemoteReasonNotAllowed {
		t.Fatalf("after deny the device read %+v (%v)", m, err)
	}
	if _, err := readRemote(t, ws); websocket.CloseStatus(err) != wire.RemoteCloseRevoked {
		t.Fatalf("closed with %v, want 4003", err)
	}
	if status, _ := o.challenge(p.deviceID); status != http.StatusNotFound {
		t.Fatalf("a revoked pairing's challenge = %d, want 404", status)
	}
}

// RM-002, RM-003: the account loses remote:enable -- its only role, user, is
// removed; effective permissions are the union of the roles held, so nothing
// else gives it back. The handshake is refused, the pairing is not revoked,
// and the same pairing connects again once the role is back.
func TestLosingRemoteEnableRefusesTheChannelButKeepsThePairing(t *testing.T) {
	o := newRemoteOwnerHolding(t, identity.RoleUser)
	ctx := context.Background()
	if _, _, err := o.deps.Remote.SetDefault(ctx, identity.RemoteAllow, "test"); err != nil {
		t.Fatal(err)
	}
	p := o.pairDevice()
	ws, status, _ := o.dial(p)
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("connect = %d", status)
	}
	if m, err := readRemote(t, ws); err != nil || m.T != wire.RemoteHello {
		t.Fatalf("hello = (%+v, %v)", m, err)
	}
	_ = ws.Close(websocket.StatusNormalClosure, "")

	if err := o.deps.Roles.RevokeRole(ctx, "p-admin", identity.RoleUser); err != nil {
		t.Fatal(err)
	}
	if _, status, code := o.dial(p); status != http.StatusForbidden || code != "remote_not_allowed" {
		t.Fatalf("connect without remote:enable = %d %s, want 403 remote_not_allowed", status, code)
	}
	d, err := o.deps.Remote.Store.RemoteDeviceByID(ctx, p.deviceID)
	if err != nil || d.Status != identity.RemoteActive {
		t.Fatalf("the pairing after the refusal = (%+v, %v), want it kept active", d, err)
	}

	if err := o.deps.Roles.GrantRole(ctx, "p-admin", identity.RoleUser, ""); err != nil {
		t.Fatal(err)
	}
	if _, status, code := o.dial(p); status != http.StatusSwitchingProtocols {
		t.Fatalf("connect with remote:enable back = %d %s", status, code)
	}
}

func TestRemoteConnectIsRefusedOnceTheOriginalDeviceKeyIsRevoked(t *testing.T) {
	o := newRemoteOwner(t)
	ctx := context.Background()
	if resp, _ := o.signedJSON(http.MethodPut, "/v1/console/admin/remote/policy", `{"default":"allow"}`); resp.StatusCode != http.StatusOK {
		t.Fatal("policy allow")
	}
	p := o.pairDevice()
	// Revoked in the key table alone, as if the revocation had happened where
	// no hook ran: the channel's own check is what refuses it (RM-020).
	if err := o.deps.Keys.RevokeDeviceKey(ctx, o.keyID, "lost laptop", time.Now()); err != nil {
		t.Fatal(err)
	}
	ws, status, code := o.dial(p)
	if ws != nil || status != http.StatusForbidden || code != "device_key_revoked" {
		t.Fatalf("connect with the device key revoked = %d %q", status, code)
	}
}

func TestTheRemoteEndpointsAreOnTheControlHostOnly(t *testing.T) {
	ls := startServer(t, nil)
	for _, host := range []string{"myapp.tunnel.example.com", "elsewhere.example.org"} {
		req, _ := http.NewRequest(http.MethodPost, ls.base+wire.RemoteChallengePath, bytes.NewReader([]byte(`{"device_id":"rd_x"}`)))
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		// Not the Remote handler's 404 (which says so in JSON with a message
		// about pairing): the tunnel's, or nobody's.
		if strings.Contains(string(raw), "pairing") {
			t.Errorf("%s reached the Remote handler: %d %s", host, resp.StatusCode, raw)
		}
	}
	req, _ := http.NewRequest(http.MethodPost, ls.base+wire.RemoteChallengePath, bytes.NewReader([]byte(`{"device_id":"rd_x"}`)))
	req.Host = controlHost
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(raw), "pairing") {
		t.Fatalf("the Control Host = %d %s", resp.StatusCode, raw)
	}
}
