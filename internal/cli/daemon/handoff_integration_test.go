//go:build integration

package daemon

import (
	"errors"
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
)

// handoffHome is a logged-in config home without restart policies.
func handoffHome(t *testing.T) {
	t.Helper()
	dir := storedCredentialHome(t)
	approvedKey(t, devicekey.NewStore(dir), "work", "k1")
}

func saveAlways(t *testing.T, name string) {
	t.Helper()
	st, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	// The server a restart policy opens on when the connection never ran
	// from this machine: without one the policy cannot act, and the test
	// would pass whether the restart left fg alone or not.
	st.CurrentServer = "work"
	if err := st.AddConnection(config.ConnectionEntry{Name: name, App: name,
		ServicePort: 3001, ServiceProtocol: "http", Restart: config.RestartAlways}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
}

// streamEnd reads an attached stream to its end.
func streamEnd(t *testing.T, att *Attachment) ConnectEnd {
	t.Helper()
	for {
		m, err := att.Next()
		if err != nil {
			t.Fatalf("the stream ended without saying why: %v", err)
		}
		if m.End != nil {
			return *m.End
		}
	}
}

func TestADaemonRestartBringsBackWhatTheOldDaemonHeld(t *testing.T) {
	// CD-130: the detached tunnel with the stored key comes back on the next
	// daemon; the attached one is left to its client, even though a restart
	// policy names it; the one with an API key does not come back, and the
	// answer says why.
	handoffHome(t)
	_, sock := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com"), RestartSaved: true})
	c := dialTest(t, sock)
	mustOpen(t, c, stored(&TunnelSpec{Name: "web", Server: "work", App: "web", ServicePort: 3000, Detach: true}))
	_, att := openAttached(t, c, stored(&TunnelSpec{Name: "fg", Server: "work", App: "fg", ServicePort: 3001}))
	mustOpen(t, c, testSpec("ci"))
	saveAlways(t, "fg")

	res, handed, err := c.ShutdownForRestart(testCtx(t))
	if err != nil || !handed {
		t.Fatalf("shutdown for restart: handed %v, %v", handed, err)
	}
	want := ShutdownResult{Restored: []string{"web"}, Reattach: []string{"fg"},
		NotRestored: []ShutdownNotRestored{{Name: "ci", ReasonCode: NotRestoredToken}}}
	if !reflect.DeepEqual(res, want) {
		t.Fatalf("answer = %+v\nwant     %+v", res, want)
	}
	if end := streamEnd(t, att); !end.Shutdown || !end.Restarting {
		t.Fatalf("the attached stream ended with %+v, want shutdown and restarting", end)
	}

	_, sock2 := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com"), RestartSaved: true})
	c2 := dialTest(t, sock2)
	openedNames(t, c2, 1)
	time.Sleep(200 * time.Millisecond) // give a wrong reopen of fg the chance to happen
	got := openedNames(t, c2, 1)
	if !reflect.DeepEqual(got, []string{"web"}) {
		t.Fatalf("the new daemon opened %v, want [web]", got)
	}
	r := tunnels(t, c2)[0]
	if !r.Detached || r.Credential != CredentialDeviceKey || r.Requested != "web" || r.Server != "work" {
		t.Fatalf("web came back as %+v, want detached on work with the stored key, asking for web", r)
	}
	if h := loadState().Handoff; h != nil {
		t.Fatalf("the handoff was left behind after it was acted on: %+v", h)
	}

	// The attached client comes back with its own spec, and finds its name free.
	openAttached(t, c2, stored(&TunnelSpec{Name: "fg", Server: "work", App: "fg", ServicePort: 3001}))
}

func TestRestartRefusesToStopIfHandoffCannotBeWritten(t *testing.T) {
	handoffHome(t)
	_, sock := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com")})
	c := dialTest(t, sock)
	mustOpen(t, c, stored(&TunnelSpec{Name: "web", Server: "work", App: "web", ServicePort: 3000, Detach: true}))
	path, err := statePath()
	if err != nil {
		t.Fatal(err)
	}
	// A directory in place of the temporary file fails on Windows and Unix.
	if err := os.Mkdir(path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	_, _, err = c.ShutdownForRestart(testCtx(t))
	var api *APIError
	if !errors.As(err, &api) || api.StatusCode != http.StatusInternalServerError || api.Code != ErrorStateUnwritable {
		t.Fatalf("expected state_unwritable, got %v", err)
	}
	time.Sleep(150 * time.Millisecond) // past the delayed shutdown
	if info, err := c.Tunnel(testCtx(t), "web"); err != nil || info.State != StateConnected {
		t.Fatalf("web did not stay connected: %+v, %v", info, err)
	}
}

func TestADaemonStopHandsNothingOver(t *testing.T) {
	// Only a restart brings tunnels back; a stop is a stop, and the next
	// daemon opens what the restart policies say and nothing else (CD-121).
	handoffHome(t)
	_, sock := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com"), RestartSaved: true})
	c := dialTest(t, sock)
	mustOpen(t, c, stored(&TunnelSpec{Name: "web", Server: "work", App: "web", ServicePort: 3000, Detach: true}))
	_, att := openAttached(t, c, stored(&TunnelSpec{Name: "fg", Server: "work", App: "fg", ServicePort: 3001}))

	if err := c.Shutdown(testCtx(t)); err != nil {
		t.Fatal(err)
	}
	if end := streamEnd(t, att); !end.Shutdown || end.Restarting {
		t.Fatalf("the attached stream ended with %+v, want shutdown without restarting", end)
	}
	if h := loadState().Handoff; h != nil {
		t.Fatalf("a stop wrote a handoff: %+v", h)
	}

	_, sock2 := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com"), RestartSaved: true})
	c2 := dialTest(t, sock2)
	time.Sleep(200 * time.Millisecond) // give a wrong reopen the chance to happen
	if got := openedNames(t, c2, 0); len(got) != 0 {
		t.Fatalf("the daemon after a stop opened %v, want nothing", got)
	}
}
