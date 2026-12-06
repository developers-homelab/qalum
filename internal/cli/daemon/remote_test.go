//go:build integration

package daemon

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/remote"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_test.go drives the daemon's Remote side against a fake server built
// from the shared contract (pkg/protocol): the challenge, the WebSocket with
// its hello, snapshots, signed commands and their results, revoke
// (DESIGN.qalum-remote.md §4-§7).

// fakeRemote is as much of a Qalum server as a device's Remote channel
// sees.
type fakeRemote struct {
	t        *testing.T
	srv      *httptest.Server
	priv     ed25519.PrivateKey // the server's command key
	pub      ed25519.PublicKey
	deviceID string
	version  int
	audience string

	mu        sync.Mutex
	devicePub ed25519.PublicKey
	nonces    map[string]bool
	conn      *websocket.Conn
	gen       int64
	refuse    string // when set, the handshake is refused with this error
	// gone makes the challenge answer 404 as the server does for a pairing
	// that is no longer active (RM-020).
	gone     bool
	snaps    []protocol.RemoteMessage
	results  map[string]protocol.RemoteMessage
	closes   []websocket.StatusCode
	accepted atomic.Int32
}

func newFakeRemote(t *testing.T) *fakeRemote {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeRemote{t: t, priv: priv, pub: pub, deviceID: "rd_test", version: 1,
		nonces: map[string]bool{}, results: map[string]protocol.RemoteMessage{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+protocol.RemoteChallengePath, f.handleChallenge)
	mux.HandleFunc("GET "+protocol.RemoteConnectPath, f.handleConnect)
	f.srv = httptest.NewServer(mux)
	f.audience = protocol.Audience(f.srv.URL)
	t.Cleanup(func() {
		f.drop()
		f.srv.Close()
	})
	return f
}

func fakeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeRemote) handleChallenge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	gone := f.gone
	f.mu.Unlock()
	if req.DeviceID != f.deviceID || gone {
		fakeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	n := make([]byte, protocol.ChallengeBytes)
	_, _ = rand.Read(n)
	nonce := protocol.EncodeKey(n)
	f.mu.Lock()
	f.nonces[nonce] = true
	f.mu.Unlock()
	fakeJSON(w, http.StatusOK, map[string]any{"nonce": nonce, "expires_in": 60})
}

func (f *fakeRemote) handleConnect(w http.ResponseWriter, r *http.Request) {
	dev := r.Header.Get(protocol.HeaderRemoteDevice)
	nonce := r.Header.Get(protocol.HeaderChallenge)
	f.mu.Lock()
	fresh := f.nonces[nonce]
	delete(f.nonces, nonce)
	refuse, devicePub := f.refuse, f.devicePub
	f.mu.Unlock()
	if refuse != "" {
		fakeJSON(w, http.StatusForbidden, map[string]string{"error": refuse, "message": "refused by the test"})
		return
	}
	raw, _ := protocol.DecodeKey(nonce)
	if !fresh || dev != f.deviceID ||
		!protocol.VerifyRemoteChallenge(devicePub, f.audience, dev, raw, r.Header.Get(protocol.HeaderSignature)) {
		fakeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(protocol.RemoteMaxMessageBytes)
	f.mu.Lock()
	f.gen++
	gen := f.gen
	f.conn = conn
	f.mu.Unlock()
	f.accepted.Add(1)
	hello, _ := json.Marshal(protocol.RemoteMessage{T: protocol.RemoteHello, DeviceID: f.deviceID,
		PairingVersion: f.version, Generation: gen, ServerTime: time.Now().UTC().Format(time.RFC3339)})
	_ = conn.Write(context.Background(), websocket.MessageText, hello)
	for {
		_, b, err := conn.Read(context.Background())
		if err != nil {
			f.mu.Lock()
			f.closes = append(f.closes, websocket.CloseStatus(err))
			if f.conn == conn {
				f.conn = nil
			}
			f.mu.Unlock()
			return
		}
		var m protocol.RemoteMessage
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		f.mu.Lock()
		switch m.T {
		case protocol.RemoteSnapshot:
			f.snaps = append(f.snaps, m)
		case protocol.RemoteResult:
			f.results[m.OpID] = m
		}
		f.mu.Unlock()
	}
}

// drop ends the current connection as a lost path would.
func (f *fakeRemote) drop() {
	f.mu.Lock()
	c := f.conn
	f.conn = nil
	f.mu.Unlock()
	if c != nil {
		_ = c.CloseNow()
	}
}

// closeWith ends the current connection with a close code, as the server does.
func (f *fakeRemote) closeWith(code websocket.StatusCode, reason string) {
	f.mu.Lock()
	c := f.conn
	f.mu.Unlock()
	if c != nil {
		_ = c.Close(code, reason)
	}
}

func (f *fakeRemote) setRefuse(code string) {
	f.mu.Lock()
	f.refuse = code
	f.mu.Unlock()
}

func (f *fakeRemote) closeStatuses() []websocket.StatusCode {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]websocket.StatusCode(nil), f.closes...)
}

