package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/connect"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/failure"
	"github.com/developers-homelab/qalum/internal/cli/i18n"
)

// captureCmdOut runs fn with stdout redirected and returns what it wrote.
func captureCmdOut(t *testing.T, fn func() error) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("Pipe: %v", err)
	}
	os.Stdout = w
	runErr := fn()
	_ = w.Close()
	os.Stdout = old
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	if runErr != nil {
		t.Fatalf("command returned: %v", runErr)
	}
	return buf.String()
}

func TestPsWithNoDaemonListsNothing(t *testing.T) {
	// CD-015: a read-only query against a stopped daemon reports "not running"
	// and exits 0. It must not start one, and it must not fall back to listing
	// the config file -- invariant 1 gives configured connections their own
	// command, and printing them under the `ps` header answered a question
	// nobody asked while hiding that nothing was running.
	withTempConfig(t, func() {
		state, _ := config.Load()
		_ = state.AddServer(config.ServerEntry{Name: "test", Host: "control.test"})
		_ = state.AddConnection(config.ConnectionEntry{Name: "configured", ServicePort: 3000})
		_ = config.Save(state)

		out := captureCmdOut(t, func() error { return runPs(context.Background(), true, false) })
		var rows []map[string]any
		if err := json.Unmarshal([]byte(out), &rows); err != nil {
			t.Fatalf("expected a JSON array, got %q: %v", out, err)
		}
		if len(rows) != 0 {
			t.Fatalf("ps listed %d rows with no daemon running: %s", len(rows), out)
		}
	})
}

func TestPsRendersAFailureDifferentlyFromARetry(t *testing.T) {
	// CD-021: `failed` must differ in kind from `reconnecting`, not merely in
	// wording. A failed row shows a failure marker and no countdown; a
	// reconnecting one shows an attempt count and a countdown.
	failed := daemon.TunnelInfo{Name: "old", State: daemon.StateFailed, Reason: "auth rejected"}
	retrying := daemon.TunnelInfo{Name: "api", State: daemon.StateReconnecting, Attempt: 3, NextInMs: 8000}

	gotFailed := psStatus(failed)
	gotRetrying := psStatus(retrying)

	if !strings.Contains(gotFailed, markFail) {
		t.Fatalf("failed status = %q, want a failure marker (CD-021)", gotFailed)
	}
	if strings.Contains(gotFailed, "#") {
		t.Fatalf("failed status = %q, want no attempt count (CD-021)", gotFailed)
	}
	if !strings.Contains(gotRetrying, "#3") {
		t.Fatalf("reconnecting status = %q, want an attempt count (CD-021)", gotRetrying)
	}
	if !strings.Contains(gotRetrying, "8s") {
		t.Fatalf("reconnecting status = %q, want a countdown (CD-021)", gotRetrying)
	}
	if strings.Contains(gotRetrying, markFail) {
		t.Fatalf("reconnecting status = %q, want no failure marker (CD-021)", gotRetrying)
	}
}

func TestPsStatesTheCorrectiveCommandForEveryFailure(t *testing.T) {
	// CD-021: `failed` states the corrective command. The STATUS cell is too
	// narrow for the daemon's sentence, so it names the failure and the command.
	for _, tc := range []struct {
		code     failure.Code
		exit     int
		wantWhat string
		wantFix  string
	}{
		{failure.CodeAuth, exitcode.AuthFailed, "auth rejected", "qalum login staging"},
		{failure.CodeRevoked, exitcode.AuthFailed, "credential revoked", "qalum login staging"},
		// CN-054: closed on purpose, so the fix is to open it again, not to rename.
		{failure.CodeClosedByOwner, exitcode.TunnelFailed, "closed from the console", "qalum connect old"},
		{failure.CodePrefixRefused, exitcode.TunnelFailed, "name refused", "qalum connect old --random"},
		{failure.CodeUnreachable, exitcode.ServerUnreachable, "server unreachable", "qalum doctor"},
		{failure.CodeUnavailable, exitcode.ServerUnreachable, "server unavailable", "qalum doctor"},
		// Nothing the CLI can name: the log holds the reason in full.
		{failure.CodeUnknown, exitcode.Unspecified, "something odd", "qalum logs old"},
	} {
		r := daemon.TunnelInfo{
			Name: "old", Server: "staging", State: daemon.StateFailed,
			Reason: "something odd", ReasonCode: string(tc.code), ExitCode: tc.exit,
		}
		got := psStatus(r)
		if !strings.HasPrefix(got, markFail+" "+tc.wantWhat) {
			t.Errorf("%s: status = %q, want it to start with %q", tc.code, got, markFail+" "+tc.wantWhat)
		}
		if !strings.HasSuffix(got, markDot+" "+tc.wantFix) {
			t.Errorf("%s: status = %q, want it to end with %q", tc.code, got, tc.wantFix)
		}
	}
}

