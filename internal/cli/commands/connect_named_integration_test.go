//go:build integration

package commands

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// `connect <name>` of a saved connection is opened by the daemon, by name,
// from the directory the command runs in (POST /connections/{name}/connect
// ?dir=): the tunnel says which config it came from, which only that path
// fills in. A quick start, or an API key from the environment, still sends
// the tunnel in full (POST /tunnels).

// namedConnectEnv is a running daemon, the server test with an approved
// key, and a local config at <home>/repo with the connection web.
func namedConnectEnv(t *testing.T) (sock, repo string, eff *config.Effective, srv config.ServerEntry) {
	t.Helper()
	repo = inLocal(t)
	sock = withRunningDaemon(t, stubConnected("web", "web.example.com"))
	if err := config.Save(&config.State{
		Servers:     map[string]config.ServerEntry{"test": {Name: "test", Host: "http://127.0.0.1:1"}},
		Connections: map[string]config.ConnectionEntry{"api": {Name: "api", App: "api", ServicePort: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	keys := devicekey.NewStore(deviceKeyDir())
	key, err := keys.Generate("test")
	if err != nil {
		t.Fatal(err)
	}
	key.KeyID = "test-key"
	if err := keys.Save(key); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(repo, config.DirName, config.FileName)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"currentServer":"test","connections":{"web":{"app":"web","servicePort":1}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	eff, err = config.LoadEffective()
	if err != nil {
		t.Fatal(err)
	}
	srv, _ = eff.FindServer("test")
	return sock, repo, eff, srv
}

func tunnelNamed(t *testing.T, sock, name string) daemon.TunnelInfo {
	t.Helper()
	c, err := daemon.Connect(context.Background(), sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	info, err := c.Tunnel(context.Background(), name)
	if err != nil {
		t.Fatalf("tunnel %s: %v", name, err)
	}
	return info
}

func TestConnectOpensALocalConfigsConnectionByNameThroughTheDaemon(t *testing.T) {
	sock, repo, eff, srv := namedConnectEnv(t)
	conn := eff.Connections["web"]
	cmd, _ := connectCmdFor(t, "", "--no-check")
	named := namedOpenFor(cmd, conn, eff, nil, true, true, true, nil, false)
	if code := runConnect(context.Background(), conn, srv, "", true, true, false, nil, "", nil, named); code != exitcode.Success {
		t.Fatalf("connect web = exit %d", code)
	}
	info := tunnelNamed(t, sock, "web")
	if info.Scope != daemon.ScopeLocal || !config.SamePath(info.Dir, repo) || info.Local != 1 || info.Requested != "web" {
		t.Errorf("web = %+v; want it opened by name from %s", info, repo)
	}

	// The user config's, by name too.
	api := eff.Connections["api"]
	named = namedOpenFor(cmd, api, eff, nil, true, true, false, nil, false)
	if code := runConnect(context.Background(), api, srv, "", true, true, false, nil, "", nil, named); code != exitcode.Success {
		t.Fatalf("connect api = exit %d", code)
	}
	if info := tunnelNamed(t, sock, "api"); info.Scope != daemon.ScopeGlobal || info.Dir != "" {
		t.Errorf("api = %+v", info)
	}
}

func TestConnectWithTheDaemonRefusingSaysWhatConnectWouldHave(t *testing.T) {
	// The daemon looks again; a closed port it finds (the CLI's own check
	// skipped here) is exit 6, as connect's own check says it.
	_, _, eff, srv := namedConnectEnv(t)
	conn := eff.Connections["web"]
	cmd, _ := connectCmdFor(t, "")
	named := namedOpenFor(cmd, conn, eff, nil, true, true, false, nil, false)
	if code := runConnect(context.Background(), conn, srv, "", true, true, false, nil, "", nil, named); code != exitcode.LocalPortNotListen {
		t.Fatalf("closed port = exit %d, want %d", code, exitcode.LocalPortNotListen)
	}
}

func TestAQuickStartStillSendsTheTunnelInFull(t *testing.T) {
	sock, _, eff, srv := namedConnectEnv(t)
	conn := config.ConnectionEntry{Name: "quick", App: "quick", ServicePort: 1}
	if code := runConnect(context.Background(), conn, srv, "", true, true, false, nil, "", nil, nil); code != exitcode.Success {
		t.Fatalf("quick = exit %d", code)
	}
	if info := tunnelNamed(t, sock, "quick"); info.Scope != "" {
		t.Errorf("quick = %+v; a quick start is not a saved connection", info)
	}
	_ = eff
}
