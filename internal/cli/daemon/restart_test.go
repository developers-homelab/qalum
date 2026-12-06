//go:build integration

package daemon

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
)

// policyHome is a logged-in config home with three saved connections, one per
// restart policy.
func policyHome(t *testing.T) {
	t.Helper()
	dir := storedCredentialHome(t)
	approvedKey(t, devicekey.NewStore(dir), "work", "k1")
	st, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	st.CurrentServer = "work"
	for name, policy := range map[string]string{
		"always": config.RestartAlways, "unless": config.RestartUnlessStopped, "never": config.RestartNo,
	} {
		if err := st.AddConnection(config.ConnectionEntry{Name: name, App: name,
			ServicePort: 3000, ServiceProtocol: "http", Restart: policy}); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
}

// openedNames waits for the restart policies to have acted and lists what runs.
func openedNames(t *testing.T, c *Client, want int) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var names []string
		for _, r := range tunnels(t, c) {
			names = append(names, r.Name)
		}
		sort.Strings(names)
		if len(names) >= want || time.Now().After(deadline) {
			return names
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestADaemonStartingOpensWhatTheRestartPoliciesSay(t *testing.T) {
	// CD-121: always and unless-stopped come up with the daemon; no does not.
	policyHome(t)
	_, sock := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com"), RestartSaved: true})
	c := dialTest(t, sock)
	got := openedNames(t, c, 2)
	if len(got) != 2 || got[0] != "always" || got[1] != "unless" {
		t.Fatalf("opened %v, want [always unless]", got)
	}
	for _, r := range tunnels(t, c) {
		if !r.Detached || r.Credential != CredentialDeviceKey {
			t.Errorf("%s: detached %v credential %q, want detached with the stored key", r.Name, r.Detached, r.Credential)
		}
	}
}

func TestARestartPolicyBringsAConnectionBackOnTheServerItLastRanOn(t *testing.T) {
	// A connection names no server; the run does. A daemon starting brings
	// it back where it last ran from this machine, not wherever the current
	// server points by then -- and, never having run, on the current server.
	policyHome(t)
	st, _ := config.Load()
	if err := st.AddServer(config.ServerEntry{Name: "home", Host: "http://127.0.0.1:2"}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	approvedKey(t, devicekey.NewStore(credential.KeyDir()), "home", "k2")
	d, sock := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com"), RestartSaved: true})
	c := dialTest(t, sock)
	openedNames(t, c, 2)
	if _, err := c.CloseTunnel(testCtx(t), "always"); err != nil {
		t.Fatal(err)
	}
	mustOpen(t, c, stored(&TunnelSpec{Name: "always", Server: "home", ServicePort: 3000, Detach: true}))
	if got := loadState().LastServer["always"]; got != "home" {
		t.Fatalf("last server = %q, want home", got)
	}
	d.Stop()

	_, sock2 := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com"), RestartSaved: true})
	c2 := dialTest(t, sock2)
	openedNames(t, c2, 2)
	servers := map[string]string{}
	for _, r := range tunnels(t, c2) {
		servers[r.Name] = r.Server
	}
	if servers["always"] != "home" || servers["unless"] != "work" {
		t.Fatalf("servers = %v, want always back on home and unless on the current work", servers)
	}
}

func TestUnlessStoppedStaysClosedAfterTheUserDisconnectedIt(t *testing.T) {
	policyHome(t)
	d, sock := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com"), RestartSaved: true})
	c := dialTest(t, sock)
	openedNames(t, c, 2)
	for _, name := range []string{"always", "unless"} {
		if _, err := c.CloseTunnel(testCtx(t), name); err != nil {
			t.Fatal(err)
		}
	}
	if st := loadState(); st.Stopped["unless"].By != StoppedByUser || st.Stopped["always"].By != StoppedByUser {
		t.Fatalf("state = %+v, want both recorded as stopped by the user", st)
	}
	d.Stop()

	// The next daemon: always comes back anyway, unless-stopped does not.
	_, sock2 := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com"), RestartSaved: true})
	c2 := dialTest(t, sock2)
	got := openedNames(t, c2, 1)
	time.Sleep(200 * time.Millisecond) // give a wrong restart the chance to happen
	got = openedNames(t, c2, 1)
	if len(got) != 1 || got[0] != "always" {
		t.Fatalf("opened %v, want [always]", got)
	}

	// Connecting it again is what clears it.
	mustOpen(t, c2, stored(&TunnelSpec{Name: "unless", Server: "work", ServicePort: 3000, Detach: true}))
	if _, ok := loadState().Stopped["unless"]; ok {
		t.Fatal("connecting again left it recorded as stopped")
	}
}

func TestAConnectionTheServerClosedIsRecordedAsStoppedByTheServer(t *testing.T) {
	// Plan §3.10: closed from the console, or revoked, is not reconnected,
	// and unless-stopped keeps it closed across a daemon restart.
	policyHome(t)
	_, sock := startDaemon(t, Config{Dial: func(ctx context.Context, opts client.ConnectOptions) error {
		if opts.OnEstablished != nil {
			opts.OnEstablished(client.Established{Requested: opts.RequestedPrefix, Allocated: "x", PublicHost: "x.example.com"})
		}
		return client.ErrClosedByOwner
	}})
	c := dialTest(t, sock)
	openTunnel(t, c, stored(&TunnelSpec{Name: "unless", Server: "work", ServicePort: 3000, Detach: true}))
	deadline := time.Now().Add(5 * time.Second)
	for loadState().Stopped["unless"].By != StoppedByServer {
		if time.Now().After(deadline) {
			t.Fatalf("state = %+v, want unless recorded as stopped by the server", loadState())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestLeavingAnAttachedConnectIsAStopByTheUser(t *testing.T) {
	policyHome(t)
	_, sock := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com")})
	c := dialTest(t, sock)
	_, att := openAttached(t, c, stored(&TunnelSpec{Name: "unless", Server: "work", ServicePort: 3000}))
	_ = att.Close()
	deadline := time.Now().Add(5 * time.Second)
	for loadState().Stopped["unless"].By != StoppedByUser {
		if time.Now().After(deadline) {
			t.Fatalf("state = %+v, want unless recorded as stopped by the user", loadState())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestOnlyConnectionsWithAPolicyAreRecorded(t *testing.T) {
	policyHome(t)
	_, sock := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com")})
	c := dialTest(t, sock)
	for _, name := range []string{"never", "adhoc"} {
		mustOpen(t, c, stored(&TunnelSpec{Name: name, Server: "work", ServicePort: 3000, Detach: true}))
		if _, err := c.CloseTunnel(testCtx(t), name); err != nil {
			t.Fatal(err)
		}
	}
	if st := loadState(); len(st.Stopped) != 0 {
		t.Fatalf("state = %+v, want nothing recorded", st)
	}
}