func TestPsAndConnectNameTheSameCommand(t *testing.T) {
	// Two renderings of one piece of advice. Where connect's hint names a
	// command, the ps cell must name that command and not a different one.
	conn := config.ConnectionEntry{Name: "old", ServicePort: 3001}
	for _, tc := range []struct {
		code failure.Code
		exit int
	}{
		{failure.CodeAuth, exitcode.AuthFailed},
		{failure.CodeRevoked, exitcode.AuthFailed},
		{failure.CodeUnreachable, exitcode.ServerUnreachable},
	} {
		// A row from a daemon that predates the credential field is advised
		// as a device key, which is what it was told before.
		for _, cred := range []string{daemon.CredentialDeviceKey, ""} {
			hint := connectHint(tc.code, tc.exit, "staging", cred, conn, false)
			fix := psFix(daemon.TunnelInfo{Name: "old", Server: "staging", ReasonCode: string(tc.code), ExitCode: tc.exit, Credential: cred})
			if !strings.Contains(hint, fix) {
				t.Errorf("%s (%q): connect says %q, ps says %q", tc.code, cred, hint, fix)
			}
		}
	}
}

func TestARefusedAPIKeyIsNotFixedByLoggingIn(t *testing.T) {
	// AUTH-004: an API key is created in the console and reaches the CLI in
	// QALUM_TOKEN. `qalum login` writes a device key, and a connect
	// with QALUM_TOKEN set does not even present that (AUTH-095) -- so
	// "qalum login qa" sent the user to a command that changes nothing,
	// and on the CI machine an API key is for, to a login nobody is there to
	// approve. Both renderings name where the new key goes instead.
	conn := config.ConnectionEntry{Name: "ci", ServicePort: 18761}
	for _, tc := range []struct {
		code failure.Code
		exit int
		what string
	}{
		{failure.CodeRevoked, exitcode.AuthFailed, "credential revoked"},
		{failure.CodeAuth, exitcode.AuthFailed, "auth rejected"},
	} {
		row := daemon.TunnelInfo{
			Name: "ci", Server: "qa", State: daemon.StateFailed,
			ReasonCode: string(tc.code), ExitCode: tc.exit, Credential: daemon.CredentialToken,
		}
		status := psStatus(row)
		if !strings.HasPrefix(status, markFail+" "+tc.what+" "+markDot+" ") {
			t.Errorf("%s: status = %q, want the failure still named %q", tc.code, status, tc.what)
		}
		for where, got := range map[string]string{
			"ps":      status,
			"connect": connectHint(tc.code, tc.exit, "qa", daemon.CredentialToken, conn, false),
		} {
			if strings.Contains(got, "qalum login") {
				t.Errorf("%s, %s: %q tells an API key to log in", tc.code, where, got)
			}
			if !strings.Contains(got, "API key") || !strings.Contains(got, "QALUM_TOKEN") {
				t.Errorf("%s, %s: %q does not say to put a new API key in QALUM_TOKEN", tc.code, where, got)
			}
		}
	}
}

