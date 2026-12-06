//go:build integration

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// recordingDial connects and remembers what each dial presented.
type recordingDial struct {
	mu   sync.Mutex
	seen []client.ConnectOptions
}

func (r *recordingDial) dial(ctx context.Context, opts client.ConnectOptions) error {
	r.mu.Lock()
	r.seen = append(r.seen, opts)
	r.mu.Unlock()
	return dialConnects("demo", "demo.tunnel.example.com")(ctx, opts)
}

func (r *recordingDial) last(t *testing.T) client.ConnectOptions {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.seen) == 0 {
		t.Fatal("nothing was dialled")
	}
	return r.seen[len(r.seen)-1]
}

func TestTheStoredCredentialIsTheKeyLoginStored(t *testing.T) {
	// CD-118: a client sends only the server's name; the daemon finds the
	// address in the user's config and the approved key in its key store.
	dir := storedCredentialHome(t)
	approvedKey(t, devicekey.NewStore(dir), "work", "k1")
	rec := &recordingDial{}
	_, sock := startDaemon(t, Config{Dial: rec.dial})
	c := dialTest(t, sock)

	info := mustOpen(t, c, &TunnelSpec{Name: "demo", Server: "work", ServicePort: 3000, Detach: true})
	if info.Credential != CredentialDeviceKey {
		t.Fatalf("credential = %q, want %q", info.Credential, CredentialDeviceKey)
	}
	opts := rec.last(t)
	if opts.DeviceKey == nil || opts.DeviceKey.KeyID != "k1" || opts.Token != "" {
		t.Fatalf("dial presented key %+v and token %q, want k1 and no token", opts.DeviceKey, opts.Token)
	}
	if !strings.Contains(opts.ServerURL, "127.0.0.1:1") {
		t.Fatalf("dial went to %q, want the address in the user's config", opts.ServerURL)
	}
}

func TestAStoredCredentialForAServerNotInTheUsersConfigIsServerNotFound(t *testing.T) {
	storedCredentialHome(t)
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})
	c := dialTest(t, sock)
	_, refused := openTunnel(t, c, &TunnelSpec{Name: "demo", Server: "nowhere", ServicePort: 3000, Detach: true})
	if refused == nil || refused.Code != ErrorServerNotFound || refused.StatusCode != http.StatusNotFound ||
		refused.ExitCode != exitcode.UsageConfigError {
		t.Fatalf("refusal = %+v, want 404 %s exit 2", refused, ErrorServerNotFound)
	}
	for _, want := range []string{"work", "qalum login nowhere"} {
		if !strings.Contains(refused.Message, want) {
			t.Errorf("message %q does not mention %q", refused.Message, want)
		}
	}
}

func TestOnlyAnUnapprovedKeyIsALoginNotFinished(t *testing.T) {
	// Not "no credential": the login was started. Pointing at QALUM_TOKEN
	// would send the user past what is actually wrong.
	dir := storedCredentialHome(t)
	key, err := devicekey.NewKey("work")
	if err != nil {
		t.Fatal(err)
	}
	if err := devicekey.NewStore(dir).Save(key); err != nil { // no KeyID: never approved
		t.Fatal(err)
	}
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})
	c := dialTest(t, sock)
	_, refused := openTunnel(t, c, &TunnelSpec{Name: "demo", Server: "work", ServicePort: 3000, Detach: true})
	if refused == nil || refused.Code != ErrorNotLoggedIn || refused.ExitCode != exitcode.AuthFailed {
		t.Fatalf("refusal = %+v, want %s exit 3", refused, ErrorNotLoggedIn)
	}
	if strings.Contains(refused.Message, "QALUM_TOKEN") || strings.Contains(refused.Message, "token") {
		t.Fatalf("an unfinished login points at an API key: %q", refused.Message)
	}
}

func TestNoStoredCredentialAtAllIsNoCredential(t *testing.T) {
	storedCredentialHome(t)
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})
	c := dialTest(t, sock)
	_, refused := openTunnel(t, c, &TunnelSpec{Name: "demo", Server: "work", ServicePort: 3000, Detach: true})
	if refused == nil || refused.Code != ErrorNoCredential || refused.ExitCode != exitcode.AuthFailed {
		t.Fatalf("refusal = %+v, want %s exit 3", refused, ErrorNoCredential)
	}
}

