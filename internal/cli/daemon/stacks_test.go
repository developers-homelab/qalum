package daemon

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/localport"
	"github.com/developers-homelab/qalum/internal/cli/remote"
	"github.com/developers-homelab/qalum/internal/cli/stack"
	"github.com/developers-homelab/qalum/internal/cli/upstream"
)

// These drive the stack endpoints (API 1.2, ST-) in process. Tunnels are
// started by a stand-in that dials nothing and settles at once, in the state
// a test asks for; the daemon's own checks -- the file, the server and its
// key, ports, names -- are the real ones.

const shopStack = `name: shop
connections:
  web:
    app: shop
    servicePort: 8081
    dependsOn: [api]
  api:
    app: shop-api
    servicePort: 8080
  debug:
    app: shop-debug
    servicePort: 9229
    profiles: [debug]
`

type stackEnv struct {
	d    *Daemon
	home string
	repo string
	file string
	// opened is every spec the stand-in started, in order; fail names the
	// connections whose tunnel settles failed.
	mu     sync.Mutex
	opened []TunnelSpec
	fail   map[string]bool
	// listeners is the machine automatic ports see.
	listeners *[]localport.Listener
}

func newStackEnv(t *testing.T, body string) *stackEnv {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("QALUM_CONFIG_HOME", filepath.Join(home, config.DirName))
	if err := config.Save(&config.State{
		CurrentServer: "work",
		Servers:       map[string]config.ServerEntry{"work": {Name: "work", Host: "https://work.example.com"}},
	}); err != nil {
		t.Fatal(err)
	}
	approvedKey(t, devicekey.NewStore(credential.KeyDir()), "work", "k1")
	repo := filepath.Join(home, "shop")
	file := filepath.Join(repo, stack.FileName)
	writeTestFile(t, file, body)
	if err := os.MkdirAll(filepath.Join(repo, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	ls := &[]localport.Listener{}
	d, err := New(Config{SocketPath: "unused", Local: &LocalPorts{List: func() ([]localport.Listener, error) { return *ls, nil }}})
	if err != nil {
		t.Fatal(err)
	}
	e := &stackEnv{d: d, home: home, repo: repo, file: file, fail: map[string]bool{}, listeners: ls}
	d.stackOpen = e.open
	portState(t, upstream.PortListening)
	return e
}

// open is the stand-in for register: a tunnel that is connected (or failed)
// the moment it exists, and is done when it is closed.
func (e *stackEnv) open(spec TunnelSpec) (*tunnel, *APIError) {
	t := newTunnel(spec)
	var once sync.Once
	t.cancel = func() { once.Do(func() { close(t.done) }) }
	if e.fail[spec.StackConnection] {
		t.state, t.reason, t.exitCode = StateFailed, "the server refused the name", 5
		t.cancel()
	} else {
		t.state, t.allocated, t.public = StateConnected, spec.App, "https://"+spec.App+".example.com"
	}
	t.settle()
	e.d.mu.Lock()
	e.d.tunnels[spec.Name] = t
	e.d.mu.Unlock()
	e.mu.Lock()
	e.opened = append(e.opened, spec)
	e.mu.Unlock()
	return t, nil
}

func (e *stackEnv) openedNames() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, len(e.opened))
	for i, s := range e.opened {
		out[i] = s.Name
	}
	return strings.Join(out, ",")
}

func (e *stackEnv) add(t *testing.T) StackInfo {
	t.Helper()
	code, body := call(t, e.d, "POST", "/v1.2/stacks", jsonBody(t, StackRequest{Dir: filepath.Join(e.repo, "web")}))
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("POST /stacks = %d %s", code, body)
	}
	return stackOf(t, body)
}

func (e *stackEnv) up(t *testing.T, req StackUpRequest) (int, []byte) {
	t.Helper()
	return call(t, e.d, "POST", "/v1.2/stacks/shop/up", jsonBody(t, req))
}