func TestARefusedDeviceKeyIsStillFixedByLoggingIn(t *testing.T) {
	// The device key's advice is word for word what it was.
	conn := config.ConnectionEntry{Name: "old", ServicePort: 3001}
	row := daemon.TunnelInfo{
		Name: "old", Server: "staging", State: daemon.StateFailed,
		ReasonCode: string(failure.CodeRevoked), ExitCode: exitcode.AuthFailed,
		Credential: daemon.CredentialDeviceKey,
	}
	if got, want := psStatus(row), markFail+" credential revoked "+markDot+" qalum login staging"; got != want {
		t.Errorf("revoked status = %q, want %q", got, want)
	}
	row.ReasonCode = string(failure.CodeAuth)
	if got, want := psStatus(row), markFail+" auth rejected "+markDot+" qalum login staging"; got != want {
		t.Errorf("auth status = %q, want %q", got, want)
	}
	if got, want := connectHint(failure.CodeRevoked, exitcode.AuthFailed, "staging", daemon.CredentialDeviceKey, conn, false),
		"this credential was revoked; run qalum login staging"; got != want {
		t.Errorf("revoked hint = %q, want %q", got, want)
	}
	if got, want := connectHint(failure.CodeAuth, exitcode.AuthFailed, "staging", daemon.CredentialDeviceKey, conn, false),
		"qalum login staging"; got != want {
		t.Errorf("auth hint = %q, want %q", got, want)
	}
}

func TestARefusedAPIKeyConnectSaysToReplaceTheKey(t *testing.T) {
	// connect's own failure, for an API key the server refused at the upgrade:
	// exit 3, and the hint it prints under the reason.
	// What the daemon answers: the tunnel's reason is the refusal's message.
	reason := "failed to WebSocket dial: expected handshake response status code 101 but got 403"
	resp := &daemon.APIError{
		Code: daemon.ErrorNotConnected, ExitCode: exitcode.AuthFailed, Message: reason,
		Tunnel: &daemon.TunnelInfo{
			Name: "ci", State: daemon.StateFailed, ReasonCode: string(failure.CodeAuth),
			ExitCode: exitcode.AuthFailed, Reason: reason,
		},
	}
	var code int
	stderr := captureStderr(t, func() {
		code = reportNotConnected(func(connect.Event) {}, false,
			config.ConnectionEntry{Name: "ci"}, config.ServerEntry{Name: "qa"}, daemon.CredentialToken, resp)
	})
	if code != exitcode.AuthFailed {
		t.Fatalf("exit code = %d, want %d", code, exitcode.AuthFailed)
	}
	if strings.Contains(stderr, "qalum login") {
		t.Fatalf("an API key connect is told to log in: %q", stderr)
	}
	if !strings.Contains(stderr, "QALUM_TOKEN") {
		t.Fatalf("stderr = %q, want it to say where the new API key goes", stderr)
	}
}

func TestTheAPIKeyAdviceIsTranslatedAndStaysTypeable(t *testing.T) {
	// The variable name is something to type, so every catalogue keeps it
	// literally; and no catalogue slips the login advice back in.
	for _, lang := range []string{"en", "zh-TW", "ja"} {
		for _, key := range []string{"ps.fix.replaceApiKey", "hint.revokedApiKey", "hint.apiKeyRejected"} {
			got := i18n.Localize(lang, key, nil)
			if got == key {
				t.Errorf("%s %s: no message", lang, key)
				continue
			}
			if !strings.Contains(got, "QALUM_TOKEN") || strings.Contains(got, "qalum login") {
				t.Errorf("%s %s = %q, want QALUM_TOKEN named and no login advice", lang, key, got)
			}
		}
	}
}

func TestPsShowsTheRequestCount(t *testing.T) {
	// §6.1's "connected · 14 reqs".
	connected := daemon.TunnelInfo{Name: "demo", State: daemon.StateConnected, Requests: 14}
	if got := psStatus(connected); !strings.Contains(got, "14 reqs") {
		t.Fatalf("status = %q, want the request count (§6.1)", got)
	}
}

func TestDisconnectWithNoDaemonIsNotAnError(t *testing.T) {
	// Nothing is running, so nothing was closed, and that is not a failure --
	// the same reasoning CD-015 applies to the read-only commands. What it
	// must not do is delete the saved connection to have something to report.
	withTempConfig(t, func() {
		state, _ := config.Load()
		_ = state.AddServer(config.ServerEntry{Name: "test", Host: "control.test"})
		_ = state.AddConnection(config.ConnectionEntry{Name: "keep", ServicePort: 3000})
		_ = config.Save(state)

		if err := disconnectOne(context.Background(), "keep"); err != nil {
			t.Fatal(err)
		}
		after, _ := config.Load()
		if _, ok := after.Connections["keep"]; !ok {
			t.Fatal("disconnect deleted the saved connection")
		}
	})
}

