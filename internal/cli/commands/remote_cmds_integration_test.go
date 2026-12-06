//go:build integration

package commands

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/interactive"
	"github.com/developers-homelab/qalum/internal/cli/remote"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_cmds_test.go covers `qalum remote` and `qalum admin remote`
// (RM-050..RM-053, RM-063): what is written where, what is refused before
// anything is written, and what reaches the console.

// remoteCLIHome is an isolated home with server work (current) and a saved
// connection web forwarding to a port that is listening.
func remoteCLIHome(t *testing.T, host string) (port int) {
	t.Helper()
	isolatedHome(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	port = ln.Addr().(*net.TCPAddr).Port
	st := config.DefaultState()
	if err := st.AddServer(config.ServerEntry{Name: "work", Host: host}); err != nil {
		t.Fatal(err)
	}
	st.CurrentServer = "work"
	st.Connections["web"] = config.ConnectionEntry{Name: "web", App: "web", ServicePort: port, ServiceProtocol: "http"}
	saveState(t, st)
	return port
}

// searchFrom makes dir where the local config search starts, for the test.
func searchFrom(t *testing.T, dir string) {
	t.Helper()
	old := config.LocalSearchDir
	config.LocalSearchDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { config.LocalSearchDir = old })
}

func approvals(t *testing.T) []remote.Approval {
	t.Helper()
	f, err := remote.Load()
	if err != nil {
		t.Fatal(err)
	}
	return f.Approvals
}

func remoteFile(t *testing.T) *remote.File {
	t.Helper()
	f, err := remote.Load()
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// localShop makes a local config shop with a connection name forwarding to
// port, and makes it where the local config search starts.
func localShop(t *testing.T, name string, port int) string {
	t.Helper()
	shop := filepath.Join(t.TempDir(), "shop")
	if _, err := config.InitLocal(shop, config.LocalInit{Connection: &config.ConnectionEntry{
		Name: name, App: name, ServicePort: port, ServiceProtocol: "http"}}); err != nil {
		t.Fatal(err)
	}
	searchFrom(t, shop)
	return shop
}

// editLocal changes the local config at root's connection name.
func editLocal(t *testing.T, root, name string, change func(*config.ConnectionEntry)) {
	t.Helper()
	l, err := config.OpenLocalAt(root)
	if err != nil {
		t.Fatal(err)
	}
	c := l.Connections[name]
	change(&c)
	l.Connections[name] = c
	user, _ := config.Load()
	if err := l.Save(user); err != nil {
		t.Fatal(err)
	}
}

func TestAllowOfALocalConfigConnectionRecordsWhatTheOwnerSaw(t *testing.T) {
	// RM-050: host, resolved addresses and port, for every server. A change to
	// its public name is synced; one to its port needs allowing again.
	port := remoteCLIHome(t, "https://work.example.com")
	shop := localShop(t, "site", port)
	_, stderr, err := runCLI(t, "remote", "allow", "site", "--yes")
	if err != nil {
		t.Fatalf("allow: %v\n%s", err, stderr)
	}
	for _, want := range []string{"127.0.0.1", "every server"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("the summary does not show %q:\n%s", want, stderr)
		}
	}
	got := approvals(t)
	if len(got) != 1 {
		t.Fatalf("approvals = %+v", got)
	}
	a := got[0]
	if a.Scope != protocol.RemoteScopeLocal || !config.SamePath(a.Dir, shop) || a.Host != "127.0.0.1" ||
		len(a.Addresses) != 1 || a.Addresses[0] != "127.0.0.1" || a.Port != port || !strings.HasPrefix(a.ID, "rc_") {
		t.Fatalf("approval = %+v", a)
	}
	if _, ok := remoteFile(t).OperableByID("work", a.ID); !ok {
		t.Fatal("the approval is not operable for the daemon's own check")
	}

	editLocal(t, shop, "site", func(c *config.ConnectionEntry) { c.App = "site2" })
	if o, ok := remoteFile(t).OperableByID("work", a.ID); !ok || o.Connection.App != "site2" {
		t.Fatalf("after a public name change = %+v, %v; want it synced, not re-approved", o, ok)
	}
	editLocal(t, shop, "site", func(c *config.ConnectionEntry) { c.ServicePort = port + 1 })
	if _, ok := remoteFile(t).OperableByID("work", a.ID); ok {
		t.Fatal("a changed port kept the approval operable")
	}
	if _, _, err := runCLI(t, "remote", "allow", "site", "--yes"); err != nil {
		t.Fatal(err)
	}
	again := approvals(t)
	if len(again) != 1 || again[0].ID != a.ID || again[0].Port != port+1 {
		t.Fatalf("re-allow = %+v, want the same id with the new port", again)
	}
}