func TestNoSecretLeavesTheDaemon(t *testing.T) {
	// CD-118: a token goes in and never comes out, and a stored key's private
	// half is never read into an answer. Every answer a client can get, and
	// every log line, is searched for both.
	dir := storedCredentialHome(t)
	key := approvedKey(t, devicekey.NewStore(dir), "work", "k1")
	keyFile, err := os.ReadFile(filepath.Join(dir, "work.json"))
	if err != nil {
		t.Fatalf("read the key file: %v", err)
	}
	var onDisk map[string]any
	_ = json.Unmarshal(keyFile, &onDisk)
	private, _ := onDisk["private_key"].(string)
	if private == "" {
		t.Fatalf("the key file has no private_key to search for: %s", keyFile)
	}
	const token = "pthk_SECRET_do_not_echo_0123456789"

	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})
	c := dialTest(t, sock)
	events := follow(t, c)

	mustOpen(t, c, &TunnelSpec{Name: "ci", Server: "work", ServicePort: 3000, Detach: true,
		Credential: &CredentialSpec{Kind: CredentialToken, Token: token, ServerHost: "http://127.0.0.1:1"}})
	mustOpen(t, c, &TunnelSpec{Name: "dev", Server: "work", ServicePort: 3000, Detach: true})

	var seen bytes.Buffer
	for _, path := range []string{"/v1.0/tunnels", "/v1.0/tunnels/ci", "/v1.0/tunnels/dev",
		"/v1.0/tunnels/ci/logs", "/v1.0/tunnels/dev/logs", "/v1.0/servers", "/v1.0/connections", "/v1.0/info"} {
		resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodGet, path, nil))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, resp.StatusCode, body)
		}
		seen.Write(body)
	}
	_, _ = c.CloseAllTunnels(testCtx(t))
	for {
		e, err := nextEvent(t, events)
		if err != nil {
			t.Fatalf("events: %v", err)
		}
		b, _ := json.Marshal(e)
		seen.Write(b)
		if e.Action == EventRemoved && e.Name == "dev" {
			break
		}
	}
	if seen.Len() == 0 {
		t.Fatal("nothing was read to search")
	}
	for name, secret := range map[string]string{"the API key": token, "the private key": private} {
		if strings.Contains(seen.String(), secret) {
			t.Fatalf("%s left the daemon: found in what a client can read", name)
		}
	}
	if !strings.Contains(seen.String(), `"credential":"token"`) || !strings.Contains(seen.String(), `"credential":"device_key"`) {
		t.Fatal("the rows do not say which kind of credential each tunnel presents")
	}
	_ = key
}

func TestServersSaysWhatThisMachineHoldsForEach(t *testing.T) {
	dir := storedCredentialHome(t)
	st, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	_ = st.AddServer(config.ServerEntry{Name: "half", Host: "https://half.example.com"})
	_ = st.AddServer(config.ServerEntry{Name: "bare", Host: "https://bare.example.com"})
	st.CurrentServer = "work"
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	approvedKey(t, devicekey.NewStore(dir), "work", "k1")
	pending, _ := devicekey.NewKey("half")
	_ = devicekey.NewStore(dir).Save(pending)

	_, sock := startDaemon(t, Config{})
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodGet, "/v1.0/servers", nil))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /servers = %d %s", resp.StatusCode, body)
	}
	var got []ServerInfo
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"bare": DeviceKeyNone, "half": DeviceKeyPending, "work": DeviceKeyApproved}
	if len(got) != 3 {
		t.Fatalf("servers = %+v, want three", got)
	}
	for _, s := range got {
		if s.DeviceKey != want[s.Name] || s.Current != (s.Name == "work") {
			t.Errorf("%s: device key %q current %v, want %q current %v", s.Name, s.DeviceKey, s.Current,
				want[s.Name], s.Name == "work")
		}
	}
}

// savedConnection saves a connection named web in the user's config,
// forwarding to a port something listens on, with work the current server.
func savedConnection(t *testing.T) (port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	port = ln.Addr().(*net.TCPAddr).Port
	st, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	st.CurrentServer = "work"
	if err := st.AddConnection(config.ConnectionEntry{Name: "web", App: "shop",
		ServicePort: port, ServiceProtocol: "http", RandomFallback: "accept",
		Inspect: true, InspectMaxEntries: 50}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	return port
}

func TestConnectionsListsTheSavedOnes(t *testing.T) {
	storedCredentialHome(t)
	port := savedConnection(t)
	_, sock := startDaemon(t, Config{})
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodGet, "/v1.0/connections", nil))
	var got []Connection
	if err := json.Unmarshal(body, &got); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /connections = %d %s (%v)", resp.StatusCode, body, err)
	}
	if len(got) != 1 || got[0].Name != "web" || got[0].App != "shop" ||
		got[0].ServicePort != port || !got[0].AcceptRandom || !got[0].Inspect {
		t.Fatalf("connections = %+v", got)
	}
}