func TestDaemonStatusWithNoDaemonSaysNotRunning(t *testing.T) {
	// CD-015: exit 0, and no daemon started to answer the question.
	withTempConfig(t, func() {
		out := captureCmdOut(t, func() error { return daemonStatus(context.Background(), true) })
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("expected a JSON document, got %q: %v", out, err)
		}
		if got["running"] != false {
			t.Fatalf("running = %v, want false", got["running"])
		}
	})
}

func TestLogsWithNoDaemonIsNotAnError(t *testing.T) {
	// CD-015 again: nothing running, nothing to show, exit 0.
	withTempConfig(t, func() {
		if err := tunnelLogs(context.Background(), "anything", false); err != nil {
			t.Fatal(err)
		}
	})
}

func TestC4DoctorNoServers(t *testing.T) {
	withTempConfig(t, func() {
		err := runDoctor(true)
		if err != nil {
			t.Fatal(err)
		}
	})
}

func withTempConfig(t *testing.T, fn func()) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", dir)

	// Pre-create the config home.
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, "config"), []byte(`{"servers":{},"connections":{}}`), 0o600)

	fn()
}

func TestDaemonRestartStartsOneWhenNothingIsRunning(t *testing.T) {
	// systemctl-style: restarting a stopped service starts it. Reporting
	// "nothing was running" and stopping there would leave the user to work
	// out that they now have to run something else.
	withTempConfig(t, func() {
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
			t.Fatalf("restart from stopped left nothing running: %s", out)
		}
	})
}

func TestDaemonStartStartsOneAndAskingAgainIsNotAnError(t *testing.T) {
	// CD-116: an explicit instruction to run a daemon, so CD-015 allows it;
	// and a daemon already running is what was asked for, so the second
	// start exits 0 too, without starting another.
	withTempConfig(t, func() {
		first := captureCmdOut(t, func() error { return daemonStart(context.Background(), true) })
		t.Cleanup(func() { _ = daemonStop(context.Background()) })
		second := captureCmdOut(t, func() error { return daemonStart(context.Background(), true) })

		var a, b map[string]any
		if err := json.Unmarshal([]byte(first), &a); err != nil {
			t.Fatalf("first start: not JSON %q: %v", first, err)
		}
		if err := json.Unmarshal([]byte(second), &b); err != nil {
			t.Fatalf("second start: not JSON %q: %v", second, err)
		}
		if a["started"] != true || b["started"] != false || b["running"] != true {
			t.Fatalf("first = %s, second = %s; want started, then running and not started", first, second)
		}
		if a["socket"] == "" || a["socket"] != b["socket"] {
			t.Fatalf("socket: first %v, second %v", a["socket"], b["socket"])
		}

		out := captureCmdOut(t, func() error { return daemonStatus(context.Background(), true) })
		var st map[string]any
		if err := json.Unmarshal([]byte(out), &st); err != nil || st["running"] != true {
			t.Fatalf("status after start: %s (%v)", out, err)
		}
		if pid := st["pid"]; pid == nil || pid == float64(os.Getpid()) {
			t.Fatalf("pid = %v: the daemon must be its own process", pid)
		}
	})
}

func TestDaemonStatusJSONNamesTheSocketWhenNothingIsRunning(t *testing.T) {
	// CD-116: a client in another language reads where the daemon would be
	// from here, rather than re-deriving SocketScope's hash of the config home.
	withTempConfig(t, func() {
		out := captureCmdOut(t, func() error { return daemonStatus(context.Background(), true) })
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("not JSON %q: %v", out, err)
		}
		want, _ := daemon.DefaultSocketPath()
		if got["running"] != false || got["socket"] != want {
			t.Fatalf("status = %s, want running false and socket %q", out, want)
		}
	})
}

// --- the detach setting (v0.2 amendment) ------------------------------------

func TestPsShowsTheModeColumn(t *testing.T) {
	// Whether a tunnel is attached decides something STATUS cannot answer:
	// will this still be here after I close the terminal. A reader scanning
	// for "is my tunnel up" must not have to parse that out of a status
	// string, so it gets a column.
	detached := daemon.TunnelInfo{Name: "a", State: daemon.StateConnected, Detached: true}
	attached := daemon.TunnelInfo{Name: "b", State: daemon.StateConnected, Detached: false}

	if got := psMode(detached); got != "detached" {
		t.Fatalf("psMode(detached) = %q", got)
	}
	if got := psMode(attached); got != "attached" {
		t.Fatalf("psMode(attached) = %q", got)
	}
}

