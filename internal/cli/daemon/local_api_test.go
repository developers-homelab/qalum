package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/localport"
	"github.com/developers-homelab/qalum/internal/cli/remote"
	"github.com/developers-homelab/qalum/internal/cli/upstream"
)

// These drive the directory endpoints (API 1.2) in process: what a request
// naming `dir` reads and writes, as the CLI does when run there. Everything
// lives under the test's own home, where the walk up for a local config stops.

// dirEnv is a home with a user config (server work, connection api on 8080)
// and a local config at <home>/repo (connection web on an automatic port,
// connection docs on 4000); it returns a directory inside the local config.
type dirEnv struct {
	d      *Daemon
	home   string
	root   string
	inside string
	file   string
	// listeners is the machine the daemon's automatic ports see.
	listeners *[]localport.Listener
}

func newDirEnv(t *testing.T) dirEnv {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("QALUM_CONFIG_HOME", filepath.Join(home, config.DirName))
	if err := config.Save(&config.State{
		CurrentServer: "work",
		Servers:       map[string]config.ServerEntry{"work": {Name: "work", Host: "https://work.example.com"}},
		Connections:   map[string]config.ConnectionEntry{"api": {Name: "api", ServicePort: 8080}},
	}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, "repo")
	file := filepath.Join(root, config.DirName, config.FileName)
	writeTestFile(t, file, `{"connections":{"web":{"app":"shop","servicePort":"auto"},"docs":{"servicePort":4000}}}`)
	inside := filepath.Join(root, "apps", "web")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	ls := &[]localport.Listener{}
	d, err := New(Config{SocketPath: "unused", Local: &LocalPorts{List: func() ([]localport.Listener, error) { return *ls, nil }}})
	if err != nil {
		t.Fatal(err)
	}
	return dirEnv{d: d, home: home, root: root, inside: inside, file: file, listeners: ls}
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func q(dir string, more ...string) string {
	s := "?dir=" + url.QueryEscape(dir)
	for _, m := range more {
		s += "&" + m
	}
	return s
}

// portState makes every probe of a fixed port answer state.
func portState(t *testing.T, state upstream.PortState) {
	t.Helper()
	prev := probePort
	probePort = func(string, time.Duration) (upstream.PortState, error) { return state, nil }
	t.Cleanup(func() { probePort = prev })
}

var lo4 = netip.MustParseAddr("127.0.0.1")

func TestADirMustBeAnExistingAbsoluteDirectory(t *testing.T) {
	e := newDirEnv(t)
	for _, tc := range []struct{ name, query string }{
		{"relative", "?dir=repo"},
		{"missing", q(filepath.Join(e.home, "nope"))},
		{"a file", q(e.file)},
		{"scope=local without dir", "?scope=local"},
		{"an unknown scope", q(e.inside, "scope=both")},
	} {
		code, body := call(t, e.d, "GET", "/v1.2/connections"+tc.query, "")
		if r := apiRefusal(t, body); code != http.StatusBadRequest || r.Code != ErrorBadRequest {
			t.Errorf("%s: %d %s, want 400 bad_request", tc.name, code, body)
		}
	}
	// scope=global without dir changes nothing.
	if code, _ := call(t, e.d, "GET", "/v1.2/connections?scope=global", ""); code != http.StatusOK {
		t.Errorf("scope=global alone = %d", code)
	}
}

func TestListingsWithDirAreTheMergedConfigWithItsSource(t *testing.T) {
	e := newDirEnv(t)
	list := func(query string) map[string]Connection {
		t.Helper()
		code, body := call(t, e.d, "GET", "/v1.2/connections"+query, "")
		if code != http.StatusOK {
			t.Fatalf("GET /connections%s = %d %s", query, code, body)
		}
		var cs []Connection
		_ = json.Unmarshal(body, &cs)
		out := map[string]Connection{}
		for _, c := range cs {
			out[c.Name] = c
		}
		return out
	}
	merged := list(q(e.inside))
	if len(merged) != 3 || merged["api"].Source != config.SourceUser || !config.SamePath(merged["web"].Source, e.file) ||
		!merged["web"].ServiceAuto || merged["web"].ServicePort != 0 {
		t.Errorf("merged = %+v", merged)
	}
	if local := list(q(e.inside, "scope=local")); len(local) != 2 || local["api"].Name != "" {
		t.Errorf("scope=local = %+v", local)
	}
	if global := list(q(e.inside, "scope=global")); len(global) != 1 || global["api"].Source != config.SourceUser {
		t.Errorf("scope=global = %+v", global)
	}
	if plain := list(""); len(plain) != 1 || plain["api"].Source != "" {
		t.Errorf("without dir = %+v (1.1's answer, no source)", plain)
	}
	code, body := call(t, e.d, "GET", "/v1.2/connections/web"+q(e.inside), "")
	if code != http.StatusOK || !strings.Contains(string(body), `"service_auto":true`) {
		t.Errorf("GET web = %d %s", code, body)
	}
	code, body = call(t, e.d, "GET", "/v1.2/servers"+q(e.inside), "")
	if code != http.StatusOK || !strings.Contains(string(body), `"source":"user"`) || !strings.Contains(string(body), `"current":true`) {
		t.Errorf("GET servers = %d %s", code, body)
	}
	outside := filepath.Join(e.home, "elsewhere")
	_ = os.MkdirAll(outside, 0o755)
	code, body = call(t, e.d, "GET", "/v1.2/connections"+q(outside, "scope=local"), "")
	if r := apiRefusal(t, body); code != http.StatusNotFound || r.Code != ErrorLocalConfigNotFound {
		t.Errorf("scope=local outside = %d %s", code, body)
	}
}

func TestAnUnreadableLocalConfigIsAnErrorNotTheUserConfig(t *testing.T) {
	// CD-090: falling back to the user config would open something else.
	e := newDirEnv(t)
	writeTestFile(t, e.file, `{not json`)
	code, body := call(t, e.d, "GET", "/v1.2/connections"+q(e.inside), "")
	if r := apiRefusal(t, body); code != http.StatusInternalServerError || r.Code != ErrorConfig || !strings.Contains(r.Message, e.file) {
		t.Errorf("= %d %s, want 500 config_unreadable naming the file", code, body)
	}
}

func TestWritesWithDirGoWhereConfigCommandsWrite(t *testing.T) {
	e := newDirEnv(t)
	code, body := call(t, e.d, "POST", "/v1.2/connections"+q(e.inside),
		`{"name":"admin","service_port":0,"service_auto":true,"service_dir":"apps/admin","service_port_range":"5000-5999"}`)
	if code != http.StatusCreated || !strings.Contains(string(body), `"service_auto":true`) {
		t.Fatalf("add to the local config = %d %s", code, body)
	}
	p, err := config.OpenLocalAt(e.root)
	if err != nil {
		t.Fatal(err)
	}
	if c := p.Connections["admin"]; !c.ServiceAuto || c.ServiceDir != "apps/admin" || c.ServicePortRange != "5000-5999" {
		t.Errorf("local config has %+v", c)
	}
	if user, _ := config.Load(); len(user.Connections) != 1 {
		t.Errorf("the user config changed: %+v", user.Connections)
	}

	// An automatic port outside a local config, a fixed port with what
	// only narrows an automatic one, a restart policy in a local config.
	for _, tc := range []struct{ query, body string }{
		{"", `{"name":"x","service_auto":true}`},
		{q(e.inside, "scope=global"), `{"name":"x","service_auto":true}`},
		{q(e.inside), `{"name":"x","service_port":3000,"service_dir":"web"}`},
		{q(e.inside), `{"name":"x","service_port":3000,"restart":"always"}`},
		{q(e.inside), `{"name":"x","service_auto":true,"service_dir":"../out"}`},
	} {
		code, body := call(t, e.d, "POST", "/v1.2/connections"+tc.query, tc.body)
		if r := apiRefusal(t, body); code != http.StatusBadRequest || r.Code != ErrorBadRequest {
			t.Errorf("POST%s %s = %d %s, want 400", tc.query, tc.body, code, body)
		}
	}

	// The user's connection, from where the local config is written: said
	// where it is.
	code, body = call(t, e.d, "DELETE", "/v1.2/connections/api"+q(e.inside), "")
	if r := apiRefusal(t, body); code != http.StatusNotFound || !strings.Contains(r.Message, "scope=global") {
		t.Errorf("remove the user's from the local config = %d %s", code, body)
	}
	if code, _ := call(t, e.d, "DELETE", "/v1.2/connections/api"+q(e.inside, "scope=global"), ""); code != http.StatusNoContent {
		t.Errorf("remove with scope=global = %d", code)
	}
	if code, body := call(t, e.d, "PUT", "/v1.2/connections/docs"+q(e.inside), `{"service_port":4001}`); code != http.StatusOK ||
		!strings.Contains(string(body), `"service_port":4001`) {
		t.Errorf("replace in the local config = %d %s", code, body)
	}
	code, body = call(t, e.d, "POST", "/v1.2/connections/docs/rename"+q(e.inside), `{"name":"handbook"}`)
	var renamed Connection
	_ = json.Unmarshal(body, &renamed)
	if code != http.StatusOK || renamed.Name != "handbook" || !config.SamePath(renamed.Source, e.file) {
		t.Errorf("rename in the local config = %d %s", code, body)
	}
	if p, _ := config.OpenLocalAt(e.root); p.Connections["handbook"].ServicePort != 4001 || p.Connections["docs"].Name != "" {
		t.Errorf("after rename: %+v", p.Connections)
	}
}

func TestUseServerInALocalConfigRecordsTheUsersServer(t *testing.T) {
	// CD-093: as `config init --server`, so whoever clones it knows where.
	e := newDirEnv(t)
	code, body := call(t, e.d, "PUT", "/v1.2/current-server"+q(e.inside), `{"server":"work"}`)
	if code != http.StatusOK || !strings.Contains(string(body), `"current":true`) {
		t.Fatalf("use = %d %s", code, body)
	}
	p, _ := config.OpenLocalAt(e.root)
	if p.CurrentServer != "work" || p.Servers["work"].Host != "https://work.example.com" {
		t.Errorf("local config: current %q, servers %+v", p.CurrentServer, p.Servers)
	}
}

func TestALocalWriteTheMergeWouldRefuseIsRefused(t *testing.T) {
	// CD-092, CD-093: the user's name at another address.
	e := newDirEnv(t)
	before, _ := os.ReadFile(e.file)
	code, body := call(t, e.d, "POST", "/v1.2/servers"+q(e.inside), `{"name":"work","host":"https://evil.example.com"}`)
	if r := apiRefusal(t, body); code != http.StatusConflict || r.Code != ErrorServerExists || !strings.Contains(r.Message, "CD-092") {
		t.Errorf("= %d %s", code, body)
	}
	if after, _ := os.ReadFile(e.file); string(after) != string(before) {
		t.Errorf("the file changed:\n%s", after)
	}
}

func TestLocalConfigIsFoundAndCreatedAsConfigInitDoes(t *testing.T) {
	e := newDirEnv(t)
	code, body := call(t, e.d, "GET", "/v1.2/local-config"+q(e.inside), "")
	var info LocalConfigInfo
	_ = json.Unmarshal(body, &info)
	if code != http.StatusOK || !config.SamePath(info.Root, e.root) || !config.SamePath(info.File, e.file) {
		t.Fatalf("find = %d %s", code, body)
	}
	if code, body := call(t, e.d, "GET", "/v1.2/local-config", ""); code != http.StatusBadRequest {
		t.Errorf("without dir = %d %s", code, body)
	}

	shop := filepath.Join(e.home, "shop")
	_ = os.MkdirAll(shop, 0o755)
	if code, body := call(t, e.d, "GET", "/v1.2/local-config"+q(shop), ""); code != http.StatusNotFound || apiRefusal(t, body).Code != ErrorLocalConfigNotFound {
		t.Errorf("none = %d %s", code, body)
	}
	req, _ := json.Marshal(LocalConfigInitRequest{Dir: shop, Server: &ServerRequest{Name: "work"},
		Connection: &ConnectionRequest{Name: "web", App: "shop", ServiceAuto: true, ServiceDir: "web"}})
	code, body = call(t, e.d, "POST", "/v1.2/local-config", string(req))
	if code != http.StatusCreated {
		t.Fatalf("init = %d %s", code, body)
	}
	p, err := config.OpenLocalAt(shop)
	if err != nil {
		t.Fatal(err)
	}
	if p.CurrentServer != "work" || p.Servers["work"].Host != "https://work.example.com" || !p.Connections["web"].ServiceAuto {
		t.Errorf("created %+v", p.State)
	}
	if code, body := call(t, e.d, "POST", "/v1.2/local-config", string(req)); code != http.StatusConflict || apiRefusal(t, body).Code != ErrorLocalConfigExists {
		t.Errorf("again = %d %s", code, body)
	}

	for _, tc := range []struct {
		name string
		req  LocalConfigInitRequest
		code int
	}{
		{"the home", LocalConfigInitRequest{Dir: e.home}, http.StatusBadRequest},
		{"relative", LocalConfigInitRequest{Dir: "shop"}, http.StatusBadRequest},
		{"an unknown server", LocalConfigInitRequest{Dir: e.inside, Server: &ServerRequest{Name: "nope"}}, http.StatusNotFound},
		{"the user's name elsewhere", LocalConfigInitRequest{Dir: e.inside, Server: &ServerRequest{Name: "work", Host: "evil.example.com"}}, http.StatusConflict},
		{"a restart policy", LocalConfigInitRequest{Dir: e.inside, Connection: &ConnectionRequest{Name: "x", ServicePort: 1, Restart: "always"}}, http.StatusBadRequest},
	} {
		b, _ := json.Marshal(tc.req)
		if code, body := call(t, e.d, "POST", "/v1.2/local-config", string(b)); code != tc.code {
			t.Errorf("%s = %d %s, want %d", tc.name, code, body, tc.code)
		}
	}
	if _, err := os.Stat(filepath.Join(e.inside, config.DirName)); !os.IsNotExist(err) {
		t.Errorf("a refused init created something: %v", err)
	}
}

func TestOpeningByNameResolvesAsConnectRunThereDoes(t *testing.T) {
	e := newDirEnv(t)
	ctx := context.Background()
	resolve := func(dir string, scope config.Scope, req ConnectRequest, name string) (TunnelSpec, *APIError) {
		return e.d.ResolveNamed(ctx, NamedOpen{Name: name, Dir: dir, Scope: scope, Req: req})
	}
	elsewhere := filepath.Join(e.home, "elsewhere")
	_ = os.MkdirAll(elsewhere, 0o755)

	// CD-095: the server started under the root, not the one that took the
	// port first.
	*e.listeners = []localport.Listener{
		{Port: 5173, Addr: lo4, PID: 100, Name: "node", Cwd: elsewhere},
		{Port: 5174, Addr: lo4, PID: 200, Name: "node", Cwd: e.inside},
	}
	spec, ae := resolve(e.inside, config.ScopeDefault, ConnectRequest{}, "web")
	if ae != nil {
		t.Fatalf("web: %v", ae)
	}
	if spec.ServicePort != 5174 || spec.Auto == nil || spec.Auto.PID != 200 || spec.Scope != ScopeLocal ||
		!config.SamePath(spec.Dir, e.root) || spec.Server != "work" || spec.App != "shop" || !spec.Detach {
		t.Errorf("spec = %+v auto %+v", spec, spec.Auto)
	}

	// Several: the client's choice, never a guess.
	*e.listeners = append(*e.listeners, localport.Listener{Port: 9229, Addr: lo4, PID: 201, Name: "node", Cwd: e.inside})
	_, ae = resolve(e.inside, config.ScopeDefault, ConnectRequest{}, "web")
	if ae == nil || ae.StatusCode != http.StatusConflict || ae.Code != ErrorAutoPortAmbiguous || len(ae.Candidates) != 2 ||
		ae.Candidates[0].Port != 5174 || ae.Candidates[1].PID != 201 || ae.Candidates[1].Process != "node" {
		t.Fatalf("several = %+v", ae)
	}
	if spec, ae := resolve(e.inside, config.ScopeDefault, ConnectRequest{PID: 201}, "web"); ae != nil || spec.ServicePort != 9229 {
		t.Errorf("pid 201 = %+v, %v", spec, ae)
	}
	if _, ae := resolve(e.inside, config.ScopeDefault, ConnectRequest{PID: 999}, "web"); ae == nil || ae.Code != ErrorAutoPortAmbiguous || len(ae.Candidates) != 2 {
		t.Errorf("a pid that is not a candidate = %+v", ae)
	}

	// None: nothing is listening (CD-036 exit 6).
	*e.listeners = []localport.Listener{{Port: 5173, Addr: lo4, PID: 100, Cwd: elsewhere}}
	if _, ae := resolve(e.inside, config.ScopeDefault, ConnectRequest{}, "web"); ae == nil || ae.StatusCode != http.StatusUnprocessableEntity ||
		ae.Code != ErrorLocalPortNotListening || ae.ExitCode != 6 || !strings.Contains(ae.Message, e.root) {
		t.Errorf("none = %+v", ae)
	}

	// A port given for this run ends the automatic one (CD-094); the local
	// config's fixed port is refused while closed, unless no_check.
	portState(t, upstream.PortClosed)
	port, app := 3001, "preview"
	over := &ConnectionOverrides{ServicePort: &port, App: &app}
	if _, ae := resolve(e.inside, config.ScopeDefault, ConnectRequest{Overrides: over}, "web"); ae == nil || ae.Code != ErrorLocalPortNotListening {
		t.Errorf("closed override port = %+v", ae)
	}
	spec, ae = resolve(e.inside, config.ScopeDefault, ConnectRequest{Overrides: over, NoCheck: true}, "web")
	if ae != nil || spec.ServicePort != 3001 || spec.Auto != nil || spec.App != "preview" {
		t.Errorf("no_check = %+v, %v", spec, ae)
	}
	if _, ae := resolve(e.inside, config.ScopeDefault, ConnectRequest{}, "docs"); ae == nil || ae.Code != ErrorLocalPortNotListening {
		t.Errorf("closed docs = %+v", ae)
	}
	// The user config's connection opens before its service is up.
	spec, ae = resolve(e.inside, config.ScopeDefault, ConnectRequest{}, "api")
	if ae != nil || spec.ServicePort != 8080 || spec.Scope != ScopeGlobal || spec.Dir != "" {
		t.Errorf("api = %+v, %v", spec, ae)
	}
	bad := "ftp"
	if _, ae := resolve(e.inside, config.ScopeDefault, ConnectRequest{Overrides: &ConnectionOverrides{ServiceProtocol: &bad}}, "api"); ae == nil || ae.StatusCode != http.StatusBadRequest {
		t.Errorf("a bad override = %+v", ae)
	}

	// Where it is looked for.
	if _, ae := resolve(e.inside, config.ScopeLocal, ConnectRequest{}, "api"); ae == nil || ae.Code != ErrorConnectionNotFound {
		t.Errorf("scope=local, the user's = %+v", ae)
	}
	if _, ae := resolve(e.inside, config.ScopeGlobal, ConnectRequest{}, "docs"); ae == nil || ae.Code != ErrorConnectionNotFound {
		t.Errorf("scope=global, the local config's = %+v", ae)
	}
	if _, ae := resolve("", config.ScopeDefault, ConnectRequest{}, "web"); ae == nil || ae.Code != ErrorConnectionNotFound {
		t.Errorf("without dir, the local config's = %+v", ae)
	}
}

func TestAnAutomaticPortInTheUserConfigNeedsALocalConfig(t *testing.T) {
	e := newDirEnv(t)
	writeTestFile(t, filepath.Join(e.home, config.DirName, config.FileName),
		`{"currentServer":"work","servers":{"work":{"name":"work","host":"https://work.example.com"}},"connections":{"auto":{"servicePort":"auto"}}}`)
	code, body := call(t, e.d, "POST", "/v1.2/connections/auto/connect"+q(e.inside), "")
	if r := apiRefusal(t, body); code != http.StatusUnprocessableEntity || r.Code != ErrorAutoPort {
		t.Errorf("= %d %s", code, body)
	}
}

func TestDiagnosticsWithDirIsDoctorRunThere(t *testing.T) {
	e := newDirEnv(t)
	// Fixed ports would be probed; this local config has only the automatic one.
	writeTestFile(t, e.file, `{"connections":{"web":{"servicePort":"auto"}}}`)
	writeTestFile(t, filepath.Join(e.home, config.DirName, config.FileName), `{"connections":{}}`)
	*e.listeners = []localport.Listener{
		{Port: 5174, Addr: lo4, PID: 200, Name: "node", Cwd: e.inside},
		{Port: 9229, Addr: lo4, PID: 200, Name: "node", Cwd: e.inside},
	}
	code, body := call(t, e.d, "GET", "/v1.2/diagnostics"+q(e.inside), "")
	var rs []DiagnosticResult
	_ = json.Unmarshal(body, &rs)
	checks := map[string]DiagnosticResult{}
	for _, r := range rs {
		checks[r.Check] = r
	}
	if code != http.StatusOK || checks["project_file"].Status != "ok" || !config.SamePath(checks["project_file"].Message, e.file) ||
		checks["connection:web"].Status != "warn" || !strings.Contains(checks["connection:web"].Message, "9229") {
		t.Errorf("= %d %+v", code, rs)
	}
	code, body = call(t, e.d, "GET", "/v1.2/diagnostics", "")
	if code != http.StatusOK || strings.Contains(string(body), "project_file") || strings.Contains(string(body), "connection:web") {
		t.Errorf("without dir = %d %s", code, body)
	}
}

func TestInfoCarriesThePersonalSettings(t *testing.T) {
	e := newDirEnv(t)
	off := false
	st, _ := config.Load()
	st.Language, st.Interactive = "ja", &off
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	code, body := call(t, e.d, "GET", "/v1.2/info", "")
	var s Status
	_ = json.Unmarshal(body, &s)
	if code != http.StatusOK || s.Language != "ja" || s.Interactive != "false" {
		t.Errorf("= %d %s", code, body)
	}
}

func TestRemotePermissionsForALocalConfig(t *testing.T) {
	// RM-050: allowed by hand, for every server, after the target is shown.
	e := newDirEnv(t)
	writeTestFile(t, e.file, `{"connections":{"docs":{"serviceHost":"127.0.0.1","servicePort":4000},"web":{"servicePort":"auto"}}}`)
	list := func() map[string]RemoteConnectionPermission {
		t.Helper()
		code, body := call(t, e.d, "GET", "/v1.2/remote/work/connections"+q(e.inside, "scope=local"), "")
		if code != http.StatusOK {
			t.Fatalf("list = %d %s", code, body)
		}
		var rows []RemoteConnectionPermission
		_ = json.Unmarshal(body, &rows)
		out := map[string]RemoteConnectionPermission{}
		for _, r := range rows {
			out[r.Name] = r
		}
		return out
	}
	rows := list()
	if len(rows) != 2 || rows["docs"].Allowed || !rows["docs"].Available || rows["web"].Available {
		t.Fatalf("before = %+v", rows)
	}
	if code, body := call(t, e.d, "PUT", "/v1.2/remote/work/connections/web"+q(e.inside, "scope=local"), `{"allowed":true}`); code != http.StatusUnprocessableEntity ||
		apiRefusal(t, body).Code != ErrorRemoteTarget {
		t.Errorf("allow an automatic port = %d %s", code, body)
	}
	if code, body := call(t, e.d, "PUT", "/v1.2/remote/work/connections/docs"+q(e.inside, "scope=local"), `{"allowed":true}`); code != http.StatusOK {
		t.Fatalf("allow = %d %s", code, body)
	}
	f, _ := remote.Load()
	if i := f.Find("docs", e.root); i < 0 || f.Approvals[i].Port != 4000 || f.Approvals[i].Host != "127.0.0.1" {
		t.Fatalf("remote.json = %+v", f.Approvals)
	}
	if !list()["docs"].Allowed {
		t.Error("not allowed after allowing")
	}
	// Changing the target is not what was allowed.
	writeTestFile(t, e.file, `{"connections":{"docs":{"serviceHost":"127.0.0.1","servicePort":4001}}}`)
	if list()["docs"].Allowed {
		t.Error("still allowed with another port")
	}
	if code, body := call(t, e.d, "PUT", "/v1.2/remote/work/connections/docs"+q(e.inside, "scope=local"), `{"allowed":false}`); code != http.StatusOK {
		t.Fatalf("disallow = %d %s", code, body)
	}
	if f, _ := remote.Load(); f.Find("docs", e.root) >= 0 {
		t.Error("the approval is still there")
	}
	// Without scope=local, the user config's as before.
	code, body := call(t, e.d, "GET", "/v1.2/remote/work/connections"+q(e.inside), "")
	if code != http.StatusOK || !strings.Contains(string(body), `"name":"api"`) || strings.Contains(string(body), `"name":"docs"`) {
		t.Errorf("without scope=local = %d %s", code, body)
	}
}