func TestAllowAsksAndWithNobodyToAskNeedsYes(t *testing.T) {
	port := remoteCLIHome(t, "https://work.example.com")
	localShop(t, "site", port)
	_, _, err := runCLI(t, "remote", "allow", "site")
	assertExitCode(t, err, exitcode.UsageConfigError)
	if !strings.Contains(err.Error(), "--yes") {
		t.Errorf("err = %v, want it to name --yes", err)
	}
	if len(approvals(t)) != 0 {
		t.Fatal("an unconfirmed allow wrote an approval")
	}
	out, err := runCmdWithInput(t, "n\n", "--interactive", "remote", "allow", "site")
	if err == nil || !strings.Contains(out, "Allow this?") {
		t.Fatalf("answer no: %v\n%s", err, out)
	}
	if len(approvals(t)) != 0 {
		t.Fatal("an allow answered no wrote an approval")
	}
	if _, err := runCmdWithInput(t, "y\n", "--interactive", "remote", "allow", "site"); err != nil {
		t.Fatal(err)
	}
	if len(approvals(t)) != 1 {
		t.Fatal("an allow answered yes wrote nothing")
	}
}

// twoLocalSites makes two local configs, shop and blog, each with a site.
func twoLocalSites(t *testing.T) (shop, blog string) {
	t.Helper()
	shop, blog = filepath.Join(t.TempDir(), "shop"), filepath.Join(t.TempDir(), "blog")
	for _, dir := range []string{shop, blog} {
		if _, err := config.InitLocal(dir, config.LocalInit{Connection: &config.ConnectionEntry{
			Name: "site", App: filepath.Base(dir), ServicePort: 4000}}); err != nil {
			t.Fatal(err)
		}
	}
	return shop, blog
}

func TestTwoLocalConfigsSiteAreTwoApprovals(t *testing.T) {
	// RM-050: the same name in two local configs is two things.
	remoteCLIHome(t, "https://work.example.com")
	shop, blog := twoLocalSites(t)
	searchFrom(t, shop)
	if _, _, err := runCLI(t, "remote", "allow", "site", "--local", "--yes"); err != nil {
		t.Fatal(err)
	}
	searchFrom(t, blog)
	if _, _, err := runCLI(t, "remote", "allow", "site", "--yes"); err != nil {
		t.Fatal(err)
	}
	got := approvals(t)
	if len(got) != 2 || got[0].ID == got[1].ID {
		t.Fatalf("approvals = %+v, want two", got)
	}

	// Withdrawing: under blog, blog's own is meant; elsewhere the name alone
	// is ambiguous where nobody can be asked.
	if _, _, err := runCLI(t, "remote", "disallow", "site"); err != nil {
		t.Fatal(err)
	}
	if left := approvals(t); len(left) != 1 || !config.SamePath(left[0].Dir, shop) {
		t.Fatalf("left = %+v, want shop's", left)
	}
	searchFrom(t, blog)
	if _, _, err := runCLI(t, "remote", "allow", "site", "--yes"); err != nil {
		t.Fatal(err)
	}
	searchFrom(t, t.TempDir())
	_, _, err := runCLI(t, "remote", "disallow", "site")
	assertExitCode(t, err, exitcode.UsageConfigError)
	if !strings.Contains(err.Error(), "--local") || strings.Contains(err.Error(), "--"+"project") {
		t.Errorf("err = %v, want it to point at --local", err)
	}
	searchFrom(t, shop)
	if _, _, err := runCLI(t, "remote", "disallow", "site", "--local"); err != nil {
		t.Fatal(err)
	}
	if left := approvals(t); len(left) != 1 || !config.SamePath(left[0].Dir, blog) {
		t.Fatalf("left = %+v, want blog's", left)
	}
	_, _, err = runCLI(t, "remote", "disallow", "api")
	assertExitCode(t, err, exitcode.UsageConfigError)
}

