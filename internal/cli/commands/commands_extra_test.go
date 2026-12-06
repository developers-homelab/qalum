package commands

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/spf13/cobra"
)

// commands_extra_test.go covers the command surface itself: the static tree
// (invariant 3), the local/remote split (invariant 2), the documented aliases,
// and the CD-031/CD-032 failure behaviour under automation.

func runCmd(t *testing.T, args ...string) (stdout string, err error) {
	t.Helper()
	root := New()
	t.Cleanup(func() { setResolvedLang("") })
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err = root.Execute()
	return out.String(), err
}

func isolatedHome(t *testing.T) {
	t.Helper()
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	t.Setenv("QALUM_NO_INTERACTIVE", "1")
}

// find walks the command tree for a path like "config server add".
func find(t *testing.T, path ...string) *cobra.Command {
	t.Helper()
	cur := New()
	for _, name := range path {
		var next *cobra.Command
		for _, c := range cur.Commands() {
			if c.Name() == name {
				next = c
				break
			}
		}
		if next == nil {
			t.Fatalf("command %q not found under %q", name, cur.Name())
		}
		cur = next
	}
	return cur
}

// --- §4: the command surface ---

func TestTopLevelCommandsMatchTheDesign(t *testing.T) {
	// §4's tree is the documented surface; a missing verb is a missing feature.
	root := New()
	have := map[string]bool{}
	for _, c := range root.Commands() {
		have[c.Name()] = true
	}
	for _, want := range []string{
		"login", "logout", "whoami",
		"config", "connect", "disconnect", "ps", "logs",
		"app", "domain", "daemon", "doctor", "version",
	} {
		if !have[want] {
			t.Errorf("no %q command (§4)", want)
		}
	}
}

func TestConnectTakesNoSubcommands(t *testing.T) {
	// Invariant 1: `connect` is a verb and never takes a subcommand. Listing
	// configured connections is `config connection list`; listing running
	// tunnels is `ps`.
	c := find(t, "connect")
	if len(c.Commands()) != 0 {
		var names []string
		for _, sub := range c.Commands() {
			names = append(names, sub.Name())
		}
		t.Fatalf("connect has subcommands %v; invariant 1 forbids them", names)
	}
}

func TestConfigManagesLocalStateOnly(t *testing.T) {
	// Invariant 2: `config <noun>` manages local state; top-level nouns manage
	// server state. The shape of the command tells the user where state lives.
	cfg := find(t, "config")
	have := map[string]bool{}
	for _, c := range cfg.Commands() {
		have[c.Name()] = true
	}
	for _, want := range []string{"server", "connection", "lang"} {
		if !have[want] {
			t.Errorf("config has no %q subcommand (§4)", want)
		}
	}
	for _, forbidden := range []string{"app", "domain", "connect"} {
		if have[forbidden] {
			t.Errorf("config has a %q subcommand; that is server state or a verb (invariant 2/§3.3)", forbidden)
		}
	}
}

func TestDocumentedAliasesAreRegistered(t *testing.T) {
	// §4 documents `list(ls)` and `remove(rm)`. A user following the help text
	// finds nothing if the alias was never attached.
	for _, tc := range []struct {
		path             []string
		canonical, alias string
	}{
		{[]string{"config", "server"}, "list", "ls"},
		{[]string{"config", "server"}, "remove", "rm"},
		{[]string{"config", "connection"}, "list", "ls"},
		{[]string{"config", "connection"}, "remove", "rm"},
	} {
		parent := find(t, tc.path...)
		var cmd *cobra.Command
		for _, c := range parent.Commands() {
			if c.Name() == tc.canonical {
				cmd = c
				break
			}
		}
		if cmd == nil {
			t.Errorf("%s has no %q subcommand", strings.Join(tc.path, " "), tc.canonical)
			continue
		}
		found := false
		for _, a := range cmd.Aliases {
			if a == tc.alias {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s %s does not accept the documented alias %q (§4)",
				strings.Join(tc.path, " "), tc.canonical, tc.alias)
		}
	}
}

func TestHiddenDaemonCommandIsNotUserFacing(t *testing.T) {
	// Invariant 3: the command tree is static and the re-exec target is not a
	// user-facing command.
	c := find(t, "__daemon")
	if !c.Hidden {
		t.Fatal("__daemon is visible in the command tree")
	}
}

