package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// cli_contract_test.go covers the parts of the CLI design that were documented
// and not implemented: the two resolution orders whose top tier was missing,
// the query flag CD-033 requires, and the subcommands that existed with no way
// to do their job.

// runCLI executes the real command tree with args, returning stdout, stderr
// and the error the root returned.
func runCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	root := New()
	t.Cleanup(func() { setResolvedLang("") })
	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetArgs(args)

	// Commands print through fmt to the process streams, so capture those too.
	realOut, realErr := os.Stdout, os.Stderr
	rOut, wOut, _ := os.Pipe()
	rErr, wErr, _ := os.Pipe()
	os.Stdout, os.Stderr = wOut, wErr

	err := root.Execute()

	_ = wOut.Close()
	_ = wErr.Close()
	os.Stdout, os.Stderr = realOut, realErr

	var capturedOut, capturedErr bytes.Buffer
	_, _ = capturedOut.ReadFrom(rOut)
	_, _ = capturedErr.ReadFrom(rErr)
	return capturedOut.String() + out.String(), capturedErr.String() + errBuf.String(), err
}

func TestLangFlagExists(t *testing.T) {
	// CD-060 puts --lang at the top of the resolution order. It did not exist,
	// so a caller who read the design got "unknown flag".
	withTempConfig(t, func() {
		_, _, err := runCLI(t, "--lang", "zh-TW", "config", "server", "add", "s1", "--host", "control.test")
		if err != nil {
			t.Fatalf("--lang rejected: %v", err)
		}
	})
}

func TestLangFlagSelectsTheCatalogue(t *testing.T) {
	withTempConfig(t, func() {
		out, _, err := runCLI(t, "--lang", "zh-TW", "config", "server", "add", "s1", "--host", "control.test")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "saved") {
			t.Fatalf("output %q is still English with --lang zh-TW", strings.TrimSpace(out))
		}
	})
}

func TestConfigLangPersists(t *testing.T) {
	// `config lang` printed "lang set: <tag>" and wrote nothing, so the
	// persistent tier of CD-060 never took effect and every message stayed in
	// English no matter what the user chose.
	withTempConfig(t, func() {
		if _, _, err := runCLI(t, "config", "lang", "zh-TW"); err != nil {
			t.Fatalf("config lang: %v", err)
		}
		state, err := config.Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if state.Language != "zh-TW" {
			t.Fatalf("saved language = %q, want zh-TW", state.Language)
		}

		out, _, err := runCLI(t, "config", "server", "add", "s1", "--host", "control.test")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "saved") {
			t.Fatalf("output %q is still English after config lang zh-TW", strings.TrimSpace(out))
		}
	})
}

func TestConfigLangRejectsAnUnknownTag(t *testing.T) {
	// Accepting a tag with no catalogue would write it and then silently fall
	// back to English on every message.
	withTempConfig(t, func() {
		_, _, err := runCLI(t, "config", "lang", "kl-KL")
		if err == nil {
			t.Fatal("an unsupported language was accepted")
		}
		state, _ := config.Load()
		if state.Language != "" {
			t.Fatalf("saved language = %q; an unsupported tag must not be written", state.Language)
		}
	})
}

func TestNoInteractiveFlagExists(t *testing.T) {
	// CD-030's first tier. Only the environment variable worked.
	withTempConfig(t, func() {
		_, _, err := runCLI(t, "--no-interactive", "config", "connection", "add", "c1", "--app", "x")
		if err == nil {
			t.Fatal("missing --service-port was accepted")
		}
		type coded interface{ Code() int }
		ce, ok := err.(coded)
		if !ok || ce.Code() != exitcode.UsageConfigError {
			t.Fatalf("exit code for missing input = %v, want %d", err, exitcode.UsageConfigError)
		}
		if !strings.Contains(err.Error(), "--service-port") {
			t.Fatalf("error %q does not name the missing option (CD-031)", err)
		}
	})
}

func TestUnknownFlagIsAUsageError(t *testing.T) {
	// CD-036 reserves 2 for a usage error. An unrecognised flag used to fall
	// through to the unspecified 1, which tells a caller nothing.
	withTempConfig(t, func() {
		root := New()
		root.SetArgs([]string{"ps", "--nosuchflag"})
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		err := root.Execute()
		if err == nil {
			t.Fatal("an unknown flag was accepted")
		}
		if !isUsageError(err) {
			t.Fatalf("error %q is not classified as a usage error", err)
		}
	})
}