func TestLocalWithoutALocalConfigIsRefusedByAllowAndDisallow(t *testing.T) {
	// RM-050 takes --local as CD-093 does: the local config found from the
	// working directory up, and an error naming config init where there is
	// none -- never the user config instead.
	remoteCLIHome(t, "https://work.example.com")
	searchFrom(t, t.TempDir())
	for _, args := range [][]string{
		{"remote", "allow", "web", "--local", "--yes"},
		{"remote", "disallow", "web", "--local"},
	} {
		_, _, err := runCLI(t, args...)
		assertExitCode(t, err, exitcode.UsageConfigError)
		if !strings.Contains(err.Error(), "config init") {
			t.Errorf("%v: err = %v, want it to name config init", args, err)
		}
	}
	if f := remoteFile(t); len(f.Approvals) != 0 || len(f.Excluded) != 0 {
		t.Fatalf("a refused command wrote %+v", f)
	}
	for _, args := range [][]string{
		{"remote", "allow", "web", "--local", "--global", "--yes"},
		{"remote", "disallow", "web", "--local", "--global"},
	} {
		_, _, err := runCLI(t, args...)
		assertExitCode(t, err, exitcode.UsageConfigError)
	}
}

func TestDisallowAsksWhichWhenSeveralRemain(t *testing.T) {
	// RM-050: two local configs' site, asked from neither -- one of them
	// deleted since, so --local could not reach it: somebody who can be asked
	// picks from the list.
	remoteCLIHome(t, "https://work.example.com")
	shop, blog := twoLocalSites(t)
	for _, dir := range []string{shop, blog} {
		searchFrom(t, dir)
		if _, _, err := runCLI(t, "remote", "allow", "site", "--yes"); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(shop); err != nil {
		t.Fatal(err)
	}
	searchFrom(t, t.TempDir())
	first := approvals(t)[0]
	out, err := runCmdWithInput(t, "1\n", "--interactive", "remote", "disallow", "site")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "which one to withdraw") {
		t.Errorf("out = %s, want the question", out)
	}
	left := approvals(t)
	if len(left) != 1 || left[0].ID == first.ID {
		t.Fatalf("left = %+v, want the one not picked", left)
	}
}