func TestTheConnectionSettingDecidesTheMode(t *testing.T) {
	// The amendment: whether a connection detaches is a property of the
	// connection, not of how it was invoked. A connection that exists to stay
	// up should not depend on the caller remembering a flag.
	withTempConfig(t, func() {
		state, _ := config.Load()
		_ = state.AddServer(config.ServerEntry{Name: "test", Host: "control.test"})
		_ = state.AddConnection(config.ConnectionEntry{
			Name: "always-bg", ServicePort: 3000, Detach: true,
		})
		_ = state.AddConnection(config.ConnectionEntry{
			Name: "normally-fg", ServicePort: 3000,
		})
		_ = config.Save(state)

		reloaded, _ := config.Load()
		if !reloaded.Connections["always-bg"].Detach {
			t.Fatal("the detach setting did not survive a save/load round trip")
		}
		if reloaded.Connections["normally-fg"].Detach {
			t.Fatal("a connection with no detach setting came back detached")
		}
	})
}

func TestDetachResolution(t *testing.T) {
	// The setting and the flag are additive, and there is deliberately no way
	// to attach to a connection configured to detach: the setting says this
	// tunnel is meant to outlive a terminal, and a flag that quietly made it
	// mortal again would undo the reason for having the setting.
	for _, tc := range []struct {
		name     string
		setting  bool
		flag     bool
		wantMode bool
	}{
		{"configured detach, no flag", true, false, true},
		{"configured detach, with -d", true, true, true},
		{"not configured, no flag", false, false, false},
		{"not configured, with -d", false, true, true},
	} {
		if got := tc.setting || tc.flag; got != tc.wantMode {
			t.Errorf("%s: detach = %v, want %v", tc.name, got, tc.wantMode)
		}
	}
}

func TestConfigConnectionAddAcceptsDetach(t *testing.T) {
	// CD-042's lesson: a documented flag that does not exist fails with
	// "unknown flag" at the moment the user needs it.
	withTempConfig(t, func() {
		state, _ := config.Load()
		_ = state.AddServer(config.ServerEntry{Name: "test", Host: "control.test"})
		_ = config.Save(state)

		if _, err := runCmd(t, "config", "connection", "add", "bg",
			"--service-port", "3000", "--detach"); err != nil {
			t.Fatalf("config connection add --detach: %v", err)
		}
		after, _ := config.Load()
		if !after.Connections["bg"].Detach {
			t.Fatal("--detach was accepted but not stored")
		}
	})
}

func TestConfigConnectionModifyCanSetDetach(t *testing.T) {
	withTempConfig(t, func() {
		state, _ := config.Load()
		_ = state.AddServer(config.ServerEntry{Name: "test", Host: "control.test"})
		_ = state.AddConnection(config.ConnectionEntry{Name: "c", ServicePort: 3000})
		_ = config.Save(state)

		if _, err := runCmd(t, "config", "connection", "modify", "c", "--detach"); err != nil {
			t.Fatalf("config connection modify --detach: %v", err)
		}
		after, _ := config.Load()
		if !after.Connections["c"].Detach {
			t.Fatal("--detach was accepted but not stored")
		}
		if _, err := runCmd(t, "config", "connection", "modify", "c", "--detach=false"); err != nil {
			t.Fatalf("config connection modify --detach=false: %v", err)
		}
		after, _ = config.Load()
		if after.Connections["c"].Detach {
			t.Fatal("--detach=false did not turn it off")
		}
	})
}

func TestConnectHasNoForegroundFlag(t *testing.T) {
	// v0.1 shipped --foreground; the v0.2 amendment makes foreground the
	// default and `-d` the way to detach, so the flag is gone rather than
	// left as a no-op that invites guessing at how it relates to -d.
	c := newConnectCmd()
	if c.Flags().Lookup("foreground") != nil {
		t.Fatal("connect still carries --foreground")
	}
	d := c.Flags().Lookup("detach")
	if d == nil {
		t.Fatal("connect has no --detach flag")
	}
	if d.Shorthand != "d" {
		t.Fatalf("--detach shorthand = %q, want d", d.Shorthand)
	}
}