func TestListCommandsSupportJSON(t *testing.T) {
	// CD-033 puts --json on every query command; it was on ps and doctor and
	// missing from the two listings a script is most likely to read.
	withTempConfig(t, func() {
		if _, _, err := runCLI(t, "config", "server", "add", "s1", "--host", "control.test"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := runCLI(t, "config", "connection", "add", "c1", "--app", "a", "--service-port", "3000"); err != nil {
			t.Fatal(err)
		}

		out, _, err := runCLI(t, "config", "server", "list", "--json")
		if err != nil {
			t.Fatalf("server list --json: %v", err)
		}
		var servers []map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &servers); err != nil {
			t.Fatalf("server list --json is not JSON: %v (%s)", err, out)
		}
		if len(servers) != 1 || servers[0]["name"] != "s1" {
			t.Fatalf("server list --json = %s", out)
		}

		out, _, err = runCLI(t, "config", "connection", "list", "--json")
		if err != nil {
			t.Fatalf("connection list --json: %v", err)
		}
		var conns []map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &conns); err != nil {
			t.Fatalf("connection list --json is not JSON: %v (%s)", err, out)
		}
		if len(conns) != 1 || conns[0]["name"] != "c1" {
			t.Fatalf("connection list --json = %s", out)
		}
	})
}