func TestAllowRefusesWhatRemoteMayNeverOpen(t *testing.T) {
	// RM-052: special destinations and automatic ports, refused before
	// anything is written.
	remoteCLIHome(t, "https://work.example.com")
	shop := filepath.Join(t.TempDir(), "shop")
	if _, err := config.InitLocal(shop, config.LocalInit{Connection: &config.ConnectionEntry{
		Name: "dev", App: "dev", ServiceAuto: true}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []config.ConnectionEntry{
		{Name: "meta", App: "meta", ServiceHost: "169.254.169.254", ServicePort: 80},
		{Name: "any", App: "any", ServiceHost: "0.0.0.0", ServicePort: 80},
	} {
		editLocal(t, shop, c.Name, func(e *config.ConnectionEntry) { *e = c })
	}
	searchFrom(t, shop)
	for _, name := range []string{"meta", "any", "dev"} {
		_, _, err := runCLI(t, "remote", "allow", name, "--local", "--yes")
		assertExitCode(t, err, exitcode.UsageConfigError)
	}
	_, _, err := runCLI(t, "remote", "allow", "dev", "--local", "--yes")
	if err == nil || !strings.Contains(err.Error(), "automatic port") {
		t.Errorf("err = %v", err)
	}
	if len(approvals(t)) != 0 {
		t.Fatal("a refused allow wrote an approval")
	}
}

// withHome adds server home beside remoteCLIHome's work.
func withHome(t *testing.T) {
	t.Helper()
	st, _ := config.Load()
	if err := st.AddServer(config.ServerEntry{Name: "home", Host: "https://home.example.com"}); err != nil {
		t.Fatal(err)
	}
	saveState(t, st)
}

func TestAUserConfigConnectionIsTakenOutAndPutBackPerServer(t *testing.T) {
	// RM-050: once Remote is on every connection of the user config is
	// operable; disallow takes one out for a server -- the current one by
	// default, another with --server -- and allow puts it back.
	remoteCLIHome(t, "https://work.example.com")
	withHome(t)
	operable := func(server, name string) bool {
		_, ok := remoteFile(t).OperableByID(server, remote.GlobalID(name))
		return ok
	}
	if !operable("work", "web") || !operable("home", "web") {
		t.Fatal("web is not operable with nothing allowed")
	}
	// Allowing what is already operable writes nothing and says why.
	stdout, _, err := runCLI(t, "remote", "allow", "web")
	if err != nil || !strings.Contains(stdout, "nothing to allow") {
		t.Fatalf("allow of an operable connection: %v\n%s", err, stdout)
	}
	if f := remoteFile(t); len(f.Approvals) != 0 || len(f.Excluded) != 0 {
		t.Fatalf("it wrote %+v", f)
	}

	if _, _, err := runCLI(t, "remote", "disallow", "web"); err != nil {
		t.Fatal(err)
	}
	if operable("work", "web") || !operable("home", "web") {
		t.Fatal("disallow did not take web out of work only")
	}
	if stdout, _, err := runCLI(t, "remote", "disallow", "web"); err != nil || !strings.Contains(stdout, "already") {
		t.Fatalf("a second disallow: %v\n%s", err, stdout)
	}
	_, stderr, err := runCLI(t, "remote", "disallow", "web", "--server", "home")
	if err != nil {
		t.Fatalf("disallow --server home: %v\n%s", err, stderr)
	}
	if operable("home", "web") {
		t.Fatal("web is still operable by home")
	}
	if _, _, err := runCLI(t, "remote", "allow", "web"); err != nil {
		t.Fatal(err)
	}
	if !operable("work", "web") || operable("home", "web") {
		t.Fatal("allow did not put web back for work only")
	}
	// Remote is not on for home: putting it back there says how to turn it on.
	_, stderr, err = runCLI(t, "remote", "allow", "web", "--global", "--server", "home")
	if err != nil || !strings.Contains(stderr, "remote on --server home") {
		t.Fatalf("allow --server home: %v\n%s", err, stderr)
	}

	_, _, err = runCLI(t, "remote", "allow", "web", "--server", "nowhere")
	assertExitCode(t, err, exitcode.UsageConfigError)
	_, _, err = runCLI(t, "remote", "allow", "nope")
	assertExitCode(t, err, exitcode.UsageConfigError)
	_, _, err = runCLI(t, "remote", "disallow", "nope")
	assertExitCode(t, err, exitcode.UsageConfigError)
	// A server since removed from the config is still named as given.
	st, _ := config.Load()
	delete(st.Servers, "home")
	saveState(t, st)
	if _, _, err := runCLI(t, "remote", "disallow", "web", "--global", "--server", "home"); err != nil {
		t.Fatal(err)
	}
}

func TestInteractiveAllowOffersOnlyWhatItAccepts(t *testing.T) {
	// A connection with an automatic port can never be allowed (RM-052), so
	// it is not offered.
	port := remoteCLIHome(t, "https://work.example.com")
	shop := localShop(t, "site", port)
	editLocal(t, shop, "dev", func(c *config.ConnectionEntry) {
		*c = config.ConnectionEntry{Name: "dev", App: "dev", ServiceAuto: true}
	})
	out, err := runCmdWithInput(t, "1\ny\n", "--interactive", "remote", "allow", "--local")
	if err != nil {
		t.Fatalf("interactive allow: %v\n%s", err, out)
	}
	if !strings.Contains(out, "1) site") || strings.Contains(out, "dev") {
		t.Fatalf("offered:\n%s\nwant site only", out)
	}
	if got := approvals(t); len(got) != 1 || got[0].Name != "site" {
		t.Fatalf("approvals = %+v", got)
	}
	editLocal(t, shop, "site", func(c *config.ConnectionEntry) { c.ServiceAuto, c.ServicePort = true, 0 })
	_, err = runCmdWithInput(t, "", "--interactive", "remote", "allow", "--local")
	assertExitCode(t, err, exitcode.UsageConfigError)
	if err == nil || !strings.Contains(err.Error(), "automatic port") {
		t.Fatalf("--local with only automatic ports: %v", err)
	}
}

func TestInteractiveDisallowOffersWhatTheServerMayStillOperate(t *testing.T) {
	remoteCLIHome(t, "https://work.example.com")
	st, _ := config.Load()
	st.Connections["api"] = config.ConnectionEntry{Name: "api", App: "api", ServicePort: st.Connections["web"].ServicePort}
	saveState(t, st)
	if _, _, err := runCLI(t, "remote", "disallow", "api", "--global"); err != nil {
		t.Fatal(err)
	}
	out, err := runCmdWithInput(t, "1\n", "--interactive", "remote", "disallow", "--global")
	if err != nil {
		t.Fatalf("interactive disallow: %v\n%s", err, out)
	}
	if !strings.Contains(out, "1) web") || strings.Contains(out, "api") {
		t.Fatalf("offered:\n%s\nwant web only", out)
	}
	if f := remoteFile(t); !f.IsExcluded("web", "work") || !f.IsExcluded("api", "work") {
		t.Fatalf("excluded = %+v, want web and api", f.Excluded)
	}
	_, err = runCmdWithInput(t, "", "--interactive", "remote", "disallow", "--global")
	assertExitCode(t, err, exitcode.UsageConfigError)
}

// --- pairing and on (RM-010..RM-012, RM-051) ---------------------------------------

// fakeConsole is the console endpoints pairing calls.
type fakeConsole struct {
	srv       *httptest.Server
	serverKey ed25519.PublicKey

	mu       sync.Mutex
	started  map[string]string
	keyIDs   []string
	polls    int
	statuses []string
	refuse   int
}

func newFakeConsole(t *testing.T, statuses ...string) *fakeConsole {
	t.Helper()
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	f := &fakeConsole{serverKey: pub, statuses: statuses}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/auth/devicekey/challenge", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"challenge":"` + base64.RawURLEncoding.EncodeToString(make([]byte, 32)) + `","expires_in_seconds":60}`))
	})
	mux.HandleFunc("POST /v1/console/me/remote/pairings", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.keyIDs = append(f.keyIDs, r.Header.Get(protocol.HeaderDeviceKeyID))
		w.Header().Set("Content-Type", "application/json")
		if f.refuse != 0 {
			w.WriteHeader(f.refuse)
			_, _ = w.Write([]byte(`{"error":"remote_not_allowed","message":"Remote is not allowed for this account"}`))
			return
		}
		_ = json.Unmarshal(body, &f.started)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"device_id": "rd_1", "pairing_version": 1,
			"code": "ABCD-EFGH", "confirm_url": "https://work.example.com/console/remote/pair/rd_1",
			"expires_at":        time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339),
			"server_public_key": protocol.EncodeKey(f.serverKey)})
	})
	mux.HandleFunc("GET /v1/console/me/remote/pairings/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.keyIDs = append(f.keyIDs, r.Header.Get(protocol.HeaderDeviceKeyID))
		f.polls++
		s := f.statuses[len(f.statuses)-1]
		if f.polls <= len(f.statuses) {
			s = f.statuses[f.polls-1]
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"pairing": map[string]any{
			"device_id": r.PathValue("id"), "status": s, "pairing_version": 2}})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeConsole) pollCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.polls
}

