//go:build integration

package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// withRunningDaemon starts a daemon on the socket this config home resolves
// to, so the commands under test reach it exactly as they would in use. The
// dialler is a stub: whether a WebSocket can be established is the client
// package's question, not this one's.
func withRunningDaemon(t *testing.T, dial func(context.Context, client.ConnectOptions) error) string {
	t.Helper()
	sock, err := daemon.DefaultSocketPath()
	if err != nil {
		t.Fatalf("DefaultSocketPath: %v", err)
	}
	d, err := daemon.New(daemon.Config{SocketPath: sock, IdleAfter: time.Hour, Dial: dial})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var runErr error
	go func() { defer close(done); runErr = d.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	// No deadline: how fast a daemon comes up depends on the machine, not on
	// qalum. It either answers or its Run returns and says why; a daemon
	// that does neither is a hang, which go test -timeout reports with every
	// goroutine's stack.
	for {
		select {
		case <-done:
			t.Fatalf("daemon on %s exited before answering: %v", sock, runErr)
		default:
		}
		c, err := daemon.Connect(context.Background(), sock)
		if err == nil {
			_ = c.Close()
			return sock
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// stubConnected stands in for a tunnel the server accepted.
func stubConnected(allocated, publicHost string) func(context.Context, client.ConnectOptions) error {
	return func(ctx context.Context, opts client.ConnectOptions) error {
		if opts.OnEstablished != nil {
			opts.OnEstablished(client.Established{
				Requested: opts.RequestedPrefix, Allocated: allocated, PublicHost: publicHost,
			})
		}
		<-ctx.Done()
		return ctx.Err()
	}
}

// openTunnel asks the running daemon for a tunnel, the way `connect` does.
func openTunnel(t *testing.T, sock, name, app string, port int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := daemon.Connect(ctx, sock)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close()
	// The tunnel presents the device key `login test` would have stored: the
	// stored credential, which the daemon looks up itself (CD-118).
	st, err := config.Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if _, ok := st.Servers["test"]; !ok {
		if err := st.AddServer(config.ServerEntry{Name: "test", Host: "http://127.0.0.1:1"}); err != nil {
			t.Fatalf("add server: %v", err)
		}
		if err := config.Save(st); err != nil {
			t.Fatalf("save config: %v", err)
		}
	}
	keys := devicekey.NewStore(deviceKeyDir())
	if k, err := keys.Load("test"); err != nil || k.KeyID == "" {
		key, err := keys.Generate("test")
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
		key.KeyID = "test-key"
		if err := keys.Save(key); err != nil {
			t.Fatalf("save key: %v", err)
		}
	}
	if _, _, err := c.OpenTunnel(ctx, daemon.TunnelSpec{
		Name: name, Server: "test",
		App: app, ServicePort: port,
		// Detached: an attached connect keeps its stream open for the life
		// of the tunnel, and this helper returns once it is open.
		Detach: true,
	}); err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
}

func TestPsListsWhatTheDaemonIsHolding(t *testing.T) {
	withTempConfig(t, func() {
		sock := withRunningDaemon(t, stubConnected("mytunnel", "mytunnel.tunnel.example.com"))
		openTunnel(t, sock, "mytunnel", "mytunnel", 3000)

		out := captureCmdOut(t, func() error { return runPs(context.Background(), true, false) })
		var rows []map[string]any
		if err := json.Unmarshal([]byte(out), &rows); err != nil {
			t.Fatalf("expected a JSON array: %v (got %s)", err, out)
		}
		if len(rows) != 1 {
			t.Fatalf("expected 1 row, got %d: %s", len(rows), out)
		}
		if rows[0]["name"] != "mytunnel" {
			t.Fatalf("expected name mytunnel, got %v", rows[0]["name"])
		}
		// CD-016 / invariant 7: REQUESTED and PUBLIC are separate fields, so a
		// substituted prefix cannot pass unnoticed.
		if _, ok := rows[0]["requested"]; !ok {
			t.Fatal("CD-016: 'requested' field missing")
		}
		if _, ok := rows[0]["public"]; !ok {
			t.Fatal("CD-016: 'public' field missing")
		}
		if rows[0]["state"] != "connected" {
			t.Fatalf("state = %v, want connected", rows[0]["state"])
		}
	})
}

func TestPsShowsASubstitutedPrefixInBothColumns(t *testing.T) {
	// Invariant 7: collapsing REQUESTED into PUBLIC would hide that `demo`
	// became `demo-2`, and the user is about to share that URL.
	withTempConfig(t, func() {
		sock := withRunningDaemon(t, stubConnected("demo-2", "demo-2.tunnel.example.com"))
		openTunnel(t, sock, "demo", "demo", 3000)

		out := captureCmdOut(t, func() error { return runPs(context.Background(), false, false) })
		if !strings.Contains(out, "demo") {
			t.Fatalf("ps output does not name the requested prefix: %s", out)
		}
		if !strings.Contains(out, "demo-2.tunnel.example.com") {
			t.Fatalf("ps output does not carry the public host: %s", out)
		}
	})
}

func TestPsShowsAFailedTunnelAsGoneAndStatesTheFix(t *testing.T) {
	// The server forgot this machine's key -- its database was wiped -- and
	// refused the reconnect. The row stays (CD-020: failed is terminal, and the
	// user is owed the reason), but it must not read as a tunnel: PUBLIC is
	// §6.1's em dash rather than a URL that now leads nowhere, and STATUS
	// states the corrective command (CD-021) rather than a reason cut off
	// before it reached the advice.
	withTempConfig(t, func() {
		refuse := make(chan struct{})
		sock := withRunningDaemon(t, func(ctx context.Context, opts client.ConnectOptions) error {
			if opts.OnEstablished != nil {
				opts.OnEstablished(client.Established{
					Requested: opts.RequestedPrefix, Allocated: "web", PublicHost: "web.tunnel.example.com",
				})
			}
			select {
			case <-refuse:
				return errors.New("client: could not get a challenge: 401 unauthorized: this device key is not registered")
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		openTunnel(t, sock, "web", "web", 3000)
		close(refuse)

		var rows []daemon.TunnelInfo
		deadline := time.Now().Add(5 * time.Second)
		for {
			var err error
			rows, _, err = psRows(context.Background())
			if err != nil {
				t.Fatalf("psRows: %v", err)
			}
			if len(rows) == 1 && rows[0].State == daemon.StateFailed {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the tunnel never failed: %+v", rows)
			}
			time.Sleep(20 * time.Millisecond)
		}
		// --json is the stable interface and does not change: it still names
		// the address that went away.
		if !strings.Contains(rows[0].Public, "web.tunnel.example.com") {
			t.Fatalf("public = %q, want the old address kept for --json", rows[0].Public)
		}

		out := captureCmdOut(t, func() error { return runPs(context.Background(), false, true) })
		if strings.Contains(out, "web.tunnel.example.com") {
			t.Fatalf("a failed row still shows its public address: %q", out)
		}
		if !strings.Contains(out, "—") {
			t.Fatalf("a failed row has no em dash in PUBLIC (§6.1): %q", out)
		}
		if !strings.Contains(out, "auth rejected") || !strings.Contains(out, "qalum login test") {
			t.Fatalf("a failed row does not say what failed and what to run (CD-021): %q", out)
		}
	})
}

func TestPsTellsARevokedAPIKeyTunnelToReplaceTheKey(t *testing.T) {
	// The 2026-11-04 report, through the daemon: a tunnel opened with
	// QALUM_HOST and QALUM_TOKEN is revoked from the console, and its
	// row read "✗ credential revoked · qalum login qa". The CLI rendering
	// the row is not the one that opened the tunnel, so which credential it
	// presents has to come from the daemon -- and --json carries it too.
	withTempConfig(t, func() {
		revoke := make(chan struct{})
		sock := withRunningDaemon(t, func(ctx context.Context, opts client.ConnectOptions) error {
			if opts.OnEstablished != nil {
				opts.OnEstablished(client.Established{
					Requested: opts.RequestedPrefix, Allocated: "ci", PublicHost: "ci.tunnel.example.com",
				})
			}
			select {
			case <-revoke:
				return fmt.Errorf("control channel closed: %w", client.ErrRevoked)
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := daemon.Connect(ctx, sock)
		if err != nil {
			t.Fatalf("Connect: %v", err)
		}
		defer c.Close()
		// What connect hands over for an API key: the token, and no key id.
		if _, _, err := c.OpenTunnel(ctx, daemon.TunnelSpec{
			Name: "ci", Server: "qa",
			Credential: &daemon.CredentialSpec{Kind: daemon.CredentialToken,
				Token: "pth_ci", ServerHost: "http://127.0.0.1:1"},
			App: "ci", ServicePort: 18761, Detach: true,
		}); err != nil {
			t.Fatalf("open ci: %v", err)
		}
		close(revoke)

		var rows []daemon.TunnelInfo
		deadline := time.Now().Add(5 * time.Second)
		for {
			rows, _, err = psRows(context.Background())
			if err != nil {
				t.Fatalf("psRows: %v", err)
			}
			if len(rows) == 1 && rows[0].State == daemon.StateFailed {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the tunnel never failed: %+v", rows)
			}
			time.Sleep(20 * time.Millisecond)
		}
		if rows[0].Credential != daemon.CredentialToken {
			t.Fatalf("credential = %q, want %q", rows[0].Credential, daemon.CredentialToken)
		}

		out := captureCmdOut(t, func() error { return runPs(context.Background(), false, true) })
		if !strings.Contains(out, "credential revoked") {
			t.Fatalf("the row does not say the credential was revoked: %q", out)
		}
		if strings.Contains(out, "qalum login") {
			t.Fatalf("an API key tunnel is told to log in: %q", out)
		}
		if !strings.Contains(out, "QALUM_TOKEN") {
			t.Fatalf("the row does not say where the new API key goes: %q", out)
		}
	})
}

func TestDisconnectClosesTheTunnelAndKeepsTheConfiguration(t *testing.T) {
	// Invariant 11: `disconnect` closes a tunnel, `config connection remove`
	// deletes the local shortcut. An earlier build deleted the shortcut here
	// and reported success, destroying configuration while the tunnel it
	// claimed to close kept serving -- silently, and with no --force gate.
	withTempConfig(t, func() {
		state, _ := config.Load()
		_ = state.AddServer(config.ServerEntry{Name: "test", Host: "control.test"})
		_ = state.AddConnection(config.ConnectionEntry{Name: "keep", ServicePort: 3000})
		_ = state.AddConnection(config.ConnectionEntry{Name: "kill", ServicePort: 8080})
		_ = config.Save(state)

		sock := withRunningDaemon(t, stubConnected("kill", "kill.tunnel.example.com"))
		openTunnel(t, sock, "kill", "kill", 8080)

		if err := disconnectOne(context.Background(), "kill"); err != nil {
			t.Fatal(err)
		}
		after, _ := config.Load()
		if len(after.Connections) != 2 {
			t.Fatalf("disconnect left %d connections, want 2; it must not touch configuration",
				len(after.Connections))
		}
		out := captureCmdOut(t, func() error { return runPs(context.Background(), true, false) })
		var rows []map[string]any
		_ = json.Unmarshal([]byte(out), &rows)
		if len(rows) != 0 {
			t.Fatalf("the tunnel is still listed after disconnect: %s", out)
		}
	})
}

func TestDisconnectAllClosesTunnelsAndKeepsTheConfiguration(t *testing.T) {
	// The same defect with the blast radius of the whole configuration: this
	// wiped every saved connection and reported the count as tunnels closed.
	withTempConfig(t, func() {
		state, _ := config.Load()
		_ = state.AddServer(config.ServerEntry{Name: "test", Host: "control.test"})
		_ = state.AddConnection(config.ConnectionEntry{Name: "t1", ServicePort: 3000})
		_ = state.AddConnection(config.ConnectionEntry{Name: "t2", ServicePort: 8080})
		_ = config.Save(state)

		sock := withRunningDaemon(t, stubConnected("t", "t.tunnel.example.com"))
		openTunnel(t, sock, "t1", "t1", 3000)
		openTunnel(t, sock, "t2", "t2", 8080)

		if err := disconnectAll(context.Background()); err != nil {
			t.Fatal(err)
		}
		after, _ := config.Load()
		if len(after.Connections) != 2 {
			t.Fatalf("disconnect --all left %d connections, want 2; it must not touch configuration",
				len(after.Connections))
		}
	})
}

func TestDisconnectAnUnknownTunnelIsAnError(t *testing.T) {
	// With a daemon running, a name it has never heard of is a real error:
	// reporting success would be indistinguishable from having closed one.
	withTempConfig(t, func() {
		withRunningDaemon(t, stubConnected("x", "x.tunnel.example.com"))
		if err := disconnectOne(context.Background(), "nosuch"); err == nil {
			t.Fatal("disconnecting an unknown name reported success")
		}
	})
}

func TestDaemonStatusShowsTheIdleCountdown(t *testing.T) {
	// CD-014: a daemon that disappears without warning reads as a bug.
	withTempConfig(t, func() {
		withRunningDaemon(t, stubConnected("x", "x.tunnel.example.com"))
		out := captureCmdOut(t, func() error { return daemonStatus(context.Background(), true) })
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("expected a JSON document, got %q: %v", out, err)
		}
		if got["running"] != true {
			t.Fatalf("running = %v, want true", got["running"])
		}
		idle, ok := got["idle_in_ms"].(float64)
		if !ok || idle <= 0 {
			t.Fatalf("idle_in_ms = %v, want a positive countdown (CD-014)", got["idle_in_ms"])
		}
	})
}

func TestLogsShowWhatTheTunnelDid(t *testing.T) {
	withTempConfig(t, func() {
		sock := withRunningDaemon(t, stubConnected("demo", "demo.tunnel.example.com"))
		openTunnel(t, sock, "demo", "demo", 3000)

		out := captureCmdOut(t, func() error { return tunnelLogs(context.Background(), "demo", false) })
		if !strings.Contains(out, "connected") {
			t.Fatalf("logs did not report the tunnel connecting: %s", out)
		}
	})
}

func TestDaemonRestartReplacesTheDaemon(t *testing.T) {
	// A `restart` that only stops is not a restart. CD-015 forbids starting a
	// daemon to answer a read-only query -- `ps`, `logs`, `daemon status`;
	// `restart` is an explicit instruction to replace the process, so it ends
	// with one running.
	withTempConfig(t, func() {
		before := withRunningDaemon(t, stubConnected("x", "x.tunnel.example.com"))
		openTunnel(t, before, "demo", "demo", 3000)

		if err := daemonRestart(context.Background()); err != nil {
			t.Fatalf("daemon restart: %v", err)
		}
		t.Cleanup(func() { _ = daemonStop(context.Background()) })

		out := captureCmdOut(t, func() error { return daemonStatus(context.Background(), true) })
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("expected a JSON document, got %q: %v", out, err)
		}
		if got["running"] != true {
			t.Fatalf("nothing is running after restart: %s", out)
		}
		// The replacement is empty: the process that held the tunnels is gone.
		if n, _ := got["tunnels"].(float64); n != 0 {
			t.Fatalf("the fresh daemon reports %v tunnels, want 0", got["tunnels"])
		}
	})
}

func TestPsRendersBothModesInTheTable(t *testing.T) {
	withTempConfig(t, func() {
		sock := withRunningDaemon(t, stubConnected("x", "x.tunnel.example.com"))
		openTunnel(t, sock, "bg", "bg", 3000)

		out := captureCmdOut(t, func() error { return runPs(context.Background(), false, false) })
		if !strings.Contains(out, "MODE") {
			t.Fatalf("ps header has no MODE column: %s", out)
		}
		if !strings.Contains(out, "detached") {
			t.Fatalf("ps did not render the mode: %s", out)
		}
	})
}

func TestPsJSONCarriesTheMode(t *testing.T) {
	withTempConfig(t, func() {
		sock := withRunningDaemon(t, stubConnected("x", "x.tunnel.example.com"))
		openTunnel(t, sock, "bg", "bg", 3000)

		out := captureCmdOut(t, func() error { return runPs(context.Background(), true, false) })
		var rows []map[string]any
		if err := json.Unmarshal([]byte(out), &rows); err != nil {
			t.Fatalf("expected a JSON array: %v (%s)", err, out)
		}
		if rows[0]["detached"] != true {
			t.Fatalf("detached = %v, want true", rows[0]["detached"])
		}
	})
}

func TestRefusalsTheDaemonNamesSpeakTheUsersLanguage(t *testing.T) {
	// The daemon's sentences are English, and they were printed verbatim:
	// a zh-TW user read an English refusal beside Chinese lines from the
	// catalogue. English output stays word for word what it was.
	withTempConfig(t, func() {
		sock := withRunningDaemon(t, stubConnected("demo", "demo.tunnel.example.com"))
		openTunnel(t, sock, "demo", "demo", 3000)

		for _, tc := range []struct {
			args     []string
			wantText string
		}{
			{[]string{"--lang", "zh-TW", "disconnect", "nope"}, `沒有名為 "nope" 的執行中通道`},
			{[]string{"--lang", "zh-TW", "logs", "nope"}, `沒有名為 "nope" 的通道`},
			{[]string{"disconnect", "nope"}, `no running tunnel named "nope"`},
			{[]string{"logs", "nope"}, `no tunnel named "nope"`},
		} {
			_, _, err := runCLI(t, tc.args...)
			if err == nil || err.Error() != tc.wantText {
				t.Errorf("%v: error = %v, want %q", tc.args, err, tc.wantText)
			}
			if got := exitCodeOf(err); got != exitcode.UsageConfigError {
				t.Errorf("%v: exit code = %d, want %d", tc.args, got, exitcode.UsageConfigError)
			}
		}

		setResolvedLang("zh-TW")
		t.Cleanup(func() { setResolvedLang("") })
		got := alreadyRunning(daemon.TunnelInfo{Name: "demo", State: daemon.StateConnected, Requests: 1, Detached: true})
		want := `"demo" 已在執行中（已連線 · 1 個請求 · 背景）；要重新連線請先執行 qalum disconnect demo`
		if got != want {
			t.Errorf("connect refusal = %q, want %q", got, want)
		}
	})
}

func TestPsWithADaemonAndNothingOpenSaysNoTunnels(t *testing.T) {
	withTempConfig(t, func() {
		withRunningDaemon(t, stubConnected("x", "x.tunnel.example.com"))
		_, stderr, err := runCLI(t, "ps")
		if err != nil {
			t.Fatalf("ps: %v", err)
		}
		if !strings.Contains(stderr, "No tunnels are running") || strings.Contains(stderr, "No daemon") {
			t.Fatalf("stderr = %q, want the no-tunnels line and no claim that the daemon is absent", stderr)
		}
	})
}