// send writes m on the current connection, waiting for one to exist.
func (f *fakeRemote) send(t *testing.T, m protocol.RemoteMessage) {
	t.Helper()
	b, _ := json.Marshal(m)
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		c := f.conn
		f.mu.Unlock()
		if c != nil {
			if err := c.Write(context.Background(), websocket.MessageText, b); err != nil {
				t.Fatalf("send %s: %v", m.T, err)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no Remote connection to send %s on", m.T)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// command is a command the server would send: signed, for this device, 30
// seconds to live.
func (f *fakeRemote) command(action, connID, version, instance string) protocol.RemoteMessage {
	m := protocol.RemoteMessage{T: protocol.RemoteCmd, OpID: "op-" + randSuffix(f.t),
		Action: action, DeviceID: f.deviceID, PairingVersion: f.version,
		ConnectionID: connID, ConfigVersion: version, InstanceID: instance,
		ExpiresAt: time.Now().Add(protocol.RemoteCommandTTL).UTC().Format(time.RFC3339)}
	protocol.SignCommand(f.priv, f.audience, &m)
	return m
}

// do sends m and waits for its result.
func (f *fakeRemote) do(t *testing.T, m protocol.RemoteMessage) protocol.RemoteMessage {
	t.Helper()
	f.mu.Lock()
	delete(f.results, m.OpID)
	f.mu.Unlock()
	f.send(t, m)
	deadline := time.Now().Add(10 * time.Second)
	for {
		f.mu.Lock()
		r, ok := f.results[m.OpID]
		f.mu.Unlock()
		if ok {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("no result for %s %s", m.Action, m.OpID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// lastSnapshot is the newest snapshot received.
func (f *fakeRemote) lastSnapshot() (protocol.RemoteMessage, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.snaps) == 0 {
		return protocol.RemoteMessage{}, false
	}
	return f.snaps[len(f.snaps)-1], true
}

// waitSnapshot waits for the newest snapshot to satisfy ok.
func (f *fakeRemote) waitSnapshot(t *testing.T, what string, ok func(protocol.RemoteMessage) bool) protocol.RemoteMessage {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		if s, have := f.lastSnapshot(); have && ok(s) {
			return s
		}
		if time.Now().After(deadline) {
			s, _ := f.lastSnapshot()
			t.Fatalf("no snapshot where %s; the last was %+v", what, s)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func entry(s protocol.RemoteMessage, name string) (protocol.RemoteConnection, bool) {
	for _, c := range s.Connections {
		if c.Name == name {
			return c, true
		}
	}
	return protocol.RemoteConnection{}, false
}

// remoteFixture is a device paired with a fake server, with one saved
// connection (web) approved, and a daemon with Remote on for the server.
type remoteFixture struct {
	f    *fakeRemote
	d    *Daemon
	sock string
	c    *Client
	port int
	web  operable
}

// operable is one connection the server's Remote may operate, as a test
// addresses it: its id, its version now, and what its target resolves to.
type operable struct {
	ID        string
	Version   string
	Addresses []string
}

// remoteHome is the config home of a paired device: server work at the fake,
// an approved device key, the pairing, and web saved and approved.
func remoteHome(t *testing.T, f *fakeRemote) (port int) {
	t.Helper()
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	port = ln.Addr().(*net.TCPAddr).Port
	st := config.DefaultState()
	if err := st.AddServer(config.ServerEntry{Name: "work", Host: f.srv.URL}); err != nil {
		t.Fatal(err)
	}
	st.CurrentServer = "work"
	st.Connections["web"] = config.ConnectionEntry{Name: "web", App: "web",
		ServicePort: port, ServiceProtocol: "http"}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	approvedKey(t, devicekey.NewStore(credential.KeyDir()), "work", "k1")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.devicePub = pub
	f.mu.Unlock()
	if err := remote.SavePairing(credential.KeyDir(), f.srv.URL, &remote.Pairing{
		DeviceID: f.deviceID, PairingVersion: f.version, Server: f.srv.URL, DeviceKeyID: "k1",
		PrivateKey: protocol.EncodeKey(priv), ServerPublicKey: protocol.EncodeKey(f.pub),
	}); err != nil {
		t.Fatal(err)
	}
	return port
}

// operableAs is the connection id names, as work's Remote may operate it now.
func operableAs(t *testing.T, id string) operable {
	t.Helper()
	f, err := remote.Load()
	if err != nil {
		t.Fatal(err)
	}
	o, ok := f.OperableByID("work", id)
	if !ok {
		t.Fatalf("%s is not operable by work", id)
	}
	ips, err := remote.Resolve(context.Background(), remote.TargetHost(o.Connection))
	if err != nil {
		t.Fatal(err)
	}
	return operable{ID: o.ID, Version: o.Version(), Addresses: remote.Strings(ips)}
}

// global is the user config's connection name: operable with nothing
// allowed (RM-050).
func global(t *testing.T, name string) operable {
	t.Helper()
	return operableAs(t, remote.GlobalID(name))
}

// allowLocal allows the local config connection name at dir the way `remote
// allow` does: its target as it is now, for every server.
func allowLocal(t *testing.T, name, dir string) operable {
	t.Helper()
	r, err := remote.ResolveConnection(name, protocol.RemoteScopeLocal, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	host := remote.TargetHost(r.Connection)
	ips, err := remote.Resolve(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	a := remote.Approval{ID: remote.NewID(), Name: name, Scope: protocol.RemoteScopeLocal, Dir: dir,
		Host: host, Addresses: remote.Strings(ips), Port: r.Connection.ServicePort,
		ApprovedAt: time.Now().UTC().Format(time.RFC3339)}
	f, err := remote.Load()
	if err != nil {
		t.Fatal(err)
	}
	if i := f.Find(name, dir); i >= 0 {
		a.ID = f.Approvals[i].ID
		f.Approvals[i] = a
	} else {
		f.Approvals = append(f.Approvals, a)
	}
	if err := remote.Save(f); err != nil {
		t.Fatal(err)
	}
	return operableAs(t, a.ID)
}

// localConfig writes a local config at a new root with one connection.
func localConfig(t *testing.T, c config.ConnectionEntry) string {
	t.Helper()
	root := t.TempDir()
	if _, err := config.InitLocal(root, config.LocalInit{Connection: &c}); err != nil {
		t.Fatal(err)
	}
	return root
}

// remoteConfig is a daemon config with Remote's timings shortened.
func remoteConfig(cfg Config) Config {
	if cfg.Dial == nil {
		cfg.Dial = dialConnects("web", "web.tunnel.example.com")
	}
	if cfg.RemotePoll == 0 {
		cfg.RemotePoll = 50 * time.Millisecond
	}
	if cfg.RemoteBackoff == nil {
		cfg.RemoteBackoff = func(int) time.Duration { return 20 * time.Millisecond }
	}
	return cfg
}

func newRemoteFixture(t *testing.T, cfg Config) *remoteFixture {
	t.Helper()
	f := newFakeRemote(t)
	port := remoteHome(t, f)
	web := global(t, "web")
	d, sock := startDaemon(t, remoteConfig(cfg))
	c := dialTest(t, sock)
	if _, err := c.SetRemote(testCtx(t), "work", true); err != nil {
		t.Fatalf("turn Remote on: %v", err)
	}
	x := &remoteFixture{f: f, d: d, sock: sock, c: c, port: port, web: web}
	f.waitSnapshot(t, "web is listed", func(s protocol.RemoteMessage) bool { _, ok := entry(s, "web"); return ok })
	return x
}

func (x *remoteFixture) open(t *testing.T) protocol.RemoteMessage {
	t.Helper()
	res := x.f.do(t, x.f.command(protocol.RemoteOpen, x.web.ID, x.web.Version, ""))
	if !res.OK || res.InstanceID == "" {
		t.Fatalf("open = %+v, want ok with an instance", res)
	}
	return res
}

func tunnelNamed(t *testing.T, c *Client, name string) (TunnelInfo, bool) {
	t.Helper()
	for _, r := range tunnels(t, c) {
		if r.Name == name {
			return r, true
		}
	}
	return TunnelInfo{}, false
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// openLocal opens a tunnel from this machine, as `connect -d` would.
func openLocal(t *testing.T, x *remoteFixture, name string) TunnelInfo {
	t.Helper()
	return mustOpen(t, x.c, stored(&TunnelSpec{Name: name, Server: "work", App: name,
		ServicePort: x.port, ServiceProtocol: "http", Detach: true}))
}

// --- snapshots (RM-030, RM-031) -------------------------------------------------

func TestRemoteReportsASnapshotOnConnectAndAgainOnEveryChange(t *testing.T) {
	x := newRemoteFixture(t, Config{})
	first, _ := x.f.lastSnapshot()
	web, _ := entry(first, "web")
	if web.ID != x.web.ID || web.Version != x.web.Version || web.State != protocol.RemoteStateClosed ||
		web.Scope != protocol.RemoteScopeGlobal || web.Prefix != "web" || web.Origin != "" {
		t.Fatalf("web = %+v", web)
	}
	if first.Generation != 1 || first.Seq < 1 {
		t.Fatalf("snapshot generation %d seq %d, want the hello's generation and a sequence", first.Generation, first.Seq)
	}

	// A connection added to the user config is a change, and listed with
	// nothing allowed (RM-050).
	st, _ := config.Load()
	st.Connections["api"] = config.ConnectionEntry{Name: "api", App: "api", ServicePort: x.port}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	two := x.f.waitSnapshot(t, "api is listed", func(s protocol.RemoteMessage) bool { _, ok := entry(s, "api"); return ok })
	if two.Seq <= first.Seq || len(two.Connections) != 2 {
		t.Fatalf("second snapshot seq %d (first %d), %d entries", two.Seq, first.Seq, len(two.Connections))
	}

	// So is a config file edited by hand (RM-030): web's port moved, and the
	// list says so -- same id, the new target, a new version -- with nothing
	// to approve again.
	st, _ = config.Load()
	w := st.Connections["web"]
	w.ServicePort = x.port + 1
	st.Connections["web"] = w
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	moved := net.JoinHostPort("127.0.0.1", strconv.Itoa(x.port+1))
	three := x.f.waitSnapshot(t, "web moved", func(s protocol.RemoteMessage) bool { c, _ := entry(s, "web"); return c.Target == moved })
	if c, _ := entry(three, "web"); c.ID != x.web.ID || c.Version == x.web.Version || len(three.Connections) != 2 || three.Seq <= two.Seq {
		t.Fatalf("third snapshot = %+v", three)
	}

	// A rename is a removal and an addition; a removal leaves the list.
	st, _ = config.Load()
	st.Connections["site"] = st.Connections["web"]
	delete(st.Connections, "web")
	delete(st.Connections, "api")
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	four := x.f.waitSnapshot(t, "web is now site", func(s protocol.RemoteMessage) bool {
		_, web := entry(s, "web")
		_, site := entry(s, "site")
		return !web && site && len(s.Connections) == 1
	})
	if c, _ := entry(four, "site"); c.ID != remote.GlobalID("site") {
		t.Fatalf("site = %+v", c)
	}
	st, _ = config.Load()
	st.Connections["api"] = config.ConnectionEntry{Name: "api", App: "api", ServicePort: x.port}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	x.f.waitSnapshot(t, "api is back", func(s protocol.RemoteMessage) bool { _, ok := entry(s, "api"); return ok })

	// And a tunnel opened on this machine shows as running, from here.
	openLocal(t, x, "api")
	x.f.waitSnapshot(t, "api runs locally", func(s protocol.RemoteMessage) bool {
		c, _ := entry(s, "api")
		return c.State == protocol.RemoteStateRunning && c.Origin == protocol.RemoteOriginLocal && c.InstanceID != ""
	})
}

func TestEverySnapshotIsOneTheServerTakesWhole(t *testing.T) {
	x := newRemoteFixture(t, Config{})
	x.open(t)
	s := x.f.waitSnapshot(t, "web runs", func(s protocol.RemoteMessage) bool {
		c, _ := entry(s, "web")
		return c.State == protocol.RemoteStateRunning
	})
	if err := protocol.ValidateRemoteSnapshot(s.Connections); err != nil {
		t.Fatalf("the device sent a snapshot the server refuses: %v", err)
	}
	c, _ := entry(s, "web")
	if c.Origin != protocol.RemoteOriginRemote || c.PublicURL != "https://web.tunnel.example.com" {
		t.Fatalf("web = %+v", c)
	}
}

// --- commands (RM-040..RM-042) ---------------------------------------------------

func TestARemoteOpenAndCloseReportTheirResults(t *testing.T) {
	x := newRemoteFixture(t, Config{})
	res := x.open(t)
	if res.PublicURL != "https://web.tunnel.example.com" {
		t.Fatalf("open public_url = %q", res.PublicURL)
	}
	row, ok := tunnelNamed(t, x.c, "web")
	if !ok || row.Origin != OriginRemote || row.InstanceID != res.InstanceID || !row.Detached || row.Credential != CredentialDeviceKey {
		t.Fatalf("ps row = %+v, want web remote-opened with the instance the result named", row)
	}
	// RM-055: the tunnel connects only to what web's target resolved to when
	// it was opened.
	x.d.mu.Lock()
	run := x.d.tunnels["web"]
	x.d.mu.Unlock()
	if got := run.upstream(run.spec.ServiceHost, run.spec.ServicePort).Addresses; strings.Join(got, ",") != strings.Join(x.web.Addresses, ",") || len(got) == 0 {
		t.Fatalf("the remotely opened tunnel is pinned to %v, want %v", got, x.web.Addresses)
	}
	again := x.f.do(t, x.f.command(protocol.RemoteOpen, x.web.ID, x.web.Version, ""))
	if again.OK || again.Code != protocol.RemoteErrAlreadyRunning || again.InstanceID != res.InstanceID {
		t.Fatalf("second open = %+v, want already_running with the instance", again)
	}
	closed := x.f.do(t, x.f.command(protocol.RemoteClose, x.web.ID, x.web.Version, res.InstanceID))
	if !closed.OK || closed.InstanceID != res.InstanceID {
		t.Fatalf("close = %+v", closed)
	}
	if _, ok := tunnelNamed(t, x.c, "web"); ok {
		t.Fatal("web is still open after the close")
	}
}

func TestARemoteCloseOfALocallyOpenedTunnelNamesItsRun(t *testing.T) {
	// RM-062: the owner may close a tunnel opened here, after confirming; the
	// close is bound to the run they saw.
	x := newRemoteFixture(t, Config{})
	local := openLocal(t, x, "web")
	if local.Origin != OriginLocal || local.InstanceID == "" {
		t.Fatalf("local row = %+v", local)
	}
	stale := x.f.do(t, x.f.command(protocol.RemoteClose, x.web.ID, x.web.Version, "ti_0000000000000000"))
	if stale.OK || stale.Code != protocol.RemoteErrInstanceMismatch {
		t.Fatalf("close of another run = %+v, want instance_mismatch", stale)
	}
	if _, ok := tunnelNamed(t, x.c, "web"); !ok {
		t.Fatal("a refused close closed the tunnel")
	}
	ok := x.f.do(t, x.f.command(protocol.RemoteClose, x.web.ID, x.web.Version, local.InstanceID))
	if !ok.OK {
		t.Fatalf("close = %+v", ok)
	}
	// The run it closed is gone; a close for it again is a mismatch, even if
	// the name is opened anew.
	reopened := openLocal(t, x, "web")
	if reopened.InstanceID == local.InstanceID {
		t.Fatal("a reopened tunnel kept its old instance id")
	}
	late := x.f.do(t, x.f.command(protocol.RemoteClose, x.web.ID, x.web.Version, local.InstanceID))
	if late.OK || late.Code != protocol.RemoteErrInstanceMismatch {
		t.Fatalf("a late close = %+v, want instance_mismatch", late)
	}
	if _, ok := tunnelNamed(t, x.c, "web"); !ok {
		t.Fatal("a late close closed the new run")
	}
}

func TestEveryRefusalRM041Names(t *testing.T) {
	x := newRemoteFixture(t, Config{})
	f := x.f
	otherPub, otherKey, _ := ed25519.GenerateKey(rand.Reader)
	_ = otherPub

	sign := func(m protocol.RemoteMessage) protocol.RemoteMessage {
		protocol.SignCommand(f.priv, f.audience, &m)
		return m
	}
	cases := []struct {
		name string
		cmd  func() protocol.RemoteMessage
		code string
	}{
		{"bad signature", func() protocol.RemoteMessage {
			m := f.command(protocol.RemoteOpen, x.web.ID, x.web.Version, "")
			protocol.SignCommand(otherKey, f.audience, &m)
			return m
		}, protocol.RemoteErrBadSignature},
		{"signed for another server", func() protocol.RemoteMessage {
			m := f.command(protocol.RemoteOpen, x.web.ID, x.web.Version, "")
			protocol.SignCommand(f.priv, "other.example.test", &m)
			return m
		}, protocol.RemoteErrBadSignature},
		{"changed after signing", func() protocol.RemoteMessage {
			m := f.command(protocol.RemoteClose, x.web.ID, x.web.Version, "")
			m.Action = protocol.RemoteOpen
			return m
		}, protocol.RemoteErrBadSignature},
		{"wrong device", func() protocol.RemoteMessage {
			m := f.command(protocol.RemoteOpen, x.web.ID, x.web.Version, "")
			m.DeviceID = "rd_other"
			return sign(m)
		}, protocol.RemoteErrWrongDevice},
		{"old pairing version", func() protocol.RemoteMessage {
			m := f.command(protocol.RemoteOpen, x.web.ID, x.web.Version, "")
			m.PairingVersion = f.version + 1
			return sign(m)
		}, protocol.RemoteErrWrongDevice},
		{"expired", func() protocol.RemoteMessage {
			m := f.command(protocol.RemoteOpen, x.web.ID, x.web.Version, "")
			m.ExpiresAt = time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339)
			return sign(m)
		}, protocol.RemoteErrExpired},
		{"valid for longer than it is remembered", func() protocol.RemoteMessage {
			m := f.command(protocol.RemoteOpen, x.web.ID, x.web.Version, "")
			m.ExpiresAt = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			return sign(m)
		}, protocol.RemoteErrExpired},
		{"unknown connection", func() protocol.RemoteMessage {
			return f.command(protocol.RemoteOpen, "rc_nope", x.web.Version, "")
		}, protocol.RemoteErrNotAllowed},
		{"changed version", func() protocol.RemoteMessage {
			return f.command(protocol.RemoteOpen, x.web.ID, "0123456789abcdef0123456789abcdef", "")
		}, protocol.RemoteErrConnectionChanged},
		{"instance mismatch", func() protocol.RemoteMessage {
			return f.command(protocol.RemoteClose, x.web.ID, x.web.Version, "ti_wrong")
		}, protocol.RemoteErrInstanceMismatch},
		// RM-080: nothing a server sends may change this machine's servers.
		{"an action on servers", func() protocol.RemoteMessage {
			return f.command("use_server", x.web.ID, x.web.Version, "")
		}, protocol.RemoteErrFailed},
		{"an action removing a server", func() protocol.RemoteMessage {
			return f.command("delete_server", x.web.ID, x.web.Version, "")
		}, protocol.RemoteErrFailed},
	}
	for _, tc := range cases {
		res := f.do(t, tc.cmd())
		if res.OK || res.Code != tc.code {
			t.Errorf("%s: result %+v, want refused with %s", tc.name, res, tc.code)
		}
	}
	if _, ok := tunnelNamed(t, x.c, "web"); ok {
		t.Fatal("a refused command opened web")
	}
}

func TestTheSameOperationRunsOnce(t *testing.T) {
	x := newRemoteFixture(t, Config{})
	m := x.f.command(protocol.RemoteOpen, x.web.ID, x.web.Version, "")
	if first := x.f.do(t, m); !first.OK {
		t.Fatalf("first = %+v", first)
	}
	if _, err := x.c.CloseTunnel(testCtx(t), "web"); err != nil {
		t.Fatal(err)
	}
	// Replayed after the tunnel closed: the signature is still good, the
	// expiry not passed, and it must still not run again.
	second := x.f.do(t, m)
	if second.OK || second.Code != protocol.RemoteErrDuplicate {
		t.Fatalf("replay = %+v, want duplicate", second)
	}
	if _, ok := tunnelNamed(t, x.c, "web"); ok {
		t.Fatal("the replay opened web")
	}
}

func TestAChangedVersionResendsTheSnapshot(t *testing.T) {
	x := newRemoteFixture(t, Config{})
	before, _ := x.f.lastSnapshot()
	res := x.f.do(t, x.f.command(protocol.RemoteOpen, x.web.ID, "0123456789abcdef0123456789abcdef", ""))
	if res.Code != protocol.RemoteErrConnectionChanged {
		t.Fatalf("result = %+v", res)
	}
	x.f.waitSnapshot(t, "a fresh snapshot follows", func(s protocol.RemoteMessage) bool { return s.Seq > before.Seq })
}

func TestARemoteOpenChecksTheTargetAsItResolvesNow(t *testing.T) {
	// RM-052, RM-055: none of the name's addresses now may be a special
	// destination, and the tunnel is pinned to what it resolved to when it
	// opened. A new address is not a refusal: nothing was approved to differ
	// from.
	x := newRemoteFixture(t, Config{})
	answer := []net.IP{net.ParseIP("127.0.0.1")}
	var mu sync.Mutex
	old := remote.LookupIP
	t.Cleanup(func() { remote.LookupIP = old })
	remote.LookupIP = func(_ context.Context, host string) ([]net.IP, error) {
		mu.Lock()
		defer mu.Unlock()
		if host != "svc.test" {
			return nil, errors.New("no such host")
		}
		return answer, nil
	}
	st, _ := config.Load()
	st.Connections["svc"] = config.ConnectionEntry{Name: "svc", App: "svc",
		ServiceHost: "svc.test", ServicePort: x.port}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	x.f.waitSnapshot(t, "svc is listed", func(s protocol.RemoteMessage) bool { _, ok := entry(s, "svc"); return ok })
	svc := global(t, "svc")

	set := func(ips ...string) {
		mu.Lock()
		defer mu.Unlock()
		answer = nil
		for _, s := range ips {
			answer = append(answer, net.ParseIP(s))
		}
	}
	set("169.254.169.254")
	if res := x.f.do(t, x.f.command(protocol.RemoteOpen, svc.ID, svc.Version, "")); res.Code != protocol.RemoteErrForbiddenTarget {
		t.Fatalf("a name at the metadata address = %+v, want forbidden_target", res)
	}
	if _, ok := tunnelNamed(t, x.c, "svc"); ok {
		t.Fatal("a refused open left a tunnel")
	}
	set("127.0.0.1", "10.0.0.9")
	res := x.f.do(t, x.f.command(protocol.RemoteOpen, svc.ID, svc.Version, ""))
	if res.Code == protocol.RemoteErrTargetChanged || res.Code == protocol.RemoteErrForbiddenTarget {
		t.Fatalf("a name with a new address = %+v, refused as a target", res)
	}
	if res.OK {
		x.d.mu.Lock()
		run := x.d.tunnels["svc"]
		x.d.mu.Unlock()
		if got := strings.Join(run.spec.Addresses, ","); got != "10.0.0.9,127.0.0.1" {
			t.Fatalf("the tunnel is pinned to %s, want what svc.test resolved to when it opened", got)
		}
	}
}

// closedPort is a port on this machine's loopback that nothing listens on.
func closedPort(t *testing.T) (port int, addr string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr = ln.Addr().String()
	port = ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, addr
}

func TestARemoteOpenOfALocalConfigTargetNothingListensOnIsRefusedWithItsOwnCode(t *testing.T) {
	// What `connect` checks before it opens a local config's connection, a
	// remote open checks too -- and says with a code of its own, which the
	// console puts in the owner's language rather than showing this
	// machine's English sentence.
	x := newRemoteFixture(t, Config{})
	port, closed := closedPort(t)
	root := t.TempDir()
	path := filepath.Join(root, ".qalum", "config")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"connections":{"down":{"app":"down","servicePort":%d,"serviceProtocol":"http"}}}`, port)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	down := allowLocal(t, "down", root)
	x.f.waitSnapshot(t, "down is listed", func(s protocol.RemoteMessage) bool { _, ok := entry(s, "down"); return ok })

	res := x.f.do(t, x.f.command(protocol.RemoteOpen, down.ID, down.Version, ""))
	if res.OK || res.Code != protocol.RemoteErrLocalPortNotListening || !strings.Contains(res.Message, closed) {
		t.Fatalf("open of %s = %+v, want local_port_not_listening naming the address", closed, res)
	}
	if _, ok := tunnelNamed(t, x.c, "down"); ok {
		t.Fatal("a refused open left a tunnel")
	}
}

func TestARemoteOpenOfAUserConfigTargetNothingListensOnOpens(t *testing.T) {
	// A connection of the user config opens whether or not its service is up
	// yet, from the console as from `connect`: it was refused as
	// local_port_not_listening, so a service started later could never be
	// reached through a tunnel opened before it.
	x := newRemoteFixture(t, Config{Dial: dialConnects("down", "down.tunnel.example.com")})
	port, _ := closedPort(t)
	st, _ := config.Load()
	st.Connections["down"] = config.ConnectionEntry{Name: "down", App: "down", ServicePort: port, ServiceProtocol: "http"}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	down := global(t, "down")
	x.f.waitSnapshot(t, "down is listed", func(s protocol.RemoteMessage) bool { _, ok := entry(s, "down"); return ok })

	res := x.f.do(t, x.f.command(protocol.RemoteOpen, down.ID, down.Version, ""))
	if !res.OK || res.Code != "" || res.PublicURL == "" {
		t.Fatalf("open of a user config connection with nothing listening = %+v, want it opened", res)
	}
	if _, ok := tunnelNamed(t, x.c, "down"); !ok {
		t.Fatal("the open reported success but left no tunnel")
	}
}

func TestACommandWithRemoteOffIsRefused(t *testing.T) {
	// The channel closes when Remote goes off, so a command cannot normally
	// arrive then; one already in flight on a link that is no longer the
	// server's is refused all the same.
	x := newRemoteFixture(t, Config{})
	p, err := remote.LoadPairing(credential.KeyDir(), x.f.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	gone := newRemoteLink(x.d.remote, "work") // never registered: not the server's link
	s := &remoteSession{l: gone, pairing: p, serverKey: x.f.pub, audience: x.f.audience}
	res := s.execute(x.f.command(protocol.RemoteOpen, x.web.ID, x.web.Version, ""), time.Now())
	if res.OK || res.Code != protocol.RemoteErrRemoteOff {
		t.Fatalf("result = %+v, want remote_off", res)
	}
}

// --- lease, off, revoke (RM-044, RM-053, RM-002) -----------------------------------

func TestRemoteTunnelsCloseWhenTheChannelStaysDownAndLocalOnesDoNot(t *testing.T) {
	x := newRemoteFixture(t, Config{RemoteLease: 400 * time.Millisecond})
	x.open(t)
	openLocal(t, x, "local")

	// Down, and staying down: every reconnect is refused.
	x.f.setRefuse("unauthorized")
	x.f.drop()
	time.Sleep(100 * time.Millisecond)
	if _, ok := tunnelNamed(t, x.c, "web"); !ok {
		t.Fatal("the remote tunnel closed before its lease ran out")
	}
	waitFor(t, "the remote tunnel closes", func() bool { _, ok := tunnelNamed(t, x.c, "web"); return !ok })
	if _, ok := tunnelNamed(t, x.c, "local"); !ok {
		t.Fatal("the lease closed a tunnel opened on this machine")
	}
	st := x.c.mustRemote(t, "work")
	if !st.Enabled || st.State != RemoteStateRetrying || !strings.Contains(st.LastError, "unauthorized") {
		t.Fatalf("status = %+v, want on, retrying, saying why", st)
	}
}

func TestAChannelBackWithinTheLeaseKeepsRemoteTunnels(t *testing.T) {
	x := newRemoteFixture(t, Config{RemoteLease: 700 * time.Millisecond})
	x.open(t)
	x.f.drop()
	waitFor(t, "the device reconnects", func() bool { return x.f.accepted.Load() >= 2 })
	time.Sleep(900 * time.Millisecond)
	if _, ok := tunnelNamed(t, x.c, "web"); !ok {
		t.Fatal("a tunnel was closed although the channel came back within the lease")
	}
	s := x.f.waitSnapshot(t, "the new generation reports web running", func(s protocol.RemoteMessage) bool {
		c, _ := entry(s, "web")
		return s.Generation == 2 && c.State == protocol.RemoteStateRunning
	})
	if s.Generation != 2 {
		t.Fatalf("generation = %d", s.Generation)
	}
}

func TestRemoteOffClosesTheChannelAndRemoteTunnelsAndKeepsThePairing(t *testing.T) {
	x := newRemoteFixture(t, Config{})
	x.open(t)
	openLocal(t, x, "local")
	st, err := x.c.SetRemote(testCtx(t), "work", false)
	if err != nil {
		t.Fatal(err)
	}
	if st.Enabled || st.State != RemoteStateOff || !st.Paired {
		t.Fatalf("status = %+v, want off and still paired", st)
	}
	if _, ok := tunnelNamed(t, x.c, "web"); ok {
		t.Fatal("remote off left the remote tunnel open")
	}
	if _, ok := tunnelNamed(t, x.c, "local"); !ok {
		t.Fatal("remote off closed a tunnel opened on this machine")
	}
	waitFor(t, "the server sees a normal close", func() bool {
		for _, c := range x.f.closeStatuses() {
			if c == websocket.StatusNormalClosure {
				return true
			}
		}
		return false
	})
	if SavedRemote()["work"] {
		t.Fatal("the state file still says Remote is on")
	}
	if _, err := remote.LoadPairing(credential.KeyDir(), x.f.srv.URL); err != nil {
		t.Fatalf("remote off removed the pairing: %v", err)
	}
	if x.d.idlePausedBy() == IdlePausedRemote {
		t.Fatal("the daemon still stands by for Remote after it was turned off")
	}
}

func TestRemoteOffWithNoDaemonIsWrittenForTheNextOne(t *testing.T) {
	// RM-053: off takes effect even with nothing running.
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	if err := SetRemoteEnabled("work", true); err != nil {
		t.Fatal(err)
	}
	if err := SetRemoteEnabled("work", false); err != nil {
		t.Fatal(err)
	}
	if on, ok := SavedRemote()["work"]; !ok || on {
		t.Fatalf("saved = %v %v, want off", on, ok)
	}
	// A daemon that starts now does not turn it back on.
	_, sock := startDaemon(t, Config{RestoreRemote: true})
	c := dialTest(t, sock)
	if st := c.mustRemote(t, "work"); st.Enabled {
		t.Fatalf("status = %+v, want off", st)
	}
}

func TestARevokeClosesRemoteTunnelsAndForgetsThePairing(t *testing.T) {
	x := newRemoteFixture(t, Config{})
	x.open(t)
	openLocal(t, x, "local")
	x.f.send(t, protocol.RemoteMessage{T: protocol.RemoteRevoke, Reason: "not_allowed"})
	waitFor(t, "Remote ends", func() bool { return !x.c.mustRemote(t, "work").Enabled })
	st := x.c.mustRemote(t, "work")
	if st.Paired || !strings.Contains(st.LastError, "revoked") {
		t.Fatalf("status = %+v, want unpaired, saying it was revoked", st)
	}
	if _, err := remote.LoadPairing(credential.KeyDir(), x.f.srv.URL); !errors.Is(err, remote.ErrNotPaired) {
		t.Fatalf("the pairing survived a revoke: %v", err)
	}
	waitFor(t, "the remote tunnel closes", func() bool { _, ok := tunnelNamed(t, x.c, "web"); return !ok })
	if _, ok := tunnelNamed(t, x.c, "local"); !ok {
		t.Fatal("a revoke closed a tunnel opened on this machine")
	}
	if SavedRemote()["work"] {
		t.Fatal("the state file still says Remote is on")
	}
}

// RM-002: a channel closed with 4004 -- the account lost remote:enable -- is
// not a revocation. The pairing stays, Remote stays on, and the device keeps
// trying while the handshake is refused, so it is back once the permission is.
func TestAChannelClosedForAMissingPermissionKeepsThePairing(t *testing.T) {
	x := newRemoteFixture(t, Config{})
	x.open(t)
	x.f.setRefuse("remote_not_allowed")
	x.f.closeWith(protocol.RemoteCloseNotAllowed, "permission_missing")
	waitFor(t, "the refusal is reported", func() bool {
		return strings.Contains(x.c.mustRemote(t, "work").LastError, "remote_not_allowed")
	})
	st := x.c.mustRemote(t, "work")
	if !st.Enabled || !st.Paired || st.State != RemoteStateRetrying {
		t.Fatalf("status = %+v, want on, paired, retrying", st)
	}
	if _, err := remote.LoadPairing(credential.KeyDir(), x.f.srv.URL); err != nil {
		t.Fatalf("the pairing was forgotten: %v", err)
	}
	x.f.setRefuse("")
	waitFor(t, "the device reconnects", func() bool { return x.f.accepted.Load() >= 2 })
}

func TestAPairingTheServerNoLongerKnowsEndsRemote(t *testing.T) {
	// A pairing revoked while the device was away: the server answers its
	// challenge 404 (RM-020) and the handshake is never reached.
	f := newFakeRemote(t)
	remoteHome(t, f)
	f.mu.Lock()
	f.gone = true
	f.mu.Unlock()
	_, sock := startDaemon(t, remoteConfig(Config{}))
	c := dialTest(t, sock)
	if _, err := c.SetRemote(testCtx(t), "work", true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "Remote ends", func() bool { return !c.mustRemote(t, "work").Enabled })
	if st := c.mustRemote(t, "work"); st.Paired {
		t.Fatalf("status = %+v, want the pairing forgotten", st)
	}
	if f.accepted.Load() != 0 {
		t.Fatal("a handshake was made for a pairing the challenge refused")
	}
}

func TestARefusalThatRevokesThePairingEndsRemote(t *testing.T) {
	// RM-013: a pairing the server will not accept again is not retried for
	// ever; the device forgets it and says so.
	f := newFakeRemote(t)
	remoteHome(t, f)
	f.setRefuse("pairing_revoked")
	_, sock := startDaemon(t, remoteConfig(Config{}))
	c := dialTest(t, sock)
	if _, err := c.SetRemote(testCtx(t), "work", true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "Remote ends", func() bool { return !c.mustRemote(t, "work").Enabled })
	if st := c.mustRemote(t, "work"); st.Paired || !strings.Contains(st.LastError, "pairing_revoked") {
		t.Fatalf("status = %+v", st)
	}
}

// --- the daemon around it (RM-051, RM-054) ------------------------------------------

func TestRemoteKeepsTheDaemonFromItsIdleShutdown(t *testing.T) {
	x := newRemoteFixture(t, Config{IdleAfter: 200 * time.Millisecond})
	time.Sleep(500 * time.Millisecond)
	info, err := x.c.Info(testCtx(t))
	if err != nil {
		t.Fatalf("the daemon went away with Remote on: %v", err)
	}
	if info.IdlePaused != IdlePausedRemote || info.IdleInMs != -1 {
		t.Fatalf("info = %+v, want no countdown because of Remote", info)
	}
}

func TestADaemonRestartRestoresRemoteForTheServerItWasTurnedOnFor(t *testing.T) {
	// RM-051: restored by the saved server, even after the default changed.
	x := newRemoteFixture(t, Config{})
	x.d.Stop()
	waitFor(t, "the old channel closes", func() bool { return len(x.f.closeStatuses()) > 0 })
	if !SavedRemote()["work"] {
		t.Fatal("stopping the daemon turned Remote off in the state file")
	}
	st, _ := config.Load()
	if err := st.AddServer(config.ServerEntry{Name: "home", Host: "https://home.example.com"}); err != nil {
		t.Fatal(err)
	}
	st.CurrentServer = "home"
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	_, sock := startDaemon(t, remoteConfig(Config{RestoreRemote: true}))
	c := dialTest(t, sock)
	waitFor(t, "the new daemon reconnects", func() bool { return x.f.accepted.Load() >= 2 })
	if st := c.mustRemote(t, "work"); !st.Enabled || !st.Paired {
		t.Fatalf("work = %+v, want on", st)
	}
	for _, s := range mustRemoteAll(t, c) {
		if s.Server == "home" && s.Enabled {
			t.Fatal("Remote came back for the new default server")
		}
	}
}

func TestARemoteOpenIsOnTheServerThatSentIt(t *testing.T) {
	// RM-041: the approval is for work, and work's Remote opens it on work --
	// never on this machine's current server, which is home by now.
	x := newRemoteFixture(t, Config{})
	st, _ := config.Load()
	if err := st.AddServer(config.ServerEntry{Name: "home", Host: "https://home.example.com"}); err != nil {
		t.Fatal(err)
	}
	st.CurrentServer = "home"
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	x.open(t)
	info, ok := tunnelNamed(t, x.c, "web")
	if !ok || info.Server != "work" || info.Origin != OriginRemote {
		t.Fatalf("tunnel = %+v, want web opened remotely on work", info)
	}
	if _, recorded := loadState().LastServer["web"]; recorded {
		t.Fatal("a run Remote opened was recorded for the restart policies")
	}
}

func TestRemoteCannotBeTurnedOnUnpairedOrForAnUnknownServer(t *testing.T) {
	f := newFakeRemote(t)
	remoteHome(t, f)
	if _, err := remote.DeletePairing(credential.KeyDir(), f.srv.URL); err != nil {
		t.Fatal(err)
	}
	_, sock := startDaemon(t, remoteConfig(Config{}))
	c := dialTest(t, sock)
	_, err := c.SetRemote(testCtx(t), "work", true)
	if e := refusal(t, err); e.Code != ErrorNotPaired || e.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unpaired = %+v", e)
	}
	_, err = c.SetRemote(testCtx(t), "nowhere", true)
	if e := refusal(t, err); e.Code != ErrorServerNotFound {
		t.Fatalf("unknown server = %+v", e)
	}
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPut, "/v1.0/remote/work", strings.NewReader(`{}`)))
	if e := rawRefusal(t, resp, body, http.StatusBadRequest); e.Code != ErrorBadRequest {
		t.Fatalf("no enabled = %+v", e)
	}
}

func TestExcludingAUserConfigConnectionClosesWhatRemoteOpenedForIt(t *testing.T) {
	// `remote disallow --global`: the server no longer lists it, and what its
	// Remote opened for it does not stay open on the strength of having been.
	x := newRemoteFixture(t, Config{})
	x.open(t)
	f, _ := remote.Load()
	f.Exclude("web", "work")
	if err := remote.Save(f); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the remote tunnel closes", func() bool { _, ok := tunnelNamed(t, x.c, "web"); return !ok })
	x.f.waitSnapshot(t, "the list is empty", func(s protocol.RemoteMessage) bool { return len(s.Connections) == 0 })
	if res := x.f.do(t, x.f.command(protocol.RemoteOpen, x.web.ID, x.web.Version, "")); res.Code != protocol.RemoteErrNotAllowed {
		t.Fatalf("open of an excluded connection = %+v, want not_allowed", res)
	}

	// Excluded for work is not excluded for another server.
	f, _ = remote.Load()
	f.Exclude("web", "home")
	f.Include("web", "work")
	if err := remote.Save(f); err != nil {
		t.Fatal(err)
	}
	x.f.waitSnapshot(t, "web is back", func(s protocol.RemoteMessage) bool { _, ok := entry(s, "web"); return ok })
}

func TestALocalConfigConnectionIsListedOnceAllowedAndUntilItsTargetChanges(t *testing.T) {
	// RM-050: a local config connection only by hand; a change to its public
	// name is synced, a change to its port needs allowing again, and what its
	// Remote opened closes then.
	x := newRemoteFixture(t, Config{Dial: dialConnects("shop", "shop.tunnel.example.com")})
	root := localConfig(t, config.ConnectionEntry{Name: "shop", App: "shop", ServicePort: x.port, ServiceProtocol: "http"})
	time.Sleep(150 * time.Millisecond) // three polls: an unallowed local config is never listed
	if s, _ := x.f.lastSnapshot(); func() bool { _, ok := entry(s, "shop"); return ok }() {
		t.Fatal("a local config connection was listed before it was allowed")
	}
	shop := allowLocal(t, "shop", root)
	listed := x.f.waitSnapshot(t, "shop is listed", func(s protocol.RemoteMessage) bool { _, ok := entry(s, "shop"); return ok })
	if c, _ := entry(listed, "shop"); c.Scope != protocol.RemoteScopeLocal || c.Dir != filepath.Base(root) || c.ID != shop.ID {
		t.Fatalf("shop = %+v", c)
	}
	if res := x.f.do(t, x.f.command(protocol.RemoteOpen, shop.ID, shop.Version, "")); !res.OK {
		t.Fatalf("open = %+v", res)
	}

	edit := func(change func(*config.ConnectionEntry)) {
		t.Helper()
		l, err := config.OpenLocalAt(root)
		if err != nil {
			t.Fatal(err)
		}
		c := l.Connections["shop"]
		change(&c)
		l.Connections["shop"] = c
		user, _ := config.Load()
		if err := l.Save(user); err != nil {
			t.Fatal(err)
		}
	}
	edit(func(c *config.ConnectionEntry) { c.App = "shop2" })
	x.f.waitSnapshot(t, "the new public name is synced", func(s protocol.RemoteMessage) bool {
		c, _ := entry(s, "shop")
		return c.Prefix == "shop2" && c.ID == shop.ID
	})
	if _, ok := tunnelNamed(t, x.c, "shop"); !ok {
		t.Fatal("a public name change closed the remote tunnel")
	}
	edit(func(c *config.ConnectionEntry) { c.ServicePort = x.port + 1 })
	x.f.waitSnapshot(t, "shop has left", func(s protocol.RemoteMessage) bool { _, ok := entry(s, "shop"); return !ok })
	waitFor(t, "the remote tunnel closes", func() bool { _, ok := tunnelNamed(t, x.c, "shop"); return !ok })
}

func TestTunnelInfoSaysWhoOpenedIt(t *testing.T) {
	// RM-054: origin and instance_id on every tunnel; a new run, a new id.
	storedCredentialHome(t)
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})
	c := dialTest(t, sock)
	first := mustOpen(t, c, testSpec("demo"))
	if first.Origin != OriginLocal || !strings.HasPrefix(first.InstanceID, "ti_") {
		t.Fatalf("row = %+v", first)
	}
	if _, err := c.CloseTunnel(testCtx(t), "demo"); err != nil {
		t.Fatal(err)
	}
	second := mustOpen(t, c, testSpec("demo"))
	if second.InstanceID == first.InstanceID {
		t.Fatal("a reopened tunnel kept its instance id")
	}
	// A client cannot claim the Remote channel opened its tunnel.
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/tunnels",
		strings.NewReader(`{"name":"sneaky","server":"work","credential":{"kind":"token","token":"pthk_x","server_host":"http://127.0.0.1:1"},"service_port":3000,"detach":true,"origin":"remote","Origin":"remote","RemoteServer":"work"}`)))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("open = %d %s", resp.StatusCode, body)
	}
	var row TunnelInfo
	_ = json.Unmarshal(body, &row)
	if row.Origin != OriginLocal {
		t.Fatalf("a request made its tunnel %q", row.Origin)
	}
}

func (c *Client) mustRemote(t *testing.T, server string) RemoteStatus {
	t.Helper()
	for _, s := range mustRemoteAll(t, c) {
		if s.Server == server {
			return s
		}
	}
	return RemoteStatus{Server: server, State: RemoteStateOff}
}

func mustRemoteAll(t *testing.T, c *Client) []RemoteStatus {
	t.Helper()
	all, err := c.Remote(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// --- create, update, delete (RM-080..RM-082) ---------------------------------------

// configure is a create, update or delete the server would send, signed with
// its settings.
func (f *fakeRemote) configure(action, connID, version string, s *protocol.RemoteSettings) protocol.RemoteMessage {
	m := f.command(action, connID, version, "")
	m.Settings = s
	protocol.SignCommand(f.priv, f.audience, &m)
	return m
}

func userConnectionNamed(t *testing.T, name string) (config.ConnectionEntry, bool) {
	t.Helper()
	st, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, ok := st.Connections[name]
	return c, ok
}

func TestTheConsoleChangesTheUserConfigOnlyWithTheSwitchOn(t *testing.T) {
	x := newRemoteFixture(t, Config{})
	f := x.f
	api := &protocol.RemoteSettings{Name: "api", ServiceHost: "localhost", ServicePort: 5000, Restart: "always"}

	// The snapshot carries the user config's settings, and the switch off.
	s, _ := f.lastSnapshot()
	if web, _ := entry(s, "web"); web.Settings == nil || web.Settings.Name != "web" || web.Settings.ServicePort != x.port || s.ManageConnections {
		t.Fatalf("snapshot = %+v", s)
	}
	if res := f.do(t, f.configure(protocol.RemoteCreate, "", "", api)); res.OK || res.Code != protocol.RemoteErrManageDisabled {
		t.Fatalf("create with the switch off = %+v", res)
	}
	if _, ok := userConnectionNamed(t, "api"); ok {
		t.Fatal("a refused create saved api")
	}

	// The daemon API turns it on; {enabled} alone leaves it as it is.
	var st RemoteStatus
	if err := x.c.do(testCtx(t), http.MethodPut, "/remote/work", nil, map[string]bool{"manage_connections": true}, &st); err != nil || !st.ManageConnections || !st.Enabled {
		t.Fatalf("PUT manage_connections = (%+v, %v)", st, err)
	}
	if st, err := x.c.SetRemote(testCtx(t), "work", true); err != nil || !st.ManageConnections {
		t.Fatalf("PUT {enabled} turned the switch off: (%+v, %v)", st, err)
	}
	f.waitSnapshot(t, "the switch is reported on", func(s protocol.RemoteMessage) bool { return s.ManageConnections })

	// Create: saved as the CLI saves it, and listed.
	if res := f.do(t, f.configure(protocol.RemoteCreate, "", "", api)); !res.OK {
		t.Fatalf("create = %+v", res)
	}
	if c, ok := userConnectionNamed(t, "api"); !ok || c.ServicePort != 5000 || c.ServiceHost != "localhost" || c.Restart != "always" ||
		c.ServiceProtocol != "http" || c.ServiceSNI != "localhost" {
		t.Fatalf("saved api = %+v", c)
	}
	s = f.waitSnapshot(t, "api is listed", func(s protocol.RemoteMessage) bool { _, ok := entry(s, "api"); return ok })
	listed, _ := entry(s, "api")
	if res := f.do(t, f.configure(protocol.RemoteCreate, "", "", api)); res.Code != protocol.RemoteErrConnectionExists {
		t.Fatalf("create again = %+v", res)
	}

	// Refused before anything is written: not loopback, not a connection the
	// CLI would save, renamed, stale.
	far := *api
	far.ServiceHost = "192.168.1.10"
	bad := *api
	bad.Restart = "sometimes"
	renamed := *api
	renamed.Name = "api2"
	for name, c := range map[string]struct {
		m    protocol.RemoteMessage
		code string
	}{
		"a create of a remote host":  {f.configure(protocol.RemoteCreate, "", "", &protocol.RemoteSettings{Name: "far", ServiceHost: "10.0.0.5", ServicePort: 80}), protocol.RemoteErrNotLoopback},
		"an update to a remote host": {f.configure(protocol.RemoteUpdate, listed.ID, listed.Version, &far), protocol.RemoteErrNotLoopback},
		"a bad restart policy":       {f.configure(protocol.RemoteUpdate, listed.ID, listed.Version, &bad), protocol.RemoteErrInvalid},
		"no port":                    {f.configure(protocol.RemoteCreate, "", "", &protocol.RemoteSettings{Name: "noport"}), protocol.RemoteErrInvalid},
		"a rename":                   {f.configure(protocol.RemoteUpdate, listed.ID, listed.Version, &renamed), protocol.RemoteErrInvalid},
		"a stale version":            {f.configure(protocol.RemoteUpdate, listed.ID, "0123456789abcdef0123456789abcdef", api), protocol.RemoteErrConnectionChanged},
		"an update with no settings": {f.configure(protocol.RemoteUpdate, listed.ID, listed.Version, nil), protocol.RemoteErrInvalid},
		"a delete of an unknown id":  {f.configure(protocol.RemoteDelete, "rc_nope", listed.Version, nil), protocol.RemoteErrNotAllowed},
		"settings changed on the way": {func() protocol.RemoteMessage {
			m := f.configure(protocol.RemoteCreate, "", "", api)
			m.Settings = &far
			return m
		}(), protocol.RemoteErrBadSignature},
	} {
		if res := f.do(t, c.m); res.OK || res.Code != c.code {
			t.Errorf("%s = %+v, want %s", name, res, c.code)
		}
	}
	for _, n := range []string{"far", "noport", "api2"} {
		if _, ok := userConnectionNamed(t, n); ok {
			t.Errorf("a refused command saved %s", n)
		}
	}
	if c, _ := userConnectionNamed(t, "api"); c.ServiceHost != "localhost" || c.Restart != "always" {
		t.Fatalf("a refused update changed api: %+v", c)
	}

	// Update: every field the request covers is replaced.
	moved := *api
	moved.ServicePort, moved.ServiceHost, moved.Restart, moved.App = 5001, "127.0.0.1", "", "shop-api"
	if res := f.do(t, f.configure(protocol.RemoteUpdate, listed.ID, listed.Version, &moved)); !res.OK {
		t.Fatalf("update = %+v", res)
	}
	if c, _ := userConnectionNamed(t, "api"); c.ServicePort != 5001 || c.App != "shop-api" || c.Restart != "" {
		t.Fatalf("updated api = %+v", c)
	}
	s = f.waitSnapshot(t, "api is listed changed", func(s protocol.RemoteMessage) bool {
		e, ok := entry(s, "api")
		return ok && e.Version != listed.Version
	})
	after, _ := entry(s, "api")
	// The version the console showed before the update no longer deletes it.
	if res := f.do(t, f.configure(protocol.RemoteDelete, listed.ID, listed.Version, nil)); res.Code != protocol.RemoteErrConnectionChanged {
		t.Fatalf("delete at the old version = %+v", res)
	}
	if res := f.do(t, f.configure(protocol.RemoteDelete, after.ID, after.Version, nil)); !res.OK {
		t.Fatalf("delete = %+v", res)
	}
	if _, ok := userConnectionNamed(t, "api"); ok {
		t.Fatal("api is still saved after the delete")
	}
	f.waitSnapshot(t, "api is gone", func(s protocol.RemoteMessage) bool { _, ok := entry(s, "api"); return !ok })

	// Off again: refused, and reported.
	if _, err := remote.SetManageConnections("work", false); err != nil {
		t.Fatal(err)
	}
	if res := f.do(t, f.configure(protocol.RemoteDelete, x.web.ID, x.web.Version, nil)); res.Code != protocol.RemoteErrManageDisabled {
		t.Fatalf("delete with the switch off = %+v", res)
	}
	if _, ok := userConnectionNamed(t, "web"); !ok {
		t.Fatal("web was deleted with the switch off")
	}
	if st := x.c.mustRemote(t, "work"); st.ManageConnections {
		t.Fatalf("GET /remote after off = %+v", st)
	}
}

// The pairing file lives where the device key does, with the same mode.
func TestThePairingFileIsBesideTheDeviceKey(t *testing.T) {
	f := newFakeRemote(t)
	remoteHome(t, f)
	p, _ := remote.PairingPath(credential.KeyDir(), f.srv.URL)
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("no pairing at %s: %v", p, err)
	}
}