func fastPairing(t *testing.T) {
	t.Helper()
	old := pairPollInterval
	pairPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { pairPollInterval = old })
}

func TestRemoteOnPairsThenTurnsRemoteOnInTheDaemon(t *testing.T) {
	fastPairing(t)
	console := newFakeConsole(t, "pending", "active")
	remoteCLIHome(t, console.srv.URL)
	withDeviceKey(t, "work", "k1")
	withRunningDaemon(t, stubConnected("web", "web.example.com"))

	_, stderr, err := runCLI(t, "remote", "on")
	if err != nil {
		t.Fatalf("remote on: %v\n%s", err, stderr)
	}
	for _, want := range []string{"https://work.example.com/console/remote/pair/rd_1", "ABCD-EFGH"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("remote on did not print %q:\n%s", want, stderr)
		}
	}
	console.mu.Lock()
	started, keyIDs, polls := console.started, console.keyIDs, console.polls
	console.mu.Unlock()
	pub, err := protocol.DecodeKey(started["remote_public_key"])
	if err != nil || len(pub) != ed25519.PublicKeySize || started["hostname"] == "" {
		t.Fatalf("pairing request = %+v", started)
	}
	for _, k := range keyIDs {
		if k != "k1" {
			t.Fatalf("a pairing request was signed by %q, not the device key", k)
		}
	}
	if polls != 2 {
		t.Fatalf("polled %d times, want until active (2)", polls)
	}
	p, err := remote.LoadPairing(deviceKeyDir(), console.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	priv, spub, err := p.Keys()
	if err != nil || p.DeviceID != "rd_1" || p.PairingVersion != 2 || p.DeviceKeyID != "k1" ||
		!spub.Equal(console.serverKey) || !bytes.Equal(priv.Public().(ed25519.PublicKey), pub) {
		t.Fatalf("pairing = %+v, %v", p, err)
	}
	st := remoteStatusOfServer(t, "work")
	if !st.Enabled || !st.Paired || st.DeviceID != "rd_1" {
		t.Fatalf("the daemon says %+v", st)
	}

	// Paired already: on again does not pair again.
	if _, _, err := runCLI(t, "remote", "on"); err != nil {
		t.Fatal(err)
	}
	console.mu.Lock()
	defer console.mu.Unlock()
	if console.polls != 2 {
		t.Fatal("a paired machine paired again")
	}
}

