package daemon

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
)

// These drive the daemon's handler in process, with no socket and no
// server: what each config endpoint writes, and what it refuses.

func apiDaemon(t *testing.T) *Daemon {
	t.Helper()
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	d, err := New(Config{SocketPath: "unused"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func call(t *testing.T, d *Daemon, method, path, body string) (int, []byte) {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	r.Host = APIHost
	w := httptest.NewRecorder()
	d.handler().ServeHTTP(w, r)
	return w.Code, w.Body.Bytes()
}

func apiRefusal(t *testing.T, body []byte) APIError {
	t.Helper()
	var e APIError
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("not an APIError: %s", body)
	}
	return e
}

func TestServersAreAddedChangedChosenAndRemovedThroughTheAPI(t *testing.T) {
	d := apiDaemon(t)
	code, body := call(t, d, "POST", "/v1.1/servers", `{"name":"work","host":"Work.Example.com"}`)
	var info ServerInfo
	_ = json.Unmarshal(body, &info)
	if code != http.StatusCreated || info.Name != "work" || info.Host != "https://work.example.com" || info.DeviceKey != DeviceKeyNone {
		t.Fatalf("add = %d %s", code, body)
	}
	for _, tc := range []struct {
		body   string
		status int
		code   string
	}{
		{`{"name":"work","host":"other.example.com"}`, 409, ErrorServerExists},
		{`{"name":"again","host":"https://work.example.com/"}`, 409, ErrorServerHostTaken},
		{`{"name":"bad","host":"ftp://x"}`, 400, ErrorBadRequest},
		{`{"name":"","host":"x.example.com"}`, 400, ErrorBadRequest},
		{`{"name":"has space","host":"y.example.com"}`, 400, ErrorBadRequest},
	} {
		code, body := call(t, d, "POST", "/v1.1/servers", tc.body)
		if e := apiRefusal(t, body); code != tc.status || e.Code != tc.code || e.ExitCode != 2 {
			t.Errorf("add %s = %d %s, want %d %s", tc.body, code, body, tc.status, tc.code)
		}
	}
	if code, body := call(t, d, "PATCH", "/v1.1/servers/work", `{"host":"http://127.0.0.1:8080"}`); code != 200 ||
		!bytes.Contains(body, []byte(`"host":"http://127.0.0.1:8080"`)) {
		t.Fatalf("modify = %d %s", code, body)
	}
	if code, body := call(t, d, "PATCH", "/v1.1/servers/nope", `{"host":"z.example.com"}`); code != 404 || apiRefusal(t, body).Code != ErrorServerNotFound {
		t.Fatalf("modify missing = %d %s", code, body)
	}
	if code, body := call(t, d, "PUT", "/v1.1/current-server", `{"server":"http://127.0.0.1:8080/"}`); code != 200 ||
		!bytes.Contains(body, []byte(`"current":true`)) {
		t.Fatalf("use by address = %d %s", code, body)
	}
	if code, body := call(t, d, "PUT", "/v1.1/current-server", `{"server":"nope"}`); code != 404 || apiRefusal(t, body).Code != ErrorServerNotFound {
		t.Fatalf("use missing = %d %s", code, body)
	}
	if code, body := call(t, d, "GET", "/v1.1/servers/work", ""); code != 200 || !bytes.Contains(body, []byte(`"current":true`)) {
		t.Fatalf("get = %d %s", code, body)
	}
	if code, _ := call(t, d, "DELETE", "/v1.1/servers/work", ""); code != http.StatusNoContent {
		t.Fatalf("remove = %d", code)
	}
	st, _ := config.Load()
	if len(st.Servers) != 0 || st.CurrentServer != "" {
		t.Fatalf("after remove: %+v", st)
	}
	if code, body := call(t, d, "DELETE", "/v1.1/servers/work", ""); code != 404 || apiRefusal(t, body).Code != ErrorServerNotFound {
		t.Fatalf("remove again = %d %s", code, body)
	}
	if code, body := call(t, d, "GET", "/v1.1/servers/work", ""); code != 404 || apiRefusal(t, body).Code != ErrorServerNotFound {
		t.Fatalf("get removed = %d %s", code, body)
	}
}

func TestAConnectionTakesTheDefaultsConfigConnectionAddGives(t *testing.T) {
	d := apiDaemon(t)
	code, body := call(t, d, "POST", "/v1.1/connections", `{"name":"web","app":"shop","service_port":3000}`)
	if code != http.StatusCreated {
		t.Fatalf("add = %d %s", code, body)
	}
	st, _ := config.Load()
	c := st.Connections["web"]
	want := config.ConnectionEntry{Name: "web", App: "shop", ServiceHost: "127.0.0.1", ServicePort: 3000,
		ServiceProtocol: "http", ServiceSNI: "localhost", RandomFallback: "reject"}
	if c != want {
		t.Fatalf("saved %+v\nwant  %+v", c, want)
	}
	var got Connection
	_ = json.Unmarshal(body, &got)
	if got.ServiceHost != "127.0.0.1" || got.ServiceProtocol != "http" || got.ServiceSNI != "localhost" {
		t.Fatalf("answer = %s", body)
	}
}

func TestConnectionsAreRefusedAsTheCLIRefusesThem(t *testing.T) {
	d := apiDaemon(t)
	if code, _ := call(t, d, "POST", "/v1.1/connections", `{"name":"web","service_port":3000}`); code != 201 {
		t.Fatal("seed")
	}
	for _, tc := range []struct {
		body   string
		status int
		code   string
	}{
		{`{"name":"web","service_port":3000}`, 409, ErrorConnectionExists},
		{`{"name":"","service_port":3000}`, 400, ErrorBadRequest},
		{`{"name":"p","service_port":0}`, 400, ErrorBadRequest},
		{`{"name":"p","service_port":70000}`, 400, ErrorBadRequest},
		{`{"name":"p","service_port":80,"service_protocol":"ftp"}`, 400, ErrorBadRequest},
		{`{"name":"p","service_port":80,"restart":"sometimes"}`, 400, ErrorBadRequest},
		{`{"name":"p","service_port":80,"inspect_max_mb":-1}`, 400, ErrorBadRequest},
		{`{"name":"p","service_port":`, 400, ErrorBadRequest},
	} {
		code, body := call(t, d, "POST", "/v1.1/connections", tc.body)
		if e := apiRefusal(t, body); code != tc.status || e.Code != tc.code {
			t.Errorf("add %s = %d %s, want %d %s", tc.body, code, body, tc.status, tc.code)
		}
	}
	st, _ := config.Load()
	if len(st.Connections) != 1 {
		t.Fatalf("a refused connection was saved: %+v", st.Connections)
	}
}

func TestPutReplacesWhatTheAPICoversAndKeepsTheRest(t *testing.T) {
	d := apiDaemon(t)
	if err := config.Update(func(s *config.State) error {
		return s.AddConnection(config.ConnectionEntry{Name: "web", App: "old", ServicePort: 3000,
			RandomFallback: "accept", Inspect: true, Restart: config.RestartAlways})
	}); err != nil {
		t.Fatal(err)
	}
	code, body := call(t, d, "PUT", "/v1.1/connections/web",
		`{"app":"new","service_port":4000,"restart":"unless-stopped","inspect_max_entries":5}`)
	if code != 200 {
		t.Fatalf("put = %d %s", code, body)
	}
	st, _ := config.Load()
	c := st.Connections["web"]
	if c.App != "new" || c.ServicePort != 4000 || c.Restart != config.RestartUnlessStopped || c.InspectMaxEntries != 5 ||
		c.Inspect || c.RandomFallback != "accept" || c.ServiceHost != "127.0.0.1" {
		t.Fatalf("after put: %+v", c)
	}
	var got Connection
	_ = json.Unmarshal(body, &got)
	if !got.AcceptRandom || got.Restart != "unless-stopped" || got.InspectMaxEntries != 5 {
		t.Fatalf("answer = %s", body)
	}
	if code, body := call(t, d, "PUT", "/v1.1/connections/web", `{"name":"other","service_port":1}`); code != 400 || apiRefusal(t, body).Code != ErrorBadRequest {
		t.Fatalf("rename = %d %s", code, body)
	}
	if code, body := call(t, d, "PUT", "/v1.1/connections/nope", `{"service_port":1}`); code != 404 || apiRefusal(t, body).Code != ErrorConnectionNotFound {
		t.Fatalf("put missing = %d %s", code, body)
	}
	if code, body := call(t, d, "GET", "/v1.1/connections/web", ""); code != 200 || !bytes.Contains(body, []byte(`"app":"new"`)) {
		t.Fatalf("get = %d %s", code, body)
	}
	if code, _ := call(t, d, "DELETE", "/v1.1/connections/web", ""); code != 204 {
		t.Fatalf("delete = %d", code)
	}
	if code, body := call(t, d, "DELETE", "/v1.1/connections/web", ""); code != 404 || apiRefusal(t, body).Code != ErrorConnectionNotFound {
		t.Fatalf("delete again = %d %s", code, body)
	}
	if code, body := call(t, d, "GET", "/v1.1/connections/web", ""); code != 404 || apiRefusal(t, body).Code != ErrorConnectionNotFound {
		t.Fatalf("get removed = %d %s", code, body)
	}
}

func TestAnUnreadableConfigIsAnErrorNotAnEmptyConfigWrittenOver(t *testing.T) {
	d := apiDaemon(t)
	home, _ := config.Home()
	if err := config.Save(config.DefaultState()); err != nil {
		t.Fatal(err)
	}
	bad := []byte("{{{")
	if err := os.WriteFile(filepath.Join(home, config.FileName), bad, 0o600); err != nil {
		t.Fatal(err)
	}
	code, body := call(t, d, "POST", "/v1.1/servers", `{"name":"work","host":"work.example.com"}`)
	if code != 500 || apiRefusal(t, body).Code != ErrorConfig {
		t.Fatalf("add over a corrupt config = %d %s", code, body)
	}
}

// Each change is announced once on /events, whoever made it: the daemon at
// once after its own write, a change written without it (the CLI, a person)
// when the watch next looks.
func TestConfigChangesAreAnnouncedOnceWhoeverMadeThem(t *testing.T) {
	d := apiDaemon(t)
	sub := d.events.subscribe()
	defer d.events.unsubscribe(sub)
	drain := func() []Event {
		var out []Event
		for {
			select {
			case e := <-sub.ch:
				out = append(out, e)
			default:
				return out
			}
		}
	}

	call(t, d, "POST", "/v1.1/servers", `{"name":"work","host":"work.example.com"}`)
	got := drain()
	if len(got) != 2 || got[0].Type != EventTypeConfig || got[0].Resource != ResourceServers ||
		got[1].Type != EventTypeCredentials {
		// A new server is a new (empty) row of /credentials too.
		t.Fatalf("after POST /servers: %+v", got)
	}
	d.watch.check()
	if again := drain(); len(again) != 0 {
		t.Fatalf("announced twice: %+v", again)
	}

	// The CLI writes the config itself (D2).
	if err := config.Update(func(s *config.State) error {
		return s.AddConnection(config.ConnectionEntry{Name: "web", ServicePort: 3000})
	}); err != nil {
		t.Fatal(err)
	}
	d.watch.check()
	got = drain()
	if len(got) != 1 || got[0].Type != EventTypeConfig || got[0].Action != EventChanged || got[0].Resource != ResourceConnections {
		t.Fatalf("after a change made without the daemon: %+v", got)
	}

	if code, _ := call(t, d, "PUT", "/v1.1/current-server", `{"server":"work"}`); code != 200 {
		t.Fatal("use")
	}
	if got := drain(); len(got) != 1 || got[0].Resource != ResourceServers {
		t.Fatalf("after PUT /current-server: %+v", got)
	}
}

func TestDiagnosticsAreDoctorsChecksTheDaemonCanMake(t *testing.T) {
	d := apiDaemon(t)
	if err := config.Save(config.DefaultState()); err != nil {
		t.Fatal(err)
	}
	code, body := call(t, d, "GET", "/v1.1/diagnostics", "")
	var rows []DiagnosticResult
	if err := json.Unmarshal(body, &rows); code != 200 || err != nil {
		t.Fatalf("diagnostics = %d %s", code, body)
	}
	var checks []string
	for _, r := range rows {
		checks = append(checks, r.Check+"="+r.Status)
	}
	if strings.Join(checks, ",") != "config_home=ok,state_file=ok,daemon=ok" {
		t.Fatalf("checks = %v", checks)
	}
}

func TestTheBootDaemonNeverCountsDown(t *testing.T) {
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	d, err := New(Config{SocketPath: "unused", NoIdleShutdown: true})
	if err != nil {
		t.Fatal(err)
	}
	d.armIdle()
	if d.idlePausedBy() != IdlePausedDisabled || d.IdleCountdown() != -1 || d.status().IdlePaused != IdlePausedDisabled {
		t.Fatalf("idle = %q %v", d.idlePausedBy(), d.IdleCountdown())
	}
}

func TestQalumHostNeverMovesTheEndpoint(t *testing.T) {
	// QALUM_HOST is only the server an API key belongs to (AUTH-092). The
	// daemon serves its local owner, one per config home, so the config home
	// alone decides the endpoint: whatever QALUM_HOST holds, endpoint-shaped
	// or not, the answer is the same and is not an error.
	t.Setenv("QALUM_CONFIG_HOME", testConfigHome("home-host"))
	t.Setenv("QALUM_HOST", "")
	want, err := DefaultSocketPath()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{
		"https://qalum.example",
		"unix:///tmp/elsewhere.sock",
		"unix://relative/d.sock",
		"npipe:////./pipe/my-daemon",
	} {
		t.Setenv("QALUM_HOST", v)
		got, err := DefaultSocketPath()
		if err != nil || got != want {
			t.Errorf("QALUM_HOST=%s: endpoint = %q %v, want %q", v, got, err, want)
		}
	}
}

func TestTheDefaultEndpointIsDerivedFromTheConfigHome(t *testing.T) {
	t.Setenv("QALUM_CONFIG_HOME", testConfigHome("home-a"))
	p, err := DefaultSocketPath()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		scope, _ := SocketScope()
		if p != `\\.\pipe\qalum-daemon-`+scope || len(scope) != 8 {
			t.Fatalf("pipe = %q", p)
		}
		return
	}
	if p != testConfigHome("home-a")+"/run/daemon.sock" {
		t.Fatalf("socket = %q", p)
	}
	t.Setenv("QALUM_CONFIG_HOME", "/"+strings.Repeat("deep/", 30))
	if _, err := DefaultSocketPath(); err == nil || !strings.Contains(err.Error(), "QALUM_CONFIG_HOME") {
		t.Fatalf("an overlong socket path = %v, want an error suggesting a shorter QALUM_CONFIG_HOME", err)
	}
}