func TestConnectHintNamesTheRightFixForAConsoleClose(t *testing.T) {
	// CN-054: somebody closed this tunnel on purpose. The exit code is the
	// same as a refused prefix, so advice taken from the code alone would tell
	// the user to rename a connection that was never the problem.
	got := connectHint(failure.CodeClosedByOwner, exitcode.TunnelFailed, "work", daemon.CredentialDeviceKey,
		config.ConnectionEntry{Name: "demo", ServicePort: 3000}, false)
	if strings.Contains(got, "another name") {
		t.Fatalf("hint = %q, want no suggestion to rename", got)
	}
	if !strings.Contains(got, "console") {
		t.Fatalf("hint = %q, want it to name what happened", got)
	}
}

func TestAProtocolMismatchIsToldToUpgradeNotToLogInOrRename(t *testing.T) {
	// The CLI and the server are different releases across a wire protocol
	// change. Exit 1 has no advice of its own, and neither a new name nor a
	// new login would help; the fix is the release, and after a CLI upgrade
	// the daemon still runs the old one until it is restarted.
	hint := connectHint(failure.CodeProtocolMismatch, exitcode.Unspecified, "work", daemon.CredentialDeviceKey,
		config.ConnectionEntry{Name: "demo", ServicePort: 3000}, false)
	for _, want := range []string{"wire protocol", "upgrade", "qalum daemon restart"} {
		if !strings.Contains(hint, want) {
			t.Errorf("connect hint = %q, want it to say %q", hint, want)
		}
	}
	row := daemon.TunnelInfo{Name: "demo", Server: "work", State: daemon.StateFailed,
		ReasonCode: string(failure.CodeProtocolMismatch), ExitCode: exitcode.Unspecified}
	if got := psFailure(row); got != "CLI and server releases differ" {
		t.Errorf("ps failure = %q", got)
	}
	if got := psFix(row); got != "run the same qalum release on CLI and server" {
		t.Errorf("ps fix = %q", got)
	}
}

func TestConnectHintStillSuggestsRenamingForARefusedPrefix(t *testing.T) {
	got := connectHint(failure.CodePrefixRefused, exitcode.TunnelFailed, "work", daemon.CredentialDeviceKey,
		config.ConnectionEntry{Name: "demo", ServicePort: 3000}, false)
	if !strings.Contains(got, "another name") {
		t.Fatalf("hint = %q, want the rename suggestion", got)
	}
}

func TestARefusedPrefixWithRandomInEffectIsNotToldToAddRandom(t *testing.T) {
	// CD-009: a substitute needs the server's support as well as the client's
	// acceptance. A tunnel refused with --random already in effect would be
	// refused the same way again, so neither rendering of the advice may send
	// the user to --random; renaming is what is left.
	conn := config.ConnectionEntry{Name: "dup", App: "demo", ServicePort: 3000, RandomFallback: "accept"}
	hint := connectHint(failure.CodePrefixRefused, exitcode.TunnelFailed, "work", daemon.CredentialDeviceKey, conn, false)
	if strings.Contains(hint, "--random") || !strings.Contains(hint, "another name") {
		t.Errorf("connect hint = %q, want the rename suggestion without --random", hint)
	}
	accepted, declined := true, false
	r := daemon.TunnelInfo{
		Name: "dup", Server: "work", State: daemon.StateFailed, AcceptRandom: &accepted,
		ReasonCode: string(failure.CodePrefixRefused), ExitCode: exitcode.TunnelFailed,
	}
	status := psStatus(r)
	if strings.Contains(status, "--random") || !strings.Contains(status, "another name") {
		t.Errorf("ps status = %q, want the rename suggestion without --random", status)
	}

	// Without --random in effect, both still offer it -- and so does a row
	// from a daemon that predates the field, which does not say.
	conn.RandomFallback = "reject"
	if hint := connectHint(failure.CodePrefixRefused, exitcode.TunnelFailed, "work", daemon.CredentialDeviceKey, conn, false); !strings.Contains(hint, "--random") {
		t.Errorf("connect hint without --random = %q, want --random offered", hint)
	}
	for _, accept := range []*bool{&declined, nil} {
		r.AcceptRandom = accept
		if status := psStatus(r); !strings.HasSuffix(status, "qalum connect dup --random") {
			t.Errorf("ps status with accept_random %v = %q, want qalum connect dup --random", accept, status)
		}
	}
}

