//go:build integration

package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_hub_test.go drives the Remote channel (RM-020..RM-043) with a fake
// device speaking pkg/protocol over a real WebSocket: what the server sends,
// which of the device's snapshots and results it takes, and what becomes of
// an operation when the channel it went out on goes away. The pairing checks
// themselves are identity's, covered in sqlitestore/remote_test.go; here a
// fake stands in for them.

const hubAudience = "control.example.com"

// fakeRemoteAuth is the identity layer as the hub sees it.
type fakeRemoteAuth struct {
	mu      sync.Mutex
	devices map[string]*identity.RemoteDevice
	nonces  map[string][]byte
	// refuse, when set for a device, is what every check of it answers.
	refuse map[string]error
	// validations counts ValidateRemote calls per device.
	validations map[string]int
}

func newFakeRemoteAuth() *fakeRemoteAuth {
	return &fakeRemoteAuth{
		devices: map[string]*identity.RemoteDevice{}, nonces: map[string][]byte{},
		refuse: map[string]error{}, validations: map[string]int{},
	}
}

func (a *fakeRemoteAuth) add(id, owner string) ed25519.PrivateKey {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.devices[id] = &identity.RemoteDevice{ID: id, PrincipalID: owner, RemotePublicKey: pub,
		Status: identity.RemoteActive, PairingVersion: 3}
	return priv
}

func (a *fakeRemoteAuth) setRefusal(id string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.refuse[id] = err
}

func (a *fakeRemoteAuth) IssueRemoteChallenge(_ context.Context, id string) ([]byte, time.Duration, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.devices[id]; !ok {
		return nil, 0, identity.ErrNotFound
	}
	n := make([]byte, 32)
	_, _ = rand.Read(n)
	a.nonces[id] = n
	return n, time.Minute, nil
}

func (a *fakeRemoteAuth) AuthenticateRemote(_ context.Context, id string, nonce []byte, sig string) (*identity.RemoteDevice, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	d, ok := a.devices[id]
	if !ok || !bytes.Equal(a.nonces[id], nonce) {
		return nil, identity.ErrInvalidToken
	}
	delete(a.nonces, id)
	if !protocol.VerifyRemoteChallenge(d.RemotePublicKey, hubAudience, id, nonce, sig) {
		return nil, identity.ErrBadSignature
	}
	if err := a.refuse[id]; err != nil {
		return nil, err
	}
	return d.Clone(), nil
}

func (a *fakeRemoteAuth) ValidateRemote(_ context.Context, id string, _ int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.validations[id]++
	return a.refuse[id]
}

func (a *fakeRemoteAuth) TouchRemote(context.Context, string, time.Time) error { return nil }

type hubHarness struct {
	t      *testing.T
	hub    *RemoteHub
	auth   *fakeRemoteAuth
	srv    *httptest.Server
	server ed25519.PublicKey

	mu       sync.Mutex
	finished []identity.RemoteOp
}

func newHubHarness(t *testing.T, tune func(*RemoteHubOptions)) *hubHarness {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	h := &hubHarness{t: t, auth: newFakeRemoteAuth(), server: pub}
	opts := RemoteHubOptions{
		Auth: h.auth, SigningKey: priv, Audience: hubAudience,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		PingInterval: 50 * time.Millisecond, IdleTimeout: 5 * time.Second,
		OnFinish: func(op identity.RemoteOp) {
			h.mu.Lock()
			h.finished = append(h.finished, op)
			h.mu.Unlock()
		},
	}
	if tune != nil {
		tune(&opts)
	}
	h.hub = NewRemoteHub(opts)
	h.srv = httptest.NewServer(h.hub.Handler())
	t.Cleanup(h.srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go h.hub.Run(ctx)
	return h
}

func (h *hubHarness) finishedOps() []identity.RemoteOp {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]identity.RemoteOp(nil), h.finished...)
}

// fakeDevice is a paired device's Remote channel, from the device's side.
type fakeDevice struct {
	t     *testing.T
	id    string
	ws    *websocket.Conn
	msgs  chan protocol.RemoteMessage
	done  chan struct{}
	close websocket.StatusCode
	hello protocol.RemoteMessage
}