func TestConnectionModifyChangesTheConnection(t *testing.T) {
	// The command existed with no flags at all, so it could change nothing --
	// including through doctor, which prints
	// "config connection modify <name> --service-protocol https" as the
	// corrective command for a protocol mismatch (CD-042).
	withTempConfig(t, func() {
		if _, _, err := runCLI(t, "config", "server", "add", "s1", "--host", "control.test"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := runCLI(t, "config", "connection", "add", "c1",
			"--app", "a", "--service-port", "3000"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := runCLI(t, "config", "connection", "modify", "c1", "--service-protocol", "https"); err != nil {
			t.Fatalf("connection modify: %v", err)
		}
		state, _ := config.Load()
		if got := state.Connections["c1"].ServiceProtocol; got != "https" {
			t.Fatalf("service protocol = %q, want https", got)
		}
		if got := state.Connections["c1"].ServicePort; got != 3000 {
			t.Fatalf("service port = %d; an unmentioned field was overwritten", got)
		}
	})
}

func TestConnectionModifyWithNothingToChangeIsAnError(t *testing.T) {
	withTempConfig(t, func() {
		if _, _, err := runCLI(t, "config", "server", "add", "s1", "--host", "control.test"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := runCLI(t, "config", "connection", "add", "c1",
			"--app", "a", "--service-port", "3000"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := runCLI(t, "config", "connection", "modify", "c1"); err == nil {
			t.Fatal("modify with no options reported success")
		}
	})
}

func TestServerModifyChangesTheHost(t *testing.T) {
	withTempConfig(t, func() {
		if _, _, err := runCLI(t, "config", "server", "add", "s1", "--host", "control.test"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := runCLI(t, "config", "server", "modify", "s1", "--host", "control2.test"); err != nil {
			t.Fatalf("server modify: %v", err)
		}
		state, _ := config.Load()
		if got := state.Servers["s1"].Host; got != "https://control2.test" {
			t.Fatalf("host = %q, want https://control2.test", got)
		}
	})
}

func TestWhoamiIsImplemented(t *testing.T) {
	// It printed "not yet wired" and exited 0.
	withTempConfig(t, func() {
		if _, _, err := runCLI(t, "config", "server", "add", "s1", "--host", "control.test"); err != nil {
			t.Fatal(err)
		}
		t.Setenv("QALUM_TOKEN", "pth_key_secret")

		out, _, err := runCLI(t, "whoami")
		if err != nil {
			t.Fatalf("whoami: %v", err)
		}
		if strings.Contains(out, "not yet wired") {
			t.Fatal("whoami is still a stub")
		}
		if !strings.Contains(out, "s1") {
			t.Fatalf("whoami output %q does not mention the server", out)
		}
	})
}

func TestWhoamiNamesTheEnvironmentAPIKey(t *testing.T) {
	withTempConfig(t, func() {
		if _, _, err := runCLI(t, "config", "server", "add", "s1", "--host", "control.test"); err != nil {
			t.Fatal(err)
		}
		t.Setenv("QALUM_TOKEN", "pth_key_secret")
		// AUTH-092: the token is only usable for the server QALUM_HOST
		// names. Without it, whoami reports no credential -- which is the
		// point of the pairing.
		t.Setenv("QALUM_HOST", "control.test")

		out, _, err := runCLI(t, "whoami", "--json")
		if err != nil {
			t.Fatalf("whoami --json: %v", err)
		}
		var rows []map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &rows); err != nil {
			t.Fatalf("whoami --json is not JSON: %v (%s)", err, out)
		}
		if len(rows) != 1 || rows[0]["stored"] != true || rows[0]["kind"] != "token" {
			t.Fatalf("whoami --json = %s, want one stored row of kind token", out)
		}
		// There is one place a token comes from, so there is no tier to name.
		if _, ok := rows[0]["tier"]; ok {
			t.Fatalf("whoami --json still reports a tier: %s", out)
		}

		human, _, err := runCLI(t, "whoami")
		if err != nil {
			t.Fatalf("whoami: %v", err)
		}
		if !strings.Contains(human, "the API key in QALUM_TOKEN") {
			t.Fatalf("whoami %q does not say the credential is the API key in QALUM_TOKEN", human)
		}
	})
}

func TestLogoutSaysWhenTheTokenIsInTheEnvironment(t *testing.T) {
	// logout cannot unset the caller's environment. Reporting success would
	// leave the caller believing the credential is gone while the next command
	// still authenticates with it.
	withTempConfig(t, func() {
		if _, _, err := runCLI(t, "config", "server", "add", "s1", "--host", "control.test"); err != nil {
			t.Fatal(err)
		}
		t.Setenv("QALUM_TOKEN", "pth_key_secret")
		t.Setenv("QALUM_HOST", "control.test")

		_, errOut, err := runCLI(t, "logout", "s1")
		if err != nil {
			t.Fatalf("logout: %v", err)
		}
		if !strings.Contains(errOut, "QALUM_TOKEN") {
			t.Fatalf("logout output %q does not say the token is environment-provided", errOut)
		}
	})
}

func TestLogoutRejectsAnUnknownServer(t *testing.T) {
	withTempConfig(t, func() {
		if _, _, err := runCLI(t, "logout", "nosuch"); err == nil {
			t.Fatal("logout of an unknown server reported success")
		}
	})
}

// TestWhoamiNamesTheMissingEnvironmentVariable pins a defect the acceptance
// run found: with QALUM_TOKEN set and QALUM_HOST unset, whoami said
// "no credential (run qalum login)". AUTH-093 requires the missing variable
// to be named -- sending the user to log in when the fix was one export.
func TestWhoamiNamesTheMissingEnvironmentVariable(t *testing.T) {
	withTempConfig(t, func() {
		if _, _, err := runCLI(t, "config", "server", "add", "s1", "--host", "control.test"); err != nil {
			t.Fatal(err)
		}
		t.Setenv("QALUM_TOKEN", "pthk_"+strings.Repeat("a", 43))
		t.Setenv("QALUM_HOST", "")

		out, _, err := runCLI(t, "whoami")
		if err != nil {
			t.Fatalf("whoami: %v", err)
		}
		if !strings.Contains(out, "QALUM_HOST") {
			t.Fatalf("whoami output %q does not name the missing variable", out)
		}
		if strings.Contains(out, "run qalum login") {
			t.Errorf("whoami sends the user to log in when the fix is one export: %q", out)
		}
	})
}

// And a credential exported for another server is reported as such, rather
// than as nothing at all.
func TestWhoamiSaysWhenTheCredentialBelongsToAnotherServer(t *testing.T) {
	withTempConfig(t, func() {
		if _, _, err := runCLI(t, "config", "server", "add", "s1", "--host", "control.test"); err != nil {
			t.Fatal(err)
		}
		t.Setenv("QALUM_TOKEN", "pthk_"+strings.Repeat("a", 43))
		t.Setenv("QALUM_HOST", "https://elsewhere.example.com")

		out, _, err := runCLI(t, "whoami")
		if err != nil {
			t.Fatalf("whoami: %v", err)
		}
		if !strings.Contains(out, "another server") {
			t.Fatalf("whoami output %q does not say the credential is for another server", out)
		}
	})
}

func TestConnectDoesNotCallAnUnresolvableHostAClosedPort(t *testing.T) {
	// The probe is for "you forgot to start it". A name this machine cannot
	// resolve was refused with exit 6 and "nothing is listening on
	// nosuch.invalid:80", sending the user to start a service that may well
	// be running; connect goes on and says the name does not resolve.
	conn := config.ConnectionEntry{ServiceHost: "nosuch.invalid", ServicePort: 80}
	if err := checkUpstreamListening(conn); err != nil {
		t.Errorf("an unresolvable host was refused as a closed port: %v", err)
	}
}

func TestTheUpstreamProbeIsSkippedWhenThereIsNoPort(t *testing.T) {
	// A connection with no port has nothing to probe, and refusing it would be
	// a failure invented by the check rather than found by it.
	if err := checkUpstreamListening(config.ConnectionEntry{}); err != nil {
		t.Errorf("a connection with no port was refused: %v", err)
	}
}

func TestAnUnknownConnectionNameIsAUsageError(t *testing.T) {
	// CD-036: 2 is "usage or configuration error". Returning the unspecified 1
	// gave a script no way to tell "you asked for something that is not there"
	// from "something went wrong".
	isolatedHome(t)
	_, _, err := runCLI(t, "connect", "nosuchconnection", "-d")
	if err == nil {
		t.Fatal("connect to an unknown name succeeded")
	}
	if got := exitCodeOf(err); got != exitcode.UsageConfigError {
		t.Errorf("exit code = %d, want %d", got, exitcode.UsageConfigError)
	}
}

// exitCodeOf reads the code a command asked the process to exit with.
func exitCodeOf(err error) int {
	var ee exitErr
	if errors.As(err, &ee) {
		return ee.code
	}
	return -1
}

func TestPsColumnsLineUpWhenANameIsLong(t *testing.T) {
	// The widths were constants, so a name one character longer than its
	// column pushed every later column on that row to the right -- in a table
	// whose only purpose is to be read down a column.
	var b bytes.Buffer
	printColumns(&b, [][]string{
		{"NAME", "STATUS"},
		{"short", "connected"},
		{"a-very-much-longer-name", "connected"},
	})
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("lines = %d", len(lines))
	}
	at := strings.Index(lines[1], "connected")
	for i, l := range lines[1:] {
		if got := strings.Index(l, "connected"); got != at {
			t.Errorf("row %d starts its second column at %d, want %d:\n%s", i, got, at, b.String())
		}
	}
}

func TestTheUpstreamChecksUseTheConfiguredHost(t *testing.T) {
	// The probes hardcoded 127.0.0.1, so a connection pointed at another
	// machine with --service-host was checked at the wrong address entirely:
	// the state of a port on this machine was reported as the state of a
	// service somewhere else.
	if got := upstreamAddr(config.ConnectionEntry{ServicePort: 3000}); got != "127.0.0.1:3000" {
		t.Errorf("default upstream = %q", got)
	}
	if got := upstreamAddr(config.ConnectionEntry{ServiceHost: "192.168.1.50", ServicePort: 8080}); got != "192.168.1.50:8080" {
		t.Errorf("upstream with a service host = %q, want 192.168.1.50:8080", got)
	}
}

func TestNoCredentialIsAnAuthenticationFailure(t *testing.T) {
	// CD-036: 3 is "authentication failed", and having nothing to authenticate
	// with is that. `admin` exited 3 for this state while `connect` exited the
	// unspecified 1 -- two answers to the same question from the same machine.
	isolatedHome(t)
	if _, _, err := runCLI(t, "config", "server", "add", "work", "--host", "https://p.example.com"); err != nil {
		t.Fatalf("server add: %v", err)
	}
	if _, _, err := runCLI(t, "config", "connection", "add", "x",
		"--app", "x", "--service-port", "3000"); err != nil {
		t.Fatalf("connection add: %v", err)
	}

	_, _, err := runCLI(t, "connect", "x", "-d", "--server", "work")
	if err == nil {
		t.Fatal("connect succeeded with no credential")
	}
	if got := exitCodeOf(err); got != exitcode.AuthFailed {
		t.Errorf("exit code = %d, want %d", got, exitcode.AuthFailed)
	}
}