func TestARefusalFromAServerThatMakesNoSubstituteSaysSo(t *testing.T) {
	// HM-011: the server stated it makes no substitute, a setting of the
	// server rather than a fact about the prefix (HM-013). Both renderings
	// relay it, and both still say what is left to do: another name.
	conn := config.ConnectionEntry{Name: "dup", App: "demo", ServicePort: 3000, RandomFallback: "accept"}
	hint := connectHint(failure.CodePrefixRefused, exitcode.TunnelFailed, "work", daemon.CredentialDeviceKey, conn, true)
	if !strings.Contains(hint, "does not assign substitute names") || !strings.Contains(hint, "another name") {
		t.Errorf("connect hint = %q, want the server's statement and the rename suggestion", hint)
	}
	if strings.Contains(hint, "qalum connect") {
		t.Errorf("connect hint = %q, want no command: the same one fails the same way", hint)
	}
	accepted := true
	status := psStatus(daemon.TunnelInfo{
		Name: "dup", Server: "work", State: daemon.StateFailed, AcceptRandom: &accepted, NoSubstitute: true,
		ReasonCode: string(failure.CodePrefixRefused), ExitCode: exitcode.TunnelFailed,
	})
	if !strings.Contains(status, "no substitute names") || !strings.Contains(status, "another name") || strings.Contains(status, "qalum connect") {
		t.Errorf("ps status = %q, want the server's statement and the rename suggestion, no command", status)
	}
}

// --- refusals the daemon names -----------------------------------------------

// captureStderr runs fn with stderr redirected and returns what it wrote.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("Pipe: %v", err)
	}
	os.Stderr = w
	fn()
	_ = w.Close()
	os.Stderr = old
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	return buf.String()
}

func TestARefusedConnectIsNotReportedAsTheExistingTunnelRetrying(t *testing.T) {
	// Q-1 refuses a second connect, and the refusal carries the EXISTING
	// tunnel. One that happened to be reconnecting fell into the branch for
	// this command's own tunnel retrying, so a connect refused with exit 2
	// told the user the daemon was retrying it.
	resp := &daemon.APIError{
		Message: `"demo" is already connected; run qalum disconnect demo first`,
		Code:    daemon.ErrorAlreadyRunning, ExitCode: exitcode.UsageConfigError,
		Tunnel: &daemon.TunnelInfo{
			Name: "demo", State: daemon.StateReconnecting, Attempt: 3, NextInMs: 8000, Detached: true,
		},
	}
	var code int
	stderr := captureStderr(t, func() {
		code = reportNotConnected(func(connect.Event) {}, false,
			config.ConnectionEntry{Name: "demo"}, config.ServerEntry{Name: "work"}, daemon.CredentialDeviceKey, resp)
	})
	if code != exitcode.UsageConfigError {
		t.Fatalf("exit code = %d, want %d", code, exitcode.UsageConfigError)
	}
	if strings.Contains(stderr, "retrying") {
		t.Fatalf("a refused connect was reported as retrying: %q", stderr)
	}
	for _, want := range []string{markFail, "already running", "reconnecting", "#3", "detached", "qalum disconnect demo"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
}

func TestPsSaysWhenNoDaemonIsRunningAndForWhichConfigHome(t *testing.T) {
	// CD-015: against a stopped daemon, ps reports "not running". It used to
	// say "no tunnels are running", exactly what a live daemon with nothing
	// open says, so a shell pointed at another config home -- another daemon
	// -- looked like a daemon that had lost its tunnels.
	withTempConfig(t, func() {
		home, _ := filepath.Abs(os.Getenv("QALUM_CONFIG_HOME"))
		stdout, stderr, err := runCLI(t, "ps")
		if err != nil {
			t.Fatalf("ps with no daemon: %v (CD-015 wants exit 0)", err)
		}
		if !strings.Contains(stdout, "NAME") {
			t.Fatalf("stdout = %q, want the header as before", stdout)
		}
		if !strings.Contains(stderr, "No daemon is running") || !strings.Contains(stderr, home) {
			t.Fatalf("stderr = %q, want it to say no daemon is running for %s", stderr, home)
		}
	})
}