func TestOpeningAConnectionByNameOpensWhatConnectOpens(t *testing.T) {
	// Plan M4: the same connection through /connections/{name}/connect and
	// through `qalum connect` is the same tunnel. Connect builds this spec
	// from the same entry, with the stored credential.
	dir := storedCredentialHome(t)
	approvedKey(t, devicekey.NewStore(dir), "work", "k1")
	port := savedConnection(t)
	_, sock := startDaemon(t, Config{Dial: dialConnects("shop", "shop.tunnel.example.com")})
	c := dialTest(t, sock)

	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/connections/web/connect", nil))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("connect by name = %d %s", resp.StatusCode, body)
	}
	var byName TunnelInfo
	if err := json.Unmarshal(body, &byName); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CloseTunnel(testCtx(t), "web"); err != nil {
		t.Fatal(err)
	}
	byConnect := mustOpen(t, c, &TunnelSpec{Name: "web", Server: "work",
		Credential: &CredentialSpec{Kind: CredentialStored},
		App:        "shop", AcceptRandom: true, ServicePort: port, ServiceProtocol: "http", Detach: true,
		Inspect: &InspectSpec{Enabled: true, MaxEntries: 50}})

	same := func(t TunnelInfo) [7]any {
		return [7]any{t.Server, t.Requested, t.Local, t.LocalHost, t.Credential, *t.AcceptRandom, t.Inspect}
	}
	if same(byName) != same(byConnect) || !byName.Detached {
		t.Fatalf("by name %+v\nby connect %+v", byName, byConnect)
	}
}

// savedConnectionToNothing saves web forwarding to a port nothing listens on.
func savedConnectionToNothing(t *testing.T) {
	t.Helper()
	savedConnection(t)
	// Close the listener the helper opened: nothing is there any more.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	st, _ := config.Load()
	web := st.Connections["web"]
	web.ServicePort = free
	st.Connections["web"] = web
	_ = config.Save(st)
}

func TestOpeningAConnectionWhosePortIsClosedOpensByDefault(t *testing.T) {
	// The daemon opens connections of the user config, which open whether or
	// not their service is up yet: the tunnel answers once it starts. It was
	// refused as local_port_not_listening.
	dir := storedCredentialHome(t)
	approvedKey(t, devicekey.NewStore(dir), "work", "k1")
	savedConnectionToNothing(t)

	_, sock := startDaemon(t, Config{Dial: dialConnects("shop", "shop.tunnel.example.com")})
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/connections/web/connect", nil))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("connect by name = %d %s, want it opened", resp.StatusCode, body)
	}
}

func TestOpeningAConnectionToAnotherMachineSaysSoAsAnEvent(t *testing.T) {
	// CD-027 in a terminal is a printed warning; a client with no terminal
	// gets it as an event.
	dir := storedCredentialHome(t)
	approvedKey(t, devicekey.NewStore(dir), "work", "k1")
	savedConnection(t)
	st, _ := config.Load()
	web := st.Connections["web"]
	web.ServiceHost = "192.0.2.1" // TEST-NET-1: another machine, and not answering
	st.Connections["web"] = web
	_ = config.Save(st)

	_, sock := startDaemon(t, Config{Dial: dialConnects("shop", "shop.tunnel.example.com")})
	c := dialTest(t, sock)
	events := follow(t, c)
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/connections/web/connect", nil))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("connect by name = %d %s", resp.StatusCode, body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		e, err := nextEvent(t, events)
		if err != nil {
			t.Fatal(err)
		}
		if e.Action == EventWarning {
			if e.Name != "web" || !strings.Contains(e.Warning, "192.0.2.1") {
				t.Fatalf("warning = %+v, want one about web naming 192.0.2.1", e)
			}
			return
		}
	}
	t.Fatal("no warning event")
}

func TestOpeningAConnectionToAnUnresolvableHostIsNotRefusedAsAClosedPort(t *testing.T) {
	// checkListening refuses only a port that refused the connection. A name
	// that does not resolve was refused as "nothing is listening on
	// nosuch.invalid:80"; it opens, and the event says the name does not
	// resolve.
	dir := storedCredentialHome(t)
	approvedKey(t, devicekey.NewStore(dir), "work", "k1")
	savedConnection(t)
	st, _ := config.Load()
	web := st.Connections["web"]
	web.ServiceHost, web.ServicePort = "nosuch.invalid", 80 // .invalid never resolves (RFC 6761)
	st.Connections["web"] = web
	_ = config.Save(st)

	_, sock := startDaemon(t, Config{Dial: dialConnects("shop", "shop.tunnel.example.com")})
	c := dialTest(t, sock)
	events := follow(t, c)
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/connections/web/connect", nil))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("connect by name = %d %s, want it opened", resp.StatusCode, body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		e, err := nextEvent(t, events)
		if err != nil {
			t.Fatal(err)
		}
		if e.Action == EventWarning {
			if e.Name != "web" || !strings.Contains(e.Warning, "nosuch.invalid") {
				t.Fatalf("warning = %+v, want one saying nosuch.invalid does not resolve", e)
			}
			return
		}
	}
	t.Fatal("no warning event")
}

func TestAnUnknownConnectionIsConnectionNotFound(t *testing.T) {
	storedCredentialHome(t)
	_, sock := startDaemon(t, Config{})
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/connections/nope/connect", nil))
	e := rawRefusal(t, resp, body, http.StatusNotFound)
	if e.Code != ErrorConnectionNotFound || e.ExitCode != exitcode.UsageConfigError {
		t.Fatalf("refusal = %+v, want %s exit 2", e, ErrorConnectionNotFound)
	}
}