func TestNoRuntimeAliasIsRegisteredAsACommand(t *testing.T) {
	// Invariant 3: server names, connection names, and app names are data.
	// --help and shell completion must never depend on configuration.
	isolatedHome(t)
	st := config.DefaultState()
	if err := st.AddServer(config.ServerEntry{Name: "work", Host: "control.example.com"}); err != nil {
		t.Fatalf("AddServer: %v", err)
	}
	if err := st.AddConnection(config.ConnectionEntry{Name: "demo", ServicePort: 3000}); err != nil {
		t.Fatalf("AddConnection: %v", err)
	}
	if err := config.Save(st); err != nil {
		t.Fatalf("Save: %v", err)
	}

	root := New()
	for _, c := range root.Commands() {
		if c.Name() == "work" || c.Name() == "demo" {
			t.Fatalf("a configured name appeared as a command: %q", c.Name())
		}
	}
}

// --- config server ---

func TestServerAddPersistsTheEntry(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "config", "server", "add", "work", "--host", "control.example.com"); err != nil {
		t.Fatalf("server add: %v", err)
	}
	st, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if st.Servers["work"].Host != "https://control.example.com" {
		t.Fatalf("server = %+v", st.Servers["work"])
	}
}

func TestServerAddRequiresAHost(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "config", "server", "add", "work"); err == nil {
		t.Fatal("server add succeeded with no --host")
	}
}

func TestServerAddRejectsADuplicate(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "config", "server", "add", "work", "--host", "a.example.com"); err != nil {
		t.Fatalf("first add: %v", err)
	}
	if _, err := runCmd(t, "config", "server", "add", "work", "--host", "b.example.com"); err == nil {
		t.Fatal("a duplicate server was accepted")
	}
}

func TestServerListShowsTheCurrentMarker(t *testing.T) {
	isolatedHome(t)
	st := config.DefaultState()
	_ = st.AddServer(config.ServerEntry{Name: "work", Host: "control.example.com"})
	_ = st.AddServer(config.ServerEntry{Name: "staging", Host: "staging.example.com"})
	_ = st.UseServer("work")
	if err := config.Save(st); err != nil {
		t.Fatalf("Save: %v", err)
	}

	out, err := runCmd(t, "config", "server", "list")
	if err != nil {
		t.Fatalf("server list: %v", err)
	}
	if !strings.Contains(out, "work") || !strings.Contains(out, "staging") {
		t.Fatalf("output = %q, want both servers", out)
	}
	if !strings.Contains(out, "*") {
		t.Fatalf("output = %q, want the current server marked", out)
	}
}

func TestServerUseSelectsAndRejectsUnknown(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "config", "server", "add", "work", "--host", "control.example.com"); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := runCmd(t, "config", "server", "use", "work"); err != nil {
		t.Fatalf("use: %v", err)
	}
	st, _ := config.Load()
	if st.CurrentServer != "work" {
		t.Fatalf("currentServer = %q", st.CurrentServer)
	}
	if _, err := runCmd(t, "config", "server", "use", "absent"); err == nil {
		t.Fatal("use accepted an unknown server")
	}
}

func TestServerUseRequiresAName(t *testing.T) {
	isolatedHome(t)
	_, err := runCmd(t, "config", "server", "use")
	if err == nil {
		t.Fatal("use succeeded with no name")
	}
	assertExitCode(t, err, exitcode.UsageConfigError)
}

func TestServerRemoveDropsTheEntry(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "config", "server", "add", "work", "--host", "control.example.com"); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := runCmd(t, "config", "server", "remove", "work", "--force"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	st, _ := config.Load()
	if _, ok := st.Servers["work"]; ok {
		t.Fatal("the server was not removed")
	}
}

// --- config connection ---

func TestConnectionAddPersistsEveryServiceFlag(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "config", "connection", "add", "demo",
		"--app", "demo", "--service-port", "3000",
		"--service-protocol", "https", "--service-sni", "local.test",
		"--service-tls-verify"); err != nil {
		t.Fatalf("connection add: %v", err)
	}
	st, _ := config.Load()
	c := st.Connections["demo"]
	if c.App != "demo" || c.ServicePort != 3000 {
		t.Fatalf("connection = %+v", c)
	}
	if c.ServiceProtocol != "https" || c.ServiceSNI != "local.test" || !c.ServiceTLSVerify {
		t.Fatalf("service flags = %+v", c)
	}
}