// headers runs the challenge and signs it, the way RM-020 says.
func (h *hubHarness) headers(id string, priv ed25519.PrivateKey) http.Header {
	h.t.Helper()
	resp, err := http.Post(h.srv.URL+protocol.RemoteChallengePath, "application/json",
		strings.NewReader(`{"device_id":"`+id+`"}`))
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Nonce     string `json:"nonce"`
		ExpiresIn int    `json:"expires_in"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&body) != nil || body.ExpiresIn <= 0 {
		h.t.Fatalf("challenge for %s = %d %+v", id, resp.StatusCode, body)
	}
	nonce, err := protocol.DecodeKey(body.Nonce)
	if err != nil {
		h.t.Fatal(err)
	}
	hd := http.Header{}
	hd.Set(protocol.HeaderRemoteDevice, id)
	hd.Set(protocol.HeaderChallenge, body.Nonce)
	hd.Set(protocol.HeaderSignature, protocol.SignRemoteChallenge(priv, hubAudience, id, nonce))
	return hd
}

// connect opens the channel and reads hello. read false leaves the device
// deaf, so it answers no ping.
func (h *hubHarness) connect(id string, priv ed25519.PrivateKey, read bool) *fakeDevice {
	h.t.Helper()
	ws, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(h.srv.URL, "http")+protocol.RemoteConnectPath,
		&websocket.DialOptions{HTTPHeader: h.headers(id, priv)})
	if err != nil {
		h.t.Fatalf("dial: %v", err)
	}
	d := &fakeDevice{t: h.t, id: id, ws: ws, msgs: make(chan protocol.RemoteMessage, 64), done: make(chan struct{})}
	h.t.Cleanup(func() { _ = ws.CloseNow() })
	if !read {
		close(d.done)
		return d
	}
	go func() {
		defer close(d.done)
		for {
			_, b, err := ws.Read(context.Background())
			if err != nil {
				d.close = websocket.CloseStatus(err)
				return
			}
			var m protocol.RemoteMessage
			if json.Unmarshal(b, &m) == nil {
				d.msgs <- m
			}
		}
	}()
	d.hello = d.next(protocol.RemoteHello)
	return d
}

func (d *fakeDevice) next(want string) protocol.RemoteMessage {
	d.t.Helper()
	select {
	case m := <-d.msgs:
		if m.T != want {
			d.t.Fatalf("got a %q message, want %q: %+v", m.T, want, m)
		}
		return m
	case <-time.After(3 * time.Second):
		d.t.Fatalf("no %q message", want)
	}
	return protocol.RemoteMessage{}
}

// quiet asserts the device is sent nothing for a moment.
func (d *fakeDevice) quiet() {
	d.t.Helper()
	select {
	case m := <-d.msgs:
		d.t.Fatalf("the device was sent %+v", m)
	case <-time.After(150 * time.Millisecond):
	}
}

func (d *fakeDevice) send(m protocol.RemoteMessage) {
	d.t.Helper()
	b, _ := json.Marshal(m)
	if err := d.ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		d.t.Fatalf("send: %v", err)
	}
}

// sync waits until the server has read everything sent before it: the pong
// comes from the server's read loop, which handles messages in order.
func (d *fakeDevice) sync() {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := d.ws.Ping(ctx); err != nil {
		d.t.Fatalf("ping: %v", err)
	}
}

func (d *fakeDevice) snapshot(seq int64, conns ...protocol.RemoteConnection) {
	d.t.Helper()
	d.send(protocol.RemoteMessage{T: protocol.RemoteSnapshot, Generation: d.hello.Generation, Seq: seq, Connections: conns})
	d.sync()
}

// closed waits for the server to close the channel and returns the code.
func (d *fakeDevice) closed() websocket.StatusCode {
	d.t.Helper()
	select {
	case <-d.done:
		return d.close
	case <-time.After(5 * time.Second):
		d.t.Fatal("the channel was not closed")
	}
	return 0
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func conn(id, version, state, instance string) protocol.RemoteConnection {
	return protocol.RemoteConnection{ID: id, Name: id, Scope: protocol.RemoteScopeGlobal, Version: version,
		Target: "127.0.0.1:3000", Prefix: "web", State: state, InstanceID: instance}
}

func openCmd(device, owner, op, cid, version string) identity.RemoteCommand {
	return identity.RemoteCommand{DeviceID: device, OwnerID: owner, OperatorID: owner, OpID: op,
		Action: protocol.RemoteOpen, ConnectionID: cid, ConfigVersion: version}
}

// RM-080: the hub forwards only actions on a connection. One that would change
// the device's servers is refused before anything is recorded or sent.
func TestACommandOnTheDevicesServersIsRefused(t *testing.T) {
	h := newHubHarness(t, nil)
	d := h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	d.snapshot(1, conn("c1", "v1", "closed", ""))
	ctx := context.Background()
	for _, action := range []string{"use_server", "add_server", "delete_server", "update_server"} {
		c := openCmd("rd_a", "alice", "op-"+action, "c1", "v1")
		c.Action = action
		if op, err := h.hub.Command(ctx, c); err == nil {
			t.Errorf("%s was accepted (op %+v); a Remote command acts only on connections", action, op)
		}
	}
	// The refusals left no operation behind: a real one still goes through.
	if _, err := h.hub.Command(ctx, openCmd("rd_a", "alice", "op-open", "c1", "v1")); err != nil {
		t.Fatalf("an open after the refusals = %v", err)
	}
}

// --- RM-020 ---

func TestTheRemoteChannelAnswersARefusalBeforeTheHandshake(t *testing.T) {
	h := newHubHarness(t, nil)
	priv := h.auth.add("rd_a", "alice")

	resp, err := http.Get(h.srv.URL + protocol.RemoteChallengePath)
	if err != nil || resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET challenge = (%v, %v)", resp, err)
	}
	resp.Body.Close()
	for _, id := range []string{"rd_nobody", "dk-a", ""} {
		resp, err := http.Post(h.srv.URL+protocol.RemoteChallengePath, "application/json",
			strings.NewReader(`{"device_id":"`+id+`"}`))
		if err != nil || resp.StatusCode != http.StatusNotFound {
			t.Errorf("challenge for %q = (%v, %v), want 404", id, resp.StatusCode, err)
		}
		resp.Body.Close()
	}

	connect := func(hd http.Header) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, h.srv.URL+protocol.RemoteConnectPath, nil)
		for k, v := range hd {
			req.Header[k] = v
		}
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp.StatusCode, body.Error
	}
	if status, code := connect(http.Header{}); status != http.StatusUnauthorized || code != "unauthorized" {
		t.Errorf("no credentials = %d %q", status, code)
	}
	// Signed by somebody else's key.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	if status, code := connect(h.headers("rd_a", other)); status != http.StatusUnauthorized || code != "unauthorized" {
		t.Errorf("another key = %d %q", status, code)
	}
	for err, want := range map[error]string{
		&identity.RemoteRefusal{Err: identity.ErrRemotePairingRevoked, Reason: "x"}:   "pairing_revoked",
		&identity.RemoteRefusal{Err: identity.ErrRemoteNotAllowed, Reason: "x"}:       "remote_not_allowed",
		&identity.RemoteRefusal{Err: identity.ErrRemoteDeviceKeyRevoked, Reason: "x"}: "device_key_revoked",
	} {
		h.auth.setRefusal("rd_a", err)
		if status, code := connect(h.headers("rd_a", priv)); status != http.StatusForbidden || code != want {
			t.Errorf("%v = %d %q, want 403 %s", err, status, code, want)
		}
	}
	h.auth.setRefusal("rd_a", nil)
	d := h.connect("rd_a", priv, true)
	if d.hello.DeviceID != "rd_a" || d.hello.PairingVersion != 3 || d.hello.Generation <= 0 || d.hello.ServerTime == "" {
		t.Fatalf("hello = %+v", d.hello)
	}
	if st := h.hub.State("rd_a"); !st.Online || st.Synced || st.Generation != d.hello.Generation {
		t.Fatalf("state after hello = %+v", st)
	}
}

// --- RM-030 ---

func TestASnapshotIsTakenOnlyFromTheCurrentGenerationInOrderAndWhole(t *testing.T) {
	h := newHubHarness(t, nil)
	d := h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	ids := func() []string {
		var out []string
		for _, c := range h.hub.State("rd_a").Connections {
			out = append(out, c.ID)
		}
		return out
	}

	// Another generation's snapshot is somebody else's news.
	d.send(protocol.RemoteMessage{T: protocol.RemoteSnapshot, Generation: d.hello.Generation + 1, Seq: 1,
		Connections: []protocol.RemoteConnection{conn("c1", "v1", "closed", "")}})
	d.sync()
	if h.hub.State("rd_a").Synced {
		t.Fatal("a snapshot for another generation was taken")
	}
	d.snapshot(2, conn("c1", "v1", "closed", ""), conn("c2", "v1", "closed", ""))
	if st := h.hub.State("rd_a"); !st.Synced || strings.Join(ids(), ",") != "c1,c2" {
		t.Fatalf("after seq 2: %+v", st)
	}
	// Out of order: a late seq 1 does not undo seq 2.
	d.snapshot(1, conn("c9", "v1", "closed", ""))
	if got := strings.Join(ids(), ","); got != "c1,c2" {
		t.Fatalf("a stale snapshot was taken: %s", got)
	}
	// Whole replacement: what is missing is gone.
	d.snapshot(3, conn("c2", "v1", "closed", ""), conn("c3", "v1", "closed", ""))
	if got := strings.Join(ids(), ","); got != "c2,c3" {
		t.Fatalf("after seq 3 = %s, want c2,c3", got)
	}
	// Invalid (two entries with one id): unsynced, and operations stop.
	d.snapshot(4, conn("c2", "v1", "closed", ""), conn("c2", "v1", "closed", ""))
	if st := h.hub.State("rd_a"); st.Synced || len(st.Connections) != 0 {
		t.Fatalf("after an invalid snapshot: %+v", st)
	}
	if _, err := h.hub.Command(context.Background(), openCmd("rd_a", "alice", "op-1", "c2", "v1")); !errors.Is(err, identity.ErrRemoteNotSynced) {
		t.Fatalf("a command to an unsynced device = %v", err)
	}
	// A message that says snapshot and is not one is invalid too.
	d.snapshot(5, conn("c2", "v1", "closed", ""))
	d.send(protocol.RemoteMessage{T: protocol.RemoteSnapshot, Generation: d.hello.Generation, Seq: 6})
	d.sync()
	raw := `{"t":"snapshot","generation":` + jsonNum(d.hello.Generation) + `,"seq":7,"connections":"nope"}`
	if err := d.ws.Write(context.Background(), websocket.MessageText, []byte(raw)); err != nil {
		t.Fatal(err)
	}
	d.sync()
	if h.hub.State("rd_a").Synced {
		t.Fatal("an unreadable snapshot left the device synced")
	}
	// An empty snapshot is valid and clears the list.
	d.snapshot(8)
	if st := h.hub.State("rd_a"); !st.Synced || len(st.Connections) != 0 {
		t.Fatalf("after an empty snapshot: %+v", st)
	}
}

func jsonNum(n int64) string { b, _ := json.Marshal(n); return string(b) }

// --- RM-040..RM-042 ---

func TestACommandIsSignedForTheDeviceAndItsResultSettlesTheOperation(t *testing.T) {
	h := newHubHarness(t, nil)
	d := h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	d.snapshot(1, conn("c1", "v1", "closed", ""), conn("c2", "v7", "running", "inst-2"))
	ctx := context.Background()

	before := time.Now()
	op, err := h.hub.Command(ctx, openCmd("rd_a", "alice", "op-1", "c1", "v1"))
	if err != nil || op.State != identity.RemoteOpPending {
		t.Fatalf("Command = (%+v, %v)", op, err)
	}
	cmd := d.next(protocol.RemoteCmd)
	if cmd.OpID != "op-1" || cmd.Action != "open" || cmd.DeviceID != "rd_a" || cmd.PairingVersion != 3 ||
		cmd.ConnectionID != "c1" || cmd.ConfigVersion != "v1" || cmd.InstanceID != "" {
		t.Fatalf("cmd = %+v", cmd)
	}
	exp, err := time.Parse(time.RFC3339, cmd.ExpiresAt)
	if err != nil || exp.Before(before.Add(28*time.Second)) || exp.After(time.Now().Add(31*time.Second)) {
		t.Errorf("expires_at = %q, want about 30 s from now", cmd.ExpiresAt)
	}
	if !protocol.VerifyCommand(h.server, hubAudience, cmd) {
		t.Fatal("the command does not verify with the server's public key")
	}
	d.send(protocol.RemoteMessage{T: protocol.RemoteResult, OpID: "op-1", OK: true,
		InstanceID: "inst-1", PublicURL: "https://web.tunnel.example.com"})
	got, ok := h.hub.Await(ctx, "rd_a", "op-1")
	if !ok || got.State != identity.RemoteOpDone || got.PublicURL != "https://web.tunnel.example.com" ||
		got.InstanceID != "inst-1" || got.FinishedAt.IsZero() {
		t.Fatalf("after the result: %+v", got)
	}

	// A close carries the running instance (RM-041); a refusal keeps the
	// device's code and text.
	closeCmd := identity.RemoteCommand{DeviceID: "rd_a", OwnerID: "alice", OperatorID: "alice", OpID: "op-2",
		Action: protocol.RemoteClose, ConnectionID: "c2", InstanceID: "inst-2"}
	if _, err := h.hub.Command(ctx, closeCmd); err != nil {
		t.Fatal(err)
	}
	cmd = d.next(protocol.RemoteCmd)
	if cmd.Action != "close" || cmd.InstanceID != "inst-2" || cmd.ConfigVersion != "v7" || !protocol.VerifyCommand(h.server, hubAudience, cmd) {
		t.Fatalf("close cmd = %+v", cmd)
	}
	d.send(protocol.RemoteMessage{T: protocol.RemoteResult, OpID: "op-2", Code: protocol.RemoteErrConnectionChanged,
		Message: "the connection changed"})
	got, _ = h.hub.Await(ctx, "rd_a", "op-2")
	if got.State != identity.RemoteOpFailed || got.Code != "connection_changed" || got.Message != "the connection changed" {
		t.Fatalf("a refused close = %+v", got)
	}
	// A second result for a settled operation changes nothing.
	d.send(protocol.RemoteMessage{T: protocol.RemoteResult, OpID: "op-2", OK: true})
	d.sync()
	if got, _ := h.hub.Op("rd_a", "op-2"); got.State != identity.RemoteOpFailed {
		t.Fatalf("a second result rewrote the operation: %+v", got)
	}
	if fin := h.finishedOps(); len(fin) != 2 || fin[0].OpID != "op-1" || fin[1].OpID != "op-2" ||
		fin[0].OperatorID != "alice" || fin[0].OwnerID != "alice" {
		t.Fatalf("OnFinish saw %+v", fin)
	}
}

func TestTheSameOpIDIsOneCommand(t *testing.T) {
	h := newHubHarness(t, nil)
	d := h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	d.snapshot(1, conn("c1", "v1", "closed", ""), conn("c2", "v1", "closed", ""))
	ctx := context.Background()

	first, err := h.hub.Command(ctx, openCmd("rd_a", "alice", "op-1", "c1", "v1"))
	if err != nil {
		t.Fatal(err)
	}
	d.next(protocol.RemoteCmd)
	again, err := h.hub.Command(ctx, openCmd("rd_a", "alice", "op-1", "c1", "v1"))
	if err != nil || again.OpID != first.OpID || !again.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("the second click = (%+v, %v)", again, err)
	}
	d.quiet()
	if _, err := h.hub.Command(ctx, openCmd("rd_a", "alice", "op-1", "c2", "v1")); !errors.Is(err, identity.ErrRemoteOpConflict) {
		t.Errorf("one op id for two connections = %v", err)
	}
}

func TestACommandIsCheckedAgainstTheSnapshotAndTheOwner(t *testing.T) {
	h := newHubHarness(t, func(o *RemoteHubOptions) { o.MaxPending = 2 })
	d := h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	ctx := context.Background()
	if _, err := h.hub.Command(ctx, openCmd("rd_a", "alice", "op-0", "c1", "v1")); !errors.Is(err, identity.ErrRemoteNotSynced) {
		t.Fatalf("before any snapshot = %v", err)
	}
	d.snapshot(1, conn("c1", "v1", "closed", ""), conn("c2", "v1", "running", "inst-2"), conn("c3", "v1", "closed", ""),
		conn("c4", "v1", "closed", ""))

	for name, c := range map[string]identity.RemoteCommand{
		"a stale version":       openCmd("rd_a", "alice", "op-1", "c1", "v0"),
		"an unknown connection": openCmd("rd_a", "alice", "op-1", "c9", "v1"),
		"another instance": {DeviceID: "rd_a", OwnerID: "alice", OpID: "op-1", Action: protocol.RemoteClose,
			ConnectionID: "c2", InstanceID: "inst-1"},
		"a closed connection": {DeviceID: "rd_a", OwnerID: "alice", OpID: "op-1", Action: protocol.RemoteClose,
			ConnectionID: "c1", InstanceID: "inst-1"},
	} {
		if _, err := h.hub.Command(ctx, c); !errors.Is(err, identity.ErrRemoteConnectionChanged) {
			t.Errorf("%s = %v, want connection_changed", name, err)
		}
	}
	// The device is alice's: nobody else's command reaches it (RM-061).
	if _, err := h.hub.Command(ctx, openCmd("rd_a", "bob", "op-1", "c1", "v1")); !errors.Is(err, identity.ErrRemoteOffline) {
		t.Errorf("bob's command to alice's device = %v", err)
	}
	if _, err := h.hub.Command(ctx, openCmd("rd_b", "alice", "op-1", "c1", "v1")); !errors.Is(err, identity.ErrRemoteOffline) {
		t.Errorf("a device not online = %v", err)
	}
	d.quiet()

	// RM-023: a bounded queue. The device answers nothing.
	for i, cid := range []string{"c1", "c3"} {
		if _, err := h.hub.Command(ctx, openCmd("rd_a", "alice", "op-q"+cid, cid, "v1")); err != nil {
			t.Fatalf("command %d: %v", i, err)
		}
	}
	if _, err := h.hub.Command(ctx, openCmd("rd_a", "alice", "op-q3", "c4", "v1")); !errors.Is(err, identity.ErrRemoteBusy) {
		t.Fatalf("a third pending command = %v, want busy", err)
	}
}

// --- RM-043 ---

func TestAnOperationWithoutAResultBecomesUnknown(t *testing.T) {
	h := newHubHarness(t, func(o *RemoteHubOptions) {
		o.CommandTTL, o.ResultGrace = 150*time.Millisecond, 50*time.Millisecond
	})
	priv := h.auth.add("rd_a", "alice")
	d := h.connect("rd_a", priv, true)
	d.snapshot(1, conn("c1", "v1", "closed", ""), conn("c2", "v1", "closed", ""))
	ctx := context.Background()

	// Expired with no answer: unknown -- and a late answer on the same
	// channel still settles it.
	if _, err := h.hub.Command(ctx, openCmd("rd_a", "alice", "op-1", "c1", "v1")); err != nil {
		t.Fatal(err)
	}
	d.next(protocol.RemoteCmd)
	got, _ := h.hub.Await(ctx, "rd_a", "op-1")
	if got.State != identity.RemoteOpUnknown || got.Code != identity.RemoteOpCodeTimeout {
		t.Fatalf("an expired command = %+v", got)
	}
	d.send(protocol.RemoteMessage{T: protocol.RemoteResult, OpID: "op-1", OK: true})
	d.sync()
	if got, _ := h.hub.Op("rd_a", "op-1"); got.State != identity.RemoteOpDone {
		t.Fatalf("a late result on the same channel = %+v", got)
	}

	// The channel goes before the answer: unknown, and an answer on the next
	// channel is not taken (RM-042).
	if _, err := h.hub.Command(ctx, openCmd("rd_a", "alice", "op-2", "c2", "v1")); err != nil {
		t.Fatal(err)
	}
	d.next(protocol.RemoteCmd)
	_ = d.ws.Close(websocket.StatusNormalClosure, "remote off")
	eventually(t, "op-2 unknown", func() bool {
		op, _ := h.hub.Op("rd_a", "op-2")
		return op != nil && op.State == identity.RemoteOpUnknown
	})
	if op, _ := h.hub.Op("rd_a", "op-2"); op.Code != identity.RemoteOpCodeDisconnected {
		t.Errorf("code = %q", op.Code)
	}
	if st := h.hub.State("rd_a"); st.Online || len(st.Connections) != 0 {
		t.Fatalf("after the device left: %+v", st)
	}
	next := h.connect("rd_a", priv, true)
	next.send(protocol.RemoteMessage{T: protocol.RemoteResult, OpID: "op-2", OK: true})
	next.sync()
	if op, _ := h.hub.Op("rd_a", "op-2"); op.State != identity.RemoteOpUnknown {
		t.Fatalf("a result on a newer channel settled the operation: %+v", op)
	}
}

func TestAnOperationIsRememberedForItsMemoryAndNoLonger(t *testing.T) {
	h := newHubHarness(t, func(o *RemoteHubOptions) { o.OpMemory = 200 * time.Millisecond })
	d := h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	d.snapshot(1, conn("c1", "v1", "closed", ""))
	if _, err := h.hub.Command(context.Background(), openCmd("rd_a", "alice", "op-1", "c1", "v1")); err != nil {
		t.Fatal(err)
	}
	d.next(protocol.RemoteCmd)
	d.send(protocol.RemoteMessage{T: protocol.RemoteResult, OpID: "op-1", OK: true})
	d.sync()
	if op, ok := h.hub.Op("rd_a", "op-1"); !ok || op.State != identity.RemoteOpDone {
		t.Fatalf("a settled op = (%+v, %v)", op, ok)
	}
	time.Sleep(300 * time.Millisecond)
	if _, ok := h.hub.Op("rd_a", "op-1"); ok {
		t.Fatal("an operation outlived its memory")
	}
	// A device that is gone and has nothing left to remember is swept.
	_ = d.ws.Close(websocket.StatusNormalClosure, "")
	eventually(t, "offline", func() bool { return !h.hub.State("rd_a").Online })
	h.hub.sweep(time.Now())
	h.hub.mu.Lock()
	_, kept := h.hub.devices["rd_a"]
	h.hub.mu.Unlock()
	if kept {
		t.Error("an offline device with no operations was kept")
	}
}

func TestAResultFromAnotherDeviceIsNotTaken(t *testing.T) {
	h := newHubHarness(t, nil)
	a := h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	b := h.connect("rd_b", h.auth.add("rd_b", "alice"), true)
	a.snapshot(1, conn("c1", "v1", "closed", ""))
	if _, err := h.hub.Command(context.Background(), openCmd("rd_a", "alice", "op-1", "c1", "v1")); err != nil {
		t.Fatal(err)
	}
	a.next(protocol.RemoteCmd)
	b.send(protocol.RemoteMessage{T: protocol.RemoteResult, OpID: "op-1", OK: true})
	b.sync()
	if op, _ := h.hub.Op("rd_a", "op-1"); op.State != identity.RemoteOpPending {
		t.Fatalf("device B settled device A's operation: %+v", op)
	}
}

// --- RM-021, RM-022 ---

func TestANewChannelReplacesTheOldWith4001(t *testing.T) {
	h := newHubHarness(t, nil)
	priv := h.auth.add("rd_a", "alice")
	first := h.connect("rd_a", priv, true)
	first.snapshot(1, conn("c1", "v1", "closed", ""))
	if _, err := h.hub.Command(context.Background(), openCmd("rd_a", "alice", "op-1", "c1", "v1")); err != nil {
		t.Fatal(err)
	}
	first.next(protocol.RemoteCmd)

	second := h.connect("rd_a", priv, true)
	if second.hello.Generation <= first.hello.Generation {
		t.Fatalf("generations %d then %d", first.hello.Generation, second.hello.Generation)
	}
	if code := first.closed(); code != protocol.RemoteCloseReplaced {
		t.Fatalf("the old channel closed with %d, want 4001", code)
	}
	if st := h.hub.State("rd_a"); !st.Online || st.Generation != second.hello.Generation || st.Synced {
		t.Fatalf("state after the replacement = %+v", st)
	}
	if op, _ := h.hub.Op("rd_a", "op-1"); op.State != identity.RemoteOpUnknown {
		t.Fatalf("the replaced channel's operation = %+v", op)
	}
}

func TestASilentChannelIsDropped(t *testing.T) {
	h := newHubHarness(t, func(o *RemoteHubOptions) {
		o.PingInterval, o.IdleTimeout = 40*time.Millisecond, 250*time.Millisecond
	})
	h.connect("rd_a", h.auth.add("rd_a", "alice"), false)
	eventually(t, "the device online", func() bool { return h.hub.State("rd_a").Online })
	start := time.Now()
	eventually(t, "the silent device dropped", func() bool { return !h.hub.State("rd_a").Online })
	if time.Since(start) < 150*time.Millisecond {
		t.Errorf("dropped after %s, before the idle timeout", time.Since(start))
	}
}

func TestAChannelThatAnswersPingsStays(t *testing.T) {
	h := newHubHarness(t, func(o *RemoteHubOptions) {
		o.PingInterval, o.IdleTimeout = 40*time.Millisecond, 250*time.Millisecond
	})
	h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	time.Sleep(600 * time.Millisecond)
	if !h.hub.State("rd_a").Online {
		t.Fatal("a device answering pings was dropped as idle")
	}
}

func TestAMessageOverTheLimitEndsTheChannel(t *testing.T) {
	h := newHubHarness(t, nil)
	d := h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	big := `{"t":"snapshot","pad":"` + strings.Repeat("x", protocol.RemoteMaxMessageBytes) + `"}`
	_ = d.ws.Write(context.Background(), websocket.MessageText, []byte(big))
	if code := d.closed(); code != websocket.StatusMessageTooBig {
		t.Fatalf("closed with %d, want %d", code, websocket.StatusMessageTooBig)
	}
}

// --- RM-002 ---

func TestRevokeTellsTheDeviceAndClosesWith4003(t *testing.T) {
	h := newHubHarness(t, nil)
	d := h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	d.snapshot(1, conn("c1", "v1", "closed", ""))
	if _, err := h.hub.Command(context.Background(), openCmd("rd_a", "alice", "op-1", "c1", "v1")); err != nil {
		t.Fatal(err)
	}
	d.next(protocol.RemoteCmd)

	h.hub.Revoke("rd_a", identity.RemoteReasonNotAllowed)
	if st := h.hub.State("rd_a"); st.Online {
		t.Fatal("the device is online after Revoke returned")
	}
	if m := d.next(protocol.RemoteRevoke); m.Reason != "not_allowed" {
		t.Fatalf("revoke reason = %q", m.Reason)
	}
	if code := d.closed(); code != protocol.RemoteCloseRevoked {
		t.Fatalf("closed with %d, want 4003", code)
	}
	if op, _ := h.hub.Op("rd_a", "op-1"); op.State != identity.RemoteOpUnknown {
		t.Fatalf("the revoked device's operation = %+v", op)
	}
	h.hub.Revoke("rd_nobody", "x") // not online here: nothing to do
}

func TestTheChannelReChecksThePairingOnEveryPing(t *testing.T) {
	h := newHubHarness(t, func(o *RemoteHubOptions) { o.PingInterval = 40 * time.Millisecond })
	d := h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	time.Sleep(150 * time.Millisecond)
	if !h.hub.State("rd_a").Online {
		t.Fatal("a valid pairing was dropped")
	}
	// A revocation this node's hook never saw -- made on another node.
	h.auth.setRefusal("rd_a", &identity.RemoteRefusal{Err: identity.ErrRemoteNotAllowed, Reason: identity.RemoteReasonSuspended})
	if m := d.next(protocol.RemoteRevoke); m.Reason != identity.RemoteReasonSuspended {
		t.Fatalf("reason = %q", m.Reason)
	}
	if code := d.closed(); code != protocol.RemoteCloseRevoked {
		t.Fatalf("closed with %d, want 4003", code)
	}
}

// RM-002, RM-003: an account that no longer holds remote:enable loses its
// channel but not its pairing. The channel is closed with 4004 and no revoke
// message, so the device keeps the pairing and comes back once it may.
func TestAMissingRemoteEnableClosesWith4004AndRevokesNothing(t *testing.T) {
	h := newHubHarness(t, func(o *RemoteHubOptions) { o.PingInterval = 40 * time.Millisecond })
	d := h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	h.auth.setRefusal("rd_a", &identity.RemoteRefusal{Err: identity.ErrRemoteNotAllowed,
		Reason: identity.RemoteReasonPermissionMissing, PairingKept: true})
	if code := d.closed(); code != protocol.RemoteCloseNotAllowed {
		t.Fatalf("closed with %d, want 4004", code)
	}
	for len(d.msgs) > 0 {
		if m := <-d.msgs; m.T == protocol.RemoteRevoke {
			t.Fatalf("the device was told to forget its pairing: %+v", m)
		}
	}
	if h.hub.State("rd_a").Online {
		t.Fatal("the device is online after its channel was refused")
	}
}

func TestAStoreFailureDoesNotDropTheDevice(t *testing.T) {
	h := newHubHarness(t, func(o *RemoteHubOptions) { o.PingInterval = 40 * time.Millisecond })
	h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	h.auth.setRefusal("rd_a", identity.ErrUnavailable)
	time.Sleep(200 * time.Millisecond)
	if !h.hub.State("rd_a").Online {
		t.Fatal("a store that could not answer dropped the device")
	}
}

// --- RM-080, RM-081 ---

func TestCreateUpdateAndDeleteNeedTheDevicesSwitchAndAreSigned(t *testing.T) {
	h := newHubHarness(t, nil)
	d := h.connect("rd_a", h.auth.add("rd_a", "alice"), true)
	ctx := context.Background()
	web := conn("c1", "v1", "closed", "")
	web.Name = "web"
	web.Settings = &protocol.RemoteSettings{Name: "web", ServiceHost: "127.0.0.1", ServicePort: 3000}
	shop := protocol.RemoteConnection{ID: "c2", Name: "shop", Scope: protocol.RemoteScopeLocal, Dir: "shop",
		Version: "v1", Target: "127.0.0.1:4000", State: protocol.RemoteStateClosed}
	settings := func(name string, port int) *protocol.RemoteSettings {
		return &protocol.RemoteSettings{Name: name, ServiceHost: "127.0.0.1", ServicePort: port, ServiceProtocol: "http"}
	}
	cmd := func(op, action, cid, version string, s *protocol.RemoteSettings) identity.RemoteCommand {
		return identity.RemoteCommand{DeviceID: "rd_a", OwnerID: "alice", OperatorID: "alice", OpID: op,
			Action: action, ConnectionID: cid, ConfigVersion: version, Settings: s}
	}

	// The owner has not turned the switch on: nothing is sent.
	d.snapshot(1, web, shop)
	if _, err := h.hub.Command(ctx, cmd("op-0", protocol.RemoteCreate, "", "", settings("api", 5000))); !errors.Is(err, identity.ErrRemoteManageDisabled) {
		t.Fatalf("a create with the switch off = %v", err)
	}
	if st := h.hub.State("rd_a"); st.ManageConnections {
		t.Fatal("State reports the switch on")
	}
	d.send(protocol.RemoteMessage{T: protocol.RemoteSnapshot, Generation: d.hello.Generation, Seq: 2,
		Connections: []protocol.RemoteConnection{web, shop}, ManageConnections: true})
	d.sync()
	if st := h.hub.State("rd_a"); !st.ManageConnections || st.Connections[0].Settings == nil {
		t.Fatalf("State after the switch = %+v", st)
	}

	for name, c := range map[string]struct {
		cmd  identity.RemoteCommand
		want error
	}{
		"a create of a listed name":     {cmd("op-1", protocol.RemoteCreate, "", "", settings("web", 1)), identity.ErrRemoteConnectionExists},
		"an update of a stale version":  {cmd("op-1", protocol.RemoteUpdate, "c1", "v0", settings("web", 1)), identity.ErrRemoteConnectionChanged},
		"a delete of an unknown id":     {cmd("op-1", protocol.RemoteDelete, "c9", "v1", nil), identity.ErrRemoteConnectionChanged},
		"an update of a local config's": {cmd("op-1", protocol.RemoteUpdate, "c2", "v1", settings("shop", 1)), identity.ErrRemoteNotEditable},
		"a delete of a local config's":  {cmd("op-1", protocol.RemoteDelete, "c2", "v1", nil), identity.ErrRemoteNotEditable},
	} {
		if _, err := h.hub.Command(ctx, c.cmd); !errors.Is(err, c.want) {
			t.Errorf("%s = %v, want %v", name, err, c.want)
		}
	}
	if _, err := h.hub.Command(ctx, cmd("op-1", protocol.RemoteCreate, "", "", nil)); err == nil {
		t.Error("a create without settings was sent")
	}
	d.quiet()

	// A create: no connection id, the settings signed with the rest.
	op, err := h.hub.Command(ctx, cmd("op-2", protocol.RemoteCreate, "", "", settings("api", 5000)))
	if err != nil || op.ConnectionName != "api" {
		t.Fatalf("create = (%+v, %v)", op, err)
	}
	got := d.next(protocol.RemoteCmd)
	if got.Action != "create" || got.ConnectionID != "" || got.ConfigVersion != "" || got.Settings == nil ||
		*got.Settings != *settings("api", 5000) || !protocol.VerifyCommand(h.server, hubAudience, got) {
		t.Fatalf("create cmd = %+v", got)
	}
	got.Settings.ServiceHost = "10.0.0.5"
	if protocol.VerifyCommand(h.server, hubAudience, got) {
		t.Fatal("a create whose settings were changed on the way still verifies")
	}

	// An update carries the version the console showed and the settings.
	if _, err := h.hub.Command(ctx, cmd("op-3", protocol.RemoteUpdate, "c1", "v1", settings("web", 3001))); err != nil {
		t.Fatal(err)
	}
	got = d.next(protocol.RemoteCmd)
	if got.Action != "update" || got.ConnectionID != "c1" || got.ConfigVersion != "v1" || got.Settings.ServicePort != 3001 ||
		!protocol.VerifyCommand(h.server, hubAudience, got) {
		t.Fatalf("update cmd = %+v", got)
	}

	// A delete carries no settings; the same op id again is the same delete.
	first, err := h.hub.Command(ctx, cmd("op-4", protocol.RemoteDelete, "c1", "v1", nil))
	if err != nil || first.ConnectionName != "web" {
		t.Fatalf("delete = (%+v, %v)", first, err)
	}
	got = d.next(protocol.RemoteCmd)
	if got.Action != "delete" || got.Settings != nil || got.ConfigVersion != "v1" || !protocol.VerifyCommand(h.server, hubAudience, got) {
		t.Fatalf("delete cmd = %+v", got)
	}
	if again, err := h.hub.Command(ctx, cmd("op-4", protocol.RemoteDelete, "c1", "v1", nil)); err != nil || again.OpID != "op-4" {
		t.Fatalf("the delete again = (%+v, %v)", again, err)
	}
	d.quiet()
	d.send(protocol.RemoteMessage{T: protocol.RemoteResult, OpID: "op-4", OK: true})
	if done, _ := h.hub.Await(ctx, "rd_a", "op-4"); done.State != identity.RemoteOpDone || done.Action != "delete" {
		t.Fatalf("after the result: %+v", done)
	}
}