func jsonBody(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func stackOf(t *testing.T, body []byte) StackInfo {
	t.Helper()
	var s StackInfo
	if err := json.Unmarshal(body, &s); err != nil {
		t.Fatalf("not a StackInfo: %s", body)
	}
	return s
}

func states(s StackInfo) string {
	out := make([]string, len(s.Connections))
	for i, c := range s.Connections {
		out[i] = c.Name + "=" + c.State
	}
	return strings.Join(out, ",")
}

// ST-002, ST-010: added from a directory below the file, recorded once, and
// said on /events.
func TestAStackIsAddedFromItsDirectoryRecordedOnceAndAnnounced(t *testing.T) {
	e := newStackEnv(t, shopStack)
	sub := e.d.events.subscribe()
	defer e.d.events.unsubscribe(sub)

	code, body := call(t, e.d, "POST", "/v1.2/stacks", jsonBody(t, StackRequest{Dir: filepath.Join(e.repo, "web")}))
	s := stackOf(t, body)
	if code != http.StatusCreated || s.Name != "shop" || s.File != e.file || s.Dir != e.repo {
		t.Fatalf("add = %d %s", code, body)
	}
	if got := states(s); got != "api=closed,debug=closed,web=closed" {
		t.Fatalf("connections = %s, want dependency order", got)
	}
	if c := s.Connections[2]; c.TunnelName != "shop-web" || c.App != "shop" || c.ServicePort != 8081 || strings.Join(c.DependsOn, ",") != "api" {
		t.Fatalf("web = %+v", c)
	}
	select {
	case ev := <-sub.ch:
		if ev.Type != EventTypeConfig || ev.Resource != ResourceStacks {
			t.Fatalf("event = %+v", ev)
		}
	default:
		t.Fatal("no stacks event")
	}
	reg, err := stack.LoadRegistry(filepath.Join(e.home, config.DirName, stack.RegistryFileName))
	if err != nil || len(reg) != 1 || reg[0] != (stack.Entry{Name: "shop", File: e.file, Dir: e.repo}) {
		t.Fatalf("stacks.json = %+v, %v", reg, err)
	}

	code, body = call(t, e.d, "POST", "/v1.2/stacks", jsonBody(t, StackRequest{File: e.file}))
	if code != http.StatusOK || stackOf(t, body).Name != "shop" {
		t.Fatalf("the same file again = %d %s", code, body)
	}
	code, body = call(t, e.d, "GET", "/v1.2/stacks", "")
	var list []StackInfo
	_ = json.Unmarshal(body, &list)
	if code != http.StatusOK || len(list) != 1 {
		t.Fatalf("GET /stacks = %d %s", code, body)
	}
}

func TestADryRunRecordsNothing(t *testing.T) {
	e := newStackEnv(t, shopStack)
	code, body := call(t, e.d, "POST", "/v1.2/stacks?dry_run=true", jsonBody(t, StackRequest{File: e.file}))
	if code != http.StatusOK || stackOf(t, body).Name != "shop" {
		t.Fatalf("dry run = %d %s", code, body)
	}
	code, body = call(t, e.d, "GET", "/v1.2/stacks", "")
	if code != http.StatusOK || strings.TrimSpace(string(body)) != "[]" {
		t.Fatalf("after a dry run GET /stacks = %d %s", code, body)
	}
}

func TestAddingIsRefusedForWhatIsNotAStack(t *testing.T) {
	e := newStackEnv(t, shopStack)
	e.add(t)
	other := filepath.Join(e.home, "other", stack.FileName)
	writeTestFile(t, other, "name: shop\nconnections:\n  a:\n    servicePort: 1\n")
	bad := filepath.Join(e.home, "bad", stack.FileName)
	writeTestFile(t, bad, "name: bad\nconnections:\n  a:\n    servicePort: 1\n    detach: true\n")
	conflict := filepath.Join(e.home, "conflict", stack.FileName)
	writeTestFile(t, conflict, "servers:\n  work:\n    host: elsewhere.example.com\nconnections:\n  a:\n    servicePort: 1\n")
	for _, tc := range []struct {
		name   string
		req    StackRequest
		status int
		code   string
		says   string
	}{
		{"a name another file has", StackRequest{File: other}, http.StatusConflict, ErrorStackExists, e.file},
		{"an invalid file", StackRequest{File: bad}, http.StatusBadRequest, ErrorStackInvalid, bad + ":5:"},
		{"a server named as the user's at another address (CD-092)", StackRequest{File: conflict}, http.StatusBadRequest, ErrorStackInvalid, "elsewhere"},
		{"no file", StackRequest{File: filepath.Join(e.home, "none.yaml")}, http.StatusNotFound, ErrorStackFileNotFound, "none.yaml"},
		{"no file from a directory up", StackRequest{Dir: e.home}, http.StatusNotFound, ErrorStackFileNotFound, stack.FileName},
		{"a relative file", StackRequest{File: "qalum-compose.yaml"}, http.StatusBadRequest, ErrorBadRequest, "absolute"},
		{"both", StackRequest{File: e.file, Dir: e.repo}, http.StatusBadRequest, ErrorBadRequest, "not both"},
		{"neither", StackRequest{}, http.StatusBadRequest, ErrorBadRequest, ""},
	} {
		code, body := call(t, e.d, "POST", "/v1.2/stacks", jsonBody(t, tc.req))
		r := apiRefusal(t, body)
		if code != tc.status || r.Code != tc.code || !strings.Contains(r.Message, tc.says) {
			t.Errorf("%s: %d %s", tc.name, code, body)
		}
	}
}

// ST-020, ST-030: in dependency order, the default set, each tunnel named
// and marked as the stack's; one already running is left alone.
func TestUpOpensInDependencyOrderAndLeavesRunningOnesAlone(t *testing.T) {
	e := newStackEnv(t, shopStack)
	e.add(t)
	code, body := e.up(t, StackUpRequest{})
	s := stackOf(t, body)
	if code != http.StatusOK || states(s) != "api=connected,debug=closed,web=connected" {
		t.Fatalf("up = %d %s", code, body)
	}
	if got := e.openedNames(); got != "shop-api,shop-web" {
		t.Fatalf("opened %s", got)
	}
	spec := e.opened[1]
	if spec.Stack != "shop" || spec.StackConnection != "web" || spec.Dir != e.repo || spec.Scope != "" ||
		spec.Server != "work" || !spec.Detach || spec.Credential == nil || spec.Credential.Kind != CredentialStored {
		t.Fatalf("web's spec = %+v", spec)
	}
	if ti := s.Connections[2].Tunnel; ti == nil || ti.Stack != "shop" || ti.StackConnection != "web" || ti.Dir != e.repo {
		t.Fatalf("web's tunnel = %+v", ti)
	}

	code, body = e.up(t, StackUpRequest{Profiles: []string{"debug"}})
	if code != http.StatusOK || states(stackOf(t, body)) != "api=connected,debug=connected,web=connected" {
		t.Fatalf("up --profile debug = %d %s", code, body)
	}
	if got := e.openedNames(); got != "shop-api,shop-web,shop-debug" {
		t.Fatalf("opened %s, want only debug the second time", got)
	}
}

func TestUpOfNamedConnectionsOpensWhatTheyNeed(t *testing.T) {
	e := newStackEnv(t, shopStack)
	e.add(t)
	if code, body := e.up(t, StackUpRequest{Connections: []string{"web"}}); code != http.StatusOK {
		t.Fatalf("up web = %d %s", code, body)
	}
	if got := e.openedNames(); got != "shop-api,shop-web" {
		t.Fatalf("opened %s", got)
	}
	code, body := e.up(t, StackUpRequest{Connections: []string{"nope"}})
	if r := apiRefusal(t, body); code != http.StatusNotFound || r.Code != ErrorConnectionNotFound || r.Connection != "nope" {
		t.Fatalf("an unknown connection = %d %s", code, body)
	}
}

// ST-021: one that fails stops the run; what opened stays open.
func TestAFailedConnectionStopsTheRunAndKeepsWhatOpened(t *testing.T) {
	e := newStackEnv(t, shopStack)
	e.add(t)
	e.fail["api"] = true
	code, body := e.up(t, StackUpRequest{})
	if r := apiRefusal(t, body); code != http.StatusBadGateway || r.Code != ErrorNotConnected || r.Connection != "api" || r.ExitCode != 5 {
		t.Fatalf("up = %d %s", code, body)
	}
	if got := e.openedNames(); got != "shop-api" {
		t.Fatalf("opened %s, want nothing after api", got)
	}

	delete(e.fail, "api")
	e.fail["web"] = true
	code, body = e.up(t, StackUpRequest{})
	if r := apiRefusal(t, body); code != http.StatusBadGateway || r.Connection != "web" {
		t.Fatalf("up = %d %s", code, body)
	}
	code, body = call(t, e.d, "GET", "/v1.2/stacks/shop", "")
	if got := states(stackOf(t, body)); code != http.StatusOK || got != "api=connected,debug=closed,web=failed" {
		t.Fatalf("GET = %d %s", code, got)
	}
}

// ST-006: one server; one without an approved key is not_logged_in with
// the name and address to log in with, and nothing opens.
func TestUpOnAServerWithoutAKeyAsksForALoginWithItsNameAndAddress(t *testing.T) {
	e := newStackEnv(t, "name: shop\nservers:\n  staging:\n    host: staging.example.com\ncurrentServer: staging\n"+
		"connections:\n  api:\n    servicePort: 8080\n")
	e.add(t)
	code, body := e.up(t, StackUpRequest{})
	r := apiRefusal(t, body)
	if code != http.StatusUnauthorized || r.Code != ErrorNotLoggedIn || r.Server == nil ||
		r.Server.Name != "staging" || r.Server.Host != "https://staging.example.com" {
		t.Fatalf("up = %d %s", code, body)
	}
	// --server picks the user's server, which has a key.
	if code, body := e.up(t, StackUpRequest{Server: "work"}); code != http.StatusOK {
		t.Fatalf("up --server work = %d %s", code, body)
	}
	if e.opened[0].Server != "work" {
		t.Fatalf("opened on %q", e.opened[0].Server)
	}
	if code, body := e.up(t, StackUpRequest{Server: "nope", Connections: []string{"api"}}); code != http.StatusOK {
		// api is running as the stack's: nothing to open, no server needed.
		t.Fatalf("up of what runs = %d %s", code, body)
	}
}

// CD-092: a server of the file at an address the user saved under another
// name is the user's.
func TestAFileServerAtASavedAddressIsTheUsersServer(t *testing.T) {
	e := newStackEnv(t, "name: shop\nservers:\n  prod:\n    host: work.example.com\ncurrentServer: prod\n"+
		"connections:\n  api:\n    servicePort: 8080\n")
	e.add(t)
	if code, body := e.up(t, StackUpRequest{}); code != http.StatusOK || e.opened[0].Server != "work" {
		t.Fatalf("up = %d %s", code, body)
	}
}

// ST-007, ST-020: the checks of a local config's connection, each refusal
// naming the connection, before anything opens.
func TestUpRefusesAClosedPortAndAsksWhichAutomaticPortNamingTheConnection(t *testing.T) {
	e := newStackEnv(t, "name: shop\nconnections:\n  api:\n    servicePort: 8080\n  web:\n    servicePort: auto\n    serviceDir: web\n    dependsOn: [api]\n")
	e.add(t)
	web := filepath.Join(e.repo, "web")
	*e.listeners = []localport.Listener{
		{Port: 5173, Addr: lo4, PID: 100, Name: "node", Cwd: web},
		{Port: 5174, Addr: lo4, PID: 200, Name: "node", Cwd: web},
	}
	code, body := e.up(t, StackUpRequest{})
	r := apiRefusal(t, body)
	if code != http.StatusConflict || r.Code != ErrorAutoPortAmbiguous || r.Connection != "web" || len(r.Candidates) != 2 {
		t.Fatalf("several = %d %s", code, body)
	}
	if e.openedNames() != "" {
		t.Fatalf("opened %s before asking", e.openedNames())
	}
	code, body = e.up(t, StackUpRequest{Pids: map[string]int{"web": 200}})
	if code != http.StatusOK {
		t.Fatalf("with pids = %d %s", code, body)
	}
	if spec := e.opened[1]; spec.ServicePort != 5174 || spec.Auto == nil || spec.Auto.PID != 200 || spec.Auto.Dir != web {
		t.Fatalf("web's spec = %+v", spec)
	}

	e2 := newStackEnv(t, shopStack)
	e2.add(t)
	portState(t, upstream.PortClosed)
	code, body = e2.up(t, StackUpRequest{})
	if r := apiRefusal(t, body); code != http.StatusUnprocessableEntity || r.Code != ErrorLocalPortNotListening || r.Connection != "api" {
		t.Fatalf("closed = %d %s", code, body)
	}
}

// ST-030: a name held by another's tunnel is refused, saying whose.
func TestATunnelNameHeldElsewhereIsRefusedSayingWhose(t *testing.T) {
	e := newStackEnv(t, shopStack)
	e.add(t)
	other := newTunnel(TunnelSpec{Name: "shop-api", Server: "work", App: "x", ServicePort: 1})
	other.state = StateConnected
	e.d.tunnels["shop-api"] = other
	code, body := e.up(t, StackUpRequest{})
	r := apiRefusal(t, body)
	if code != http.StatusConflict || r.Code != ErrorAlreadyRunning || r.Connection != "api" || !strings.Contains(r.Message, "no stack") {
		t.Fatalf("up = %d %s", code, body)
	}
	other.spec.Stack, other.spec.StackConnection = "shop-web", "api"
	code, body = e.up(t, StackUpRequest{})
	if r := apiRefusal(t, body); code != http.StatusConflict || !strings.Contains(r.Message, `stack "shop-web"`) {
		t.Fatalf("up = %d %s", code, body)
	}
	if e.openedNames() != "" {
		t.Fatalf("opened %s", e.openedNames())
	}
}

// ST-011: the file is read again; a new name is refused until the stack is
// added again, and a file gone is a stack with an error.
func TestTheFileIsReadAgainOnEveryUse(t *testing.T) {
	e := newStackEnv(t, shopStack)
	e.add(t)
	writeTestFile(t, e.file, strings.Replace(shopStack, "name: shop", "name: store", 1))
	code, body := call(t, e.d, "GET", "/v1.2/stacks/shop", "")
	if s := stackOf(t, body); code != http.StatusOK || !strings.Contains(s.Error, `"store"`) {
		t.Fatalf("GET = %d %s", code, body)
	}
	code, body = e.up(t, StackUpRequest{})
	if r := apiRefusal(t, body); code != http.StatusConflict || r.Code != ErrorStackNameChanged {
		t.Fatalf("up = %d %s", code, body)
	}

	writeTestFile(t, e.file, shopStack)
	if code, _ := e.up(t, StackUpRequest{}); code != http.StatusOK {
		t.Fatalf("up = %d", code)
	}
	if err := os.Remove(e.file); err != nil {
		t.Fatal(err)
	}
	code, body = call(t, e.d, "GET", "/v1.2/stacks/shop", "")
	s := stackOf(t, body)
	if code != http.StatusOK || !strings.Contains(s.Error, "not there") || len(s.Connections) != 0 || len(s.Orphans) != 2 {
		t.Fatalf("GET with the file gone = %d %s", code, body)
	}
	code, body = e.up(t, StackUpRequest{})
	if r := apiRefusal(t, body); code != http.StatusNotFound || r.Code != ErrorStackFileNotFound {
		t.Fatalf("up = %d %s", code, body)
	}
	// Down has no order to follow: every tunnel of the stack closes.
	if code, _ := call(t, e.d, "POST", "/v1.2/stacks/shop/down", ""); code != http.StatusOK || len(e.d.snapshot()) != 0 {
		t.Fatalf("down = %d, tunnels %v", code, e.d.snapshot())
	}
}

// ST-023: in reverse order, whoever opened them; orphans stay unless asked.
func TestDownClosesInReverseOrderAndOrphansOnlyWhenAsked(t *testing.T) {
	e := newStackEnv(t, shopStack)
	e.add(t)
	if code, body := e.up(t, StackUpRequest{Profiles: []string{"debug"}}); code != http.StatusOK {
		t.Fatalf("up = %d %s", code, body)
	}
	// debug leaves the file: its tunnel is an orphan.
	writeTestFile(t, e.file, strings.Replace(shopStack, "  debug:\n    app: shop-debug\n    servicePort: 9229\n    profiles: [debug]\n", "", 1))
	code, body := call(t, e.d, "GET", "/v1.2/stacks/shop", "")
	s := stackOf(t, body)
	if code != http.StatusOK || len(s.Orphans) != 1 || s.Orphans[0].Name != "shop-debug" || s.Orphans[0].StackConnection != "debug" {
		t.Fatalf("orphans = %s", body)
	}

	sub := e.d.events.subscribe()
	defer e.d.events.unsubscribe(sub)
	code, body = call(t, e.d, "POST", "/v1.2/stacks/shop/down", "{}")
	s = stackOf(t, body)
	if code != http.StatusOK || states(s) != "api=closed,web=closed" || len(s.Orphans) != 1 {
		t.Fatalf("down = %d %s", code, body)
	}
	var removed []string
	for len(sub.ch) > 0 {
		if ev := <-sub.ch; ev.Action == EventRemoved {
			removed = append(removed, ev.Name)
		}
	}
	if strings.Join(removed, ",") != "shop-web,shop-api" {
		t.Fatalf("closed %v, want web before api", removed)
	}
	code, body = call(t, e.d, "POST", "/v1.2/stacks/shop/down", jsonBody(t, StackDownRequest{RemoveOrphans: true}))
	if s := stackOf(t, body); code != http.StatusOK || len(s.Orphans) != 0 || len(e.d.snapshot()) != 0 {
		t.Fatalf("down --remove-orphans = %d %s", code, body)
	}
}

func TestDownLeavesAnotherOwnersTunnelOfTheSameName(t *testing.T) {
	e := newStackEnv(t, shopStack)
	e.add(t)
	other := newTunnel(TunnelSpec{Name: "shop-api", Server: "work", App: "x", ServicePort: 1})
	other.state = StateConnected
	e.d.tunnels["shop-api"] = other
	if code, _ := call(t, e.d, "POST", "/v1.2/stacks/shop/down", ""); code != http.StatusOK {
		t.Fatalf("down = %d", code)
	}
	if e.d.tunnels["shop-api"] != other {
		t.Fatal("down closed a tunnel that is not the stack's")
	}
}

// ST-012: down, then forgotten; the file stays.
func TestRemovingAStackTakesItDownAndForgetsIt(t *testing.T) {
	e := newStackEnv(t, shopStack)
	e.add(t)
	if code, body := e.up(t, StackUpRequest{}); code != http.StatusOK {
		t.Fatalf("up = %d %s", code, body)
	}
	code, body := call(t, e.d, "DELETE", "/v1.2/stacks/shop", "")
	if s := stackOf(t, body); code != http.StatusOK || s.Name != "shop" || states(s) != "api=closed,debug=closed,web=closed" {
		t.Fatalf("DELETE = %d %s", code, body)
	}
	if len(e.d.snapshot()) != 0 {
		t.Fatalf("tunnels left: %v", e.d.snapshot())
	}
	if _, err := os.Stat(e.file); err != nil {
		t.Fatalf("the file was touched: %v", err)
	}
	for _, path := range []string{"/v1.2/stacks/shop", "/v1.2/stacks/shop/down"} {
		method := "GET"
		if strings.HasSuffix(path, "down") {
			method = "POST"
		}
		code, body := call(t, e.d, method, path, "")
		if r := apiRefusal(t, body); code != http.StatusNotFound || r.Code != ErrorStackNotFound {
			t.Errorf("%s %s = %d %s", method, path, code, body)
		}
	}
	if code, _ := call(t, e.d, "DELETE", "/v1.2/stacks/shop", ""); code != http.StatusNotFound {
		t.Fatalf("DELETE again = %d", code)
	}
}

// ST-031: Remote does not see a stack's tunnel, even one with the name and
// settings of a connection Remote may operate, so it can neither list nor
// close it.
func TestRemoteDoesNotSeeAStacksTunnel(t *testing.T) {
	d := apiDaemon(t)
	c := config.ConnectionEntry{Name: "shop-api", App: "shop-api", ServicePort: 8080}
	o := remote.Operable{ID: "c1", Name: "shop-api", Scope: "global",
		Resolved: &remote.Resolved{Connection: c, Settings: remote.Settings{Server: "work"}}}
	spec := TunnelSpec{Name: "shop-api", Server: "work", App: "shop-api", ServicePort: 8080}
	plain := newTunnel(spec)
	d.tunnels["shop-api"] = plain
	if d.tunnelFor(o) != plain {
		t.Fatal("the contrast fails: a plain tunnel of the connection is not found")
	}
	spec.Stack, spec.StackConnection = "shop", "api"
	d.tunnels["shop-api"] = newTunnel(spec)
	if got := d.tunnelFor(o); got != nil {
		t.Fatal("Remote found a stack's tunnel")
	}
}