func TestConnectionAddNamesNoServer(t *testing.T) {
	// A connection names no server: each run chooses one (--server, else the
	// current server), so switching the current server moves every connection
	// that is not told otherwise. Nothing is written for it to be pinned by.
	isolatedHome(t)
	if _, err := runCmd(t, "config", "server", "add", "work", "--host", "control.example.com"); err != nil {
		t.Fatalf("server add: %v", err)
	}
	if _, err := runCmd(t, "config", "server", "use", "work"); err != nil {
		t.Fatalf("server use: %v", err)
	}
	if _, err := runCmd(t, "config", "connection", "add", "demo", "--app", "demo", "--service-port", "3000"); err != nil {
		t.Fatalf("connection add: %v", err)
	}
	home, err := config.Home()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(home, "config"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Connections map[string]map[string]any `json:"connections"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if _, ok := file.Connections["demo"]["server"]; ok || file.Connections["demo"] == nil {
		t.Fatalf("demo = %v, want a connection with no server", file.Connections["demo"])
	}
	if _, err := runCmd(t, "config", "connection", "add", "other", "--service-port", "3001", "--server", "work"); err == nil {
		t.Fatal("connection add --server was accepted; a connection names no server")
	}
}

func TestConnectionAddInheritsTheRandomFallbackDefault(t *testing.T) {
	// CD-009: the default comes from randomFallback in config, defaulting to
	// reject.
	isolatedHome(t)
	if _, err := runCmd(t, "config", "connection", "add", "demo", "--app", "demo", "--service-port", "3000"); err != nil {
		t.Fatalf("connection add: %v", err)
	}
	st, _ := config.Load()
	if got := st.Connections["demo"].RandomFallback; got != "reject" {
		t.Fatalf("randomFallback = %q, want reject (CD-009)", got)
	}
}

func TestConnectionAddMissingPortFailsWithExitTwo(t *testing.T) {
	// CD-031: with interactivity disabled, missing required input fails with
	// exit code 2 and names what is missing. It MUST NOT substitute a default.
	isolatedHome(t)
	_, err := runCmd(t, "config", "connection", "add", "demo", "--app", "demo")
	if err == nil {
		t.Fatal("connection add succeeded with no --service-port")
	}
	assertExitCode(t, err, exitcode.UsageConfigError)
	if !strings.Contains(err.Error(), "service-port") {
		t.Fatalf("error = %q, want the missing option named (CD-031)", err)
	}

	st, _ := config.Load()
	if _, ok := st.Connections["demo"]; ok {
		t.Fatal("a connection was written despite the missing option")
	}
}

// The CLI refuses a fixed port the daemon API refuses (config.CheckServicePort),
// in the words connect and the port prompt use; auto is not a port and is left
// to checkAuto.
func TestConnectionAddAndModifyRefuseAPortOutsideTheRange(t *testing.T) {
	isolatedHome(t)
	for _, port := range []string{"65536", "-1", "70000"} {
		_, err := runCmd(t, "config", "connection", "add", "demo"+port, "--app", "demo", "--service-port", port)
		if err == nil {
			t.Fatalf("connection add --service-port %s succeeded", port)
		}
		assertExitCode(t, err, exitcode.UsageConfigError)
		if !strings.Contains(err.Error(), "65535") {
			t.Fatalf("add --service-port %s: error = %q, want the 1-65535 range named", port, err)
		}
	}
	if _, err := runCmd(t, "config", "connection", "add", "demo", "--app", "demo", "--service-port", "3000"); err != nil {
		t.Fatalf("add: %v", err)
	}
	_, err := runCmd(t, "config", "connection", "modify", "demo", "--service-port", "65536")
	if err == nil {
		t.Fatal("connection modify --service-port 65536 succeeded")
	}
	assertExitCode(t, err, exitcode.UsageConfigError)
	st, _ := config.Load()
	if got := st.Connections["demo"].ServicePort; got != 3000 {
		t.Fatalf("service port after the refused modify = %d, want 3000", got)
	}
	for name := range st.Connections {
		if name != "demo" {
			t.Fatalf("a refused add wrote %q", name)
		}
	}
	// auto is not refused as a port: in the user config it is checkAuto's
	// refusal, which names a local config rather than a range.
	_, err = runCmd(t, "config", "connection", "add", "auto1", "--app", "a", "--service-port", "auto", "--global")
	if err == nil {
		t.Fatal("auto in the user config was accepted")
	}
	if strings.Contains(err.Error(), "65535") {
		t.Fatalf("auto was refused as a port: %q", err)
	}
}

func TestConnectionRemoveWithoutForceIsRefusedUnderAutomation(t *testing.T) {
	// CD-032: the absence of a confirmation channel is not consent.
	isolatedHome(t)
	if _, err := runCmd(t, "config", "connection", "add", "demo", "--app", "demo", "--service-port", "3000"); err != nil {
		t.Fatalf("add: %v", err)
	}
	_, err := runCmd(t, "config", "connection", "remove", "demo")
	if err == nil {
		t.Fatal("a destructive operation proceeded without --force (CD-032)")
	}
	assertExitCode(t, err, exitcode.UsageConfigError)

	st, _ := config.Load()
	if _, ok := st.Connections["demo"]; !ok {
		t.Fatal("the connection was removed despite the refusal")
	}
}

func TestConnectionRemoveWithForceSucceeds(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "config", "connection", "add", "demo", "--app", "demo", "--service-port", "3000"); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := runCmd(t, "config", "connection", "remove", "demo", "--force"); err != nil {
		t.Fatalf("remove --force: %v", err)
	}
	st, _ := config.Load()
	if _, ok := st.Connections["demo"]; ok {
		t.Fatal("the connection was not removed")
	}
}

func TestConnectionRemoveSaysItDoesNotReleaseThePrefix(t *testing.T) {
	// Invariant 11: removing a local shortcut must not release a hostname, and
	// the confirmation must say so.
	isolatedHome(t)
	if _, err := runCmd(t, "config", "connection", "add", "demo", "--app", "demo", "--service-port", "3000"); err != nil {
		t.Fatalf("add: %v", err)
	}
	out := captureStdout(t, func() {
		if _, err := runCmd(t, "config", "connection", "remove", "demo", "--force"); err != nil {
			t.Fatalf("remove: %v", err)
		}
	})
	if !strings.Contains(strings.ToLower(out), "prefix") {
		t.Fatalf("output = %q, want it to state that the prefix is not released (invariant 11)", out)
	}
}

func TestConnectionRemoveUnknownName(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "config", "connection", "remove", "absent", "--force"); err == nil {
		t.Fatal("remove accepted an unknown connection")
	}
}

func TestConnectionListRendersEveryEntry(t *testing.T) {
	isolatedHome(t)
	for _, name := range []string{"demo", "api"} {
		if _, err := runCmd(t, "config", "connection", "add", name, "--app", name, "--service-port", "3000"); err != nil {
			t.Fatalf("add %s: %v", name, err)
		}
	}
	out, err := runCmd(t, "config", "connection", "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, name := range []string{"demo", "api"} {
		if !strings.Contains(out, name) {
			t.Errorf("output = %q, want %q listed", out, name)
		}
	}
}

// --- usage errors ---

func TestUsageErrorsCarryExitCodeTwo(t *testing.T) {
	// CD-036: 2 = usage or configuration error, and retrying does not help.
	err := usageError("config server use <name>")
	assertExitCode(t, err, exitcode.UsageConfigError)
	if !strings.Contains(err.Error(), "config server use") {
		t.Fatalf("error = %q, want the corrective form shown", err)
	}
}

func TestExecuteMapsCodedErrorsToTheirExitCode(t *testing.T) {
	isolatedHome(t)
	// A missing required option is exit 2 through the top-level Execute path.
	root := New()
	root.SetArgs([]string{"config", "connection", "add", "demo", "--app", "demo"})
	root.SetOut(new(bytes.Buffer))
	root.SetErr(new(bytes.Buffer))
	err := root.Execute()
	if err == nil {
		t.Fatal("no error from a command missing required input")
	}
	assertExitCode(t, err, exitcode.UsageConfigError)
}

// --- lang ---

func TestCurrentLangFallsBackToEnglish(t *testing.T) {
	isolatedHome(t) // the real config home may hold its own saved language
	t.Setenv("QALUM_LANG", "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "")
	c := &cobra.Command{}
	c.Flags().String("lang", "", "")
	if got := currentLang(c); got != "en" {
		t.Fatalf("currentLang = %q, want en", got)
	}
}

func TestCurrentLangHonoursTheFlag(t *testing.T) {
	c := &cobra.Command{}
	c.Flags().String("lang", "", "")
	if err := c.Flags().Set("lang", "ja"); err != nil {
		t.Fatalf("set flag: %v", err)
	}
	if got := currentLang(c); got != "ja" {
		t.Fatalf("currentLang = %q, want ja", got)
	}
}

// --- helpers ---

func assertExitCode(t *testing.T, err error, want int) {
	t.Helper()
	type coded interface{ Code() int }
	ce, ok := err.(coded)
	if !ok {
		t.Fatalf("error %v (%T) carries no exit code; Execute would map it to 1", err, err)
	}
	if ce.Code() != want {
		t.Fatalf("exit code = %d, want %d", ce.Code(), want)
	}
}

// captureStdout runs fn with os.Stdout redirected and returns what was
// written. The command implementations print with fmt.Println rather than
// through cobra's writer, so the cobra buffer does not see it.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	prev := os.Stdout
	os.Stdout = w

	done := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.String()
	}()

	fn()

	os.Stdout = prev
	_ = w.Close()
	out := <-done
	_ = r.Close()
	return out
}