func remoteStatusOfServer(t *testing.T, server string) daemon.RemoteStatus {
	t.Helper()
	sock, _ := daemon.DefaultSocketPath()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := daemon.Connect(ctx, sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	all, err := c.Remote(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if s.Server == server {
			return s
		}
	}
	return daemon.RemoteStatus{Server: server}
}

func TestRemoteOnUsesTheLocalConfigsServerFirstAndServerOverrides(t *testing.T) {
	// RM-051: the effective default, the local config's currentServer first.
	fastPairing(t)
	work, proj := newFakeConsole(t, "active"), newFakeConsole(t, "active")
	remoteCLIHome(t, work.srv.URL)
	st, _ := config.Load()
	if err := st.AddServer(config.ServerEntry{Name: "proj", Host: proj.srv.URL}); err != nil {
		t.Fatal(err)
	}
	saveState(t, st)
	withDeviceKey(t, "work", "k1")
	withDeviceKey(t, "proj", "k2")
	dir := filepath.Join(t.TempDir(), "shop")
	if _, err := config.InitLocal(dir, config.LocalInit{Server: &config.ServerEntry{Name: "proj", Host: proj.srv.URL}}); err != nil {
		t.Fatal(err)
	}
	searchFrom(t, dir)
	withRunningDaemon(t, stubConnected("web", "web.example.com"))

	if _, _, err := runCLI(t, "remote", "on"); err != nil {
		t.Fatal(err)
	}
	if proj.pollCount() == 0 || work.pollCount() != 0 {
		t.Fatalf("paired with work %d, proj %d; want the service", work.pollCount(), proj.pollCount())
	}
	if _, _, err := runCLI(t, "remote", "on", "--server", "work"); err != nil {
		t.Fatal(err)
	}
	if work.pollCount() == 0 {
		t.Fatal("--server work did not pair with work")
	}
	if !remoteStatusOfServer(t, "proj").Enabled || !remoteStatusOfServer(t, "work").Enabled {
		t.Fatal("Remote is not on for both")
	}
}

func TestAPairingThatEndsUnconfirmedKeepsNothing(t *testing.T) {
	fastPairing(t)
	for _, tc := range []struct {
		status string
		code   int
	}{{"expired", exitcode.AuthFailed}, {"revoked", exitcode.AuthFailed}} {
		console := newFakeConsole(t, "pending", tc.status)
		remoteCLIHome(t, console.srv.URL)
		withDeviceKey(t, "work", "k1")
		_, _, err := runCLI(t, "remote", "on")
		assertExitCode(t, err, tc.code)
		if _, err := remote.LoadPairing(deviceKeyDir(), console.srv.URL); !errors.Is(err, remote.ErrNotPaired) {
			t.Fatalf("%s: a pairing was saved: %v", tc.status, err)
		}
	}
	// An account Remote is not allowed for is refused at the start (RM-010).
	console := newFakeConsole(t, "active")
	console.refuse = http.StatusForbidden
	remoteCLIHome(t, console.srv.URL)
	withDeviceKey(t, "work", "k1")
	_, _, err := runCLI(t, "remote", "on")
	assertExitCode(t, err, exitcode.AuthFailed)
	if !strings.Contains(err.Error(), "not allowed") {
		t.Errorf("err = %v, want the server's sentence", err)
	}
}

func TestCtrlCDuringPairingCancelsAndKeepsNothing(t *testing.T) {
	fastPairing(t)
	console := newFakeConsole(t, "pending")
	remoteCLIHome(t, console.srv.URL)
	withDeviceKey(t, "work", "k1")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for {
			console.mu.Lock()
			n := console.polls
			console.mu.Unlock()
			if n >= 2 {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	root := New()
	t.Cleanup(func() { setResolvedLang("") })
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"remote", "on"})
	err := root.ExecuteContext(ctx)
	assertExitCode(t, err, exitcode.SIGINT)
	if _, err := remote.LoadPairing(deviceKeyDir(), console.srv.URL); !errors.Is(err, remote.ErrNotPaired) {
		t.Fatalf("a cancelled pairing was saved: %v", err)
	}
}

func TestRemoteOnWithNoServerAsksWhichWhereSomebodyCan(t *testing.T) {
	// CD-126: with no --server and no current server, the run asks for one,
	// as connect does; here it goes on with home and stops at the login.
	remoteCLIHome(t, "https://work.example.com")
	withHome(t)
	st, _ := config.Load()
	st.CurrentServer = ""
	saveState(t, st)
	out, err := runCmdWithInput(t, "1\n", "--interactive", "remote", "on")
	if !strings.Contains(out, "1) home") || !strings.Contains(out, "2) work") {
		t.Fatalf("the servers were not offered:\n%s", out)
	}
	assertExitCode(t, err, exitcode.AuthFailed)
	if err == nil || !strings.Contains(err.Error(), "qalum login home") {
		t.Fatalf("err = %v, want it to have gone on with home", err)
	}
}

func TestRemoteOnWithoutALoginSaysToLogIn(t *testing.T) {
	remoteCLIHome(t, "https://work.example.com")
	_, _, err := runCLI(t, "remote", "on")
	assertExitCode(t, err, exitcode.AuthFailed)
	if !strings.Contains(err.Error(), "qalum login work") {
		t.Errorf("err = %v", err)
	}
}

// --- off and status (RM-053) -------------------------------------------------------

func TestRemoteOffWithNoDaemonIsWrittenToTheStateFile(t *testing.T) {
	remoteCLIHome(t, "https://work.example.com")
	if err := daemon.SetRemoteEnabled("work", true); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := runCLI(t, "remote", "off")
	if err != nil {
		t.Fatalf("off: %v\n%s", err, stderr)
	}
	if on, ok := daemon.SavedRemote()["work"]; !ok || on {
		t.Fatalf("saved = %v %v, want off", on, ok)
	}
	if !strings.Contains(stderr, "no daemon is running") {
		t.Errorf("off did not say no daemon was running:\n%s", stderr)
	}
}

func TestRemoteOffWithADaemonTurnsItOffThere(t *testing.T) {
	fastPairing(t)
	console := newFakeConsole(t, "active")
	remoteCLIHome(t, console.srv.URL)
	withDeviceKey(t, "work", "k1")
	withRunningDaemon(t, stubConnected("web", "web.example.com"))
	if _, _, err := runCLI(t, "remote", "on"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, "remote", "off", "--server", "work"); err != nil {
		t.Fatal(err)
	}
	st := remoteStatusOfServer(t, "work")
	if st.Enabled || !st.Paired {
		t.Fatalf("status = %+v, want off and still paired", st)
	}
	if daemon.SavedRemote()["work"] {
		t.Fatal("the state file still says on")
	}
}

func TestRemoteStatusShowsPairingStateAndConnections(t *testing.T) {
	port := remoteCLIHome(t, "https://work.example.com")
	st, _ := config.Load()
	st.Connections["api"] = config.ConnectionEntry{Name: "api", App: "api", ServicePort: port}
	saveState(t, st)
	if _, _, err := runCLI(t, "remote", "disallow", "api"); err != nil {
		t.Fatal(err)
	}
	localShop(t, "site", port)
	if _, _, err := runCLI(t, "remote", "allow", "site", "--yes"); err != nil {
		t.Fatal(err)
	}
	if err := daemon.SetRemoteEnabled("work", true); err != nil {
		t.Fatal(err)
	}
	stdout, _, err := runCLI(t, "remote", "status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		DaemonRunning bool `json:"daemon_running"`
		Servers       []struct {
			Server      string `json:"server"`
			Enabled     bool   `json:"enabled"`
			Paired      bool   `json:"paired"`
			State       string `json:"state"`
			Connections []struct {
				Name   string `json:"name"`
				Scope  string `json:"scope"`
				Status string `json:"status"`
				Target string `json:"target"`
			} `json:"connections"`
		} `json:"servers"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, stdout)
	}
	if got.DaemonRunning || len(got.Servers) != 1 {
		t.Fatalf("status = %+v", got)
	}
	s := got.Servers[0]
	if s.Server != "work" || !s.Enabled || s.Paired || s.State != daemon.RemoteStateNotRunning || len(s.Connections) != 3 {
		t.Fatalf("work = %+v", s)
	}
	want := map[string]string{"api": "excluded", "web": "allowed", "site": "allowed"}
	for _, c := range s.Connections {
		if want[c.Name] != c.Status || !strings.HasPrefix(c.Target, "127.0.0.1:") {
			t.Errorf("%s = %+v, want %s", c.Name, c, want[c.Name])
		}
	}
	text, _, err := runCLI(t, "remote", "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"work", "not paired", "allowed: web", "excluded: api", "allowed: site"} {
		if !strings.Contains(text, want) {
			t.Errorf("status lacks %q:\n%s", want, text)
		}
	}
	isolatedHome(t)
	text, _, _ = runCLI(t, "remote", "status")
	if !strings.Contains(text, "not set up") {
		t.Errorf("an empty home = %q", text)
	}
}

// --- admin (RM-063) ------------------------------------------------------------------

func TestTheAdminRemoteCommandsReachTheirRoutes(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"admin", "remote", "default"}, "GET /v1/console/admin/remote/policy "},
		{[]string{"admin", "remote", "default", "allow"}, `PUT /v1/console/admin/remote/policy {"default":"allow"}`},
		{[]string{"admin", "remote", "default", "deny", "--force"}, `PUT /v1/console/admin/remote/policy {"default":"deny"}`},
		{[]string{"admin", "user", "remote", "u1", "follow"}, `PUT /v1/console/admin/users/u1/remote {"access":"follow"}`},
		{[]string{"admin", "user", "remote", "u1", "deny", "--force"}, `PUT /v1/console/admin/users/u1/remote {"access":"deny"}`},
		{[]string{"admin", "remote", "devices", "--seen-before", "2026-11-01T00:00:00Z"},
			"GET /v1/console/admin/remote/devices?limit=200&seen_before=2026-11-01T00%3A00%3A00Z "},
		{[]string{"admin", "remote", "revoke", "rd_1", "--force"}, "DELETE /v1/console/admin/remote/devices/rd_1 "},
	} {
		isolatedHome(t)
		got := recordingAdminServer(t)
		if _, _, err := runCLI(t, append(tc.args, "--server", "work")...); err != nil {
			t.Errorf("%v: %v", tc.args, err)
			continue
		}
		if len(*got) != 1 || (*got)[0] != tc.want {
			t.Errorf("%v sent %v, want %q", tc.args, *got, tc.want)
		}
	}
}

func TestDenyingRemoteIsConfirmedAndABadValueIsNotSent(t *testing.T) {
	// RM-002: deny revokes pairings, so it is confirmed like the other
	// commands that cut somebody off.
	isolatedHome(t)
	got := recordingAdminServer(t)
	for _, args := range [][]string{
		{"admin", "remote", "default", "deny"},
		{"admin", "user", "remote", "u1", "deny"},
		{"admin", "remote", "revoke", "rd_1"},
	} {
		_, _, err := runCLI(t, append(args, "--server", "work")...)
		var refused *interactive.DestructiveWithoutForceError
		if !errors.As(err, &refused) {
			t.Errorf("%v: err = %v, want the CD-032 refusal", args, err)
		}
	}
	for _, args := range [][]string{
		{"admin", "remote", "default", "maybe"},
		{"admin", "user", "remote", "u1", "sometimes"},
	} {
		_, _, err := runCLI(t, append(args, "--server", "work")...)
		assertExitCode(t, err, exitcode.UsageConfigError)
	}
	if len(*got) != 0 {
		t.Fatalf("sent %v", *got)
	}
}
