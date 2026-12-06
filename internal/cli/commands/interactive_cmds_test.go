package commands

import (
	"bytes"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// interactive_cmds_test.go covers what the commands do once CD-030 resolves
// to enabled. The mode was resolved and then consulted only to fail: no
// command asked anything, so `--interactive` changed nothing at all.
//
// The interactive cases pass --interactive explicitly. isolatedHome sets
// QALUM_NO_INTERACTIVE, so they also hold the flag above the environment,
// and the cases without the flag show what a script sees: the refusal it got
// before anything could ask, word for word.

// runCmdWithInput is runCmd with answers on stdin.
func runCmdWithInput(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	root := New()
	t.Cleanup(func() { setResolvedLang("") })
	var out bytes.Buffer
	root.SetIn(strings.NewReader(input))
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func saveState(t *testing.T, st *config.State) {
	t.Helper()
	if err := config.Save(st); err != nil {
		t.Fatalf("Save: %v", err)
	}
}

func loadState(t *testing.T) *config.State {
	t.Helper()
	st, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return st
}

// --- config connection add: a missing port is asked for ---

func TestInteractiveAddAsksForTheMissingPort(t *testing.T) {
	isolatedHome(t)
	var err error
	out := captureStdout(t, func() {
		var o string
		o, err = runCmdWithInput(t, "web\n3000\n", "--interactive", "config", "connection", "add", "demo", "--app", "demo")
		if !strings.Contains(o, "--service-port") {
			t.Errorf("the question does not name the option it fills:\n%s", o)
		}
		if !strings.Contains(o, `"web" is not a port`) {
			t.Errorf("a rejected answer was not explained:\n%s", o)
		}
	})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if got := loadState(t).Connections["demo"].ServicePort; got != 3000 {
		t.Fatalf("saved port = %d, want the 3000 that was answered", got)
	}
	if !strings.Contains(out, `connection "demo" saved`) {
		t.Errorf("stdout = %q, want the saved line", out)
	}
}

func TestInteractiveAddWithNoAnswerIsStillMissingInput(t *testing.T) {
	// Nobody answered, so nothing was given: CD-031's error, not a default.
	isolatedHome(t)
	_, err := runCmdWithInput(t, "", "--interactive", "config", "connection", "add", "demo", "--app", "demo")
	if err == nil {
		t.Fatal("add succeeded with no port given or answered")
	}
	assertExitCode(t, err, exitcode.UsageConfigError)
	if _, ok := loadState(t).Connections["demo"]; ok {
		t.Fatal("a connection was saved without a port")
	}
}

// --- config connection remove / config server remove: asked first ---

func TestInteractiveConnectionRemoveAsksFirst(t *testing.T) {
	isolatedHome(t)
	st := config.DefaultState()
	_ = st.AddConnection(config.ConnectionEntry{Name: "demo", App: "demo", ServicePort: 3000})
	saveState(t, st)

	out, err := runCmdWithInput(t, "n\n", "--interactive", "config", "connection", "remove", "demo")
	if !strings.Contains(out, `remove the local connection "demo"? [y/N]`) {
		t.Errorf("no question was asked:\n%s", out)
	}
	if err == nil {
		t.Fatal("a declined remove exited 0, as if it had removed the connection")
	}
	assertExitCode(t, err, exitcode.Unspecified)
	if _, ok := loadState(t).Connections["demo"]; !ok {
		t.Fatal("the connection was removed although the answer was no")
	}

	captureStdout(t, func() {
		_, err = runCmdWithInput(t, "y\n", "--interactive", "config", "connection", "remove", "demo")
	})
	if err != nil {
		t.Fatalf("remove after yes: %v", err)
	}
	if _, ok := loadState(t).Connections["demo"]; ok {
		t.Fatal("the connection is still there after yes")
	}
}

func TestInteractiveServerRemoveAsksFirst(t *testing.T) {
	isolatedHome(t)
	st := config.DefaultState()
	_ = st.AddServer(config.ServerEntry{Name: "work", Host: "control.example.com"})
	saveState(t, st)

	out, err := runCmdWithInput(t, "", "--interactive", "config", "server", "remove", "work")
	if !strings.Contains(out, `remove the saved server "work"? [y/N]`) {
		t.Errorf("no question was asked:\n%s", out)
	}
	assertExitCode(t, err, exitcode.Unspecified)
	if _, ok := loadState(t).Servers["work"]; !ok {
		t.Fatal("the server was removed with no answer given")
	}

	if _, err := runCmdWithInput(t, "yes\n", "--interactive", "config", "server", "remove", "work"); err != nil {
		t.Fatalf("remove after yes: %v", err)
	}
	if _, ok := loadState(t).Servers["work"]; ok {
		t.Fatal("the server is still there after yes")
	}
}

func TestInteractiveRemoveDoesNotAskAboutWhatIsNotThere(t *testing.T) {
	isolatedHome(t)
	out, err := runCmdWithInput(t, "y\n", "--interactive", "config", "connection", "remove", "absent")
	if strings.Contains(out, "[y/N]") {
		t.Errorf("asked to confirm removing a connection that does not exist:\n%s", out)
	}
	if err == nil || !strings.Contains(err.Error(), "absent") {
		t.Fatalf("err = %v, want the missing connection named", err)
	}
}

func TestForceStillSkipsTheQuestion(t *testing.T) {
	isolatedHome(t)
	st := config.DefaultState()
	_ = st.AddConnection(config.ConnectionEntry{Name: "demo", App: "demo", ServicePort: 3000})
	saveState(t, st)
	var out string
	var err error
	captureStdout(t, func() {
		out, err = runCmdWithInput(t, "", "--interactive", "config", "connection", "remove", "demo", "--force")
	})
	if err != nil {
		t.Fatalf("remove --force: %v", err)
	}
	if strings.Contains(out, "[y/N]") {
		t.Errorf("--force still asked:\n%s", out)
	}
}

// --- connect with no name: invariant 1's interactive form ---

// twoConnections saves two connections and two servers nobody has logged
// in to, with no current server: connect asks which connection and which
// server, then stops at the missing credential, naming the server it picked,
// before it reaches the daemon.
func twoConnections(t *testing.T) {
	t.Helper()
	isolatedHome(t)
	t.Setenv("QALUM_TOKEN", "")
	st := config.DefaultState()
	_ = st.AddServer(config.ServerEntry{Name: "s-api", Host: "api.example.com"})
	_ = st.AddServer(config.ServerEntry{Name: "s-web", Host: "web.example.com"})
	_ = st.AddConnection(config.ConnectionEntry{Name: "api", App: "api", ServicePort: 3001})
	_ = st.AddConnection(config.ConnectionEntry{Name: "web", App: "web", ServicePort: 3002})
	saveState(t, st)
}

func TestInteractiveConnectAsksWhichConnectionAndWhichServer(t *testing.T) {
	// A connection names no server; with no current server and no --server,
	// the run asks for one, as it asks for the connection.
	twoConnections(t)
	for _, tc := range []struct{ answer, server string }{
		{"2\n2\n", "s-web"},       // by number
		{"api\ns-api\n", "s-api"}, // by name
		{"9\nweb\n1\n", "s-api"},  // out of range, asked again
	} {
		out, err := runCmdWithInput(t, tc.answer, "--interactive", "connect")
		if !strings.Contains(out, "1) api") || !strings.Contains(out, "2) web") ||
			!strings.Contains(out, "1) s-api") || !strings.Contains(out, "2) s-web") {
			t.Errorf("answer %q: the connections and servers were not listed:\n%s", tc.answer, out)
		}
		if err == nil || !strings.Contains(err.Error(), tc.server) {
			t.Errorf("answer %q: err = %v, want connect to have gone on with %s", tc.answer, err, tc.server)
		}
	}
}

func TestConnectWithNoServerChosenAndNobodyToAskIsAUsageError(t *testing.T) {
	twoConnections(t)
	_, err := runCmd(t, "connect", "web")
	assertExitCode(t, err, exitcode.UsageConfigError)
	if err == nil || !strings.Contains(err.Error(), "--server") {
		t.Fatalf("err = %v, want it to say how to choose a server", err)
	}
}

func TestConnectServerIsTheRunsChoice(t *testing.T) {
	// --server picks this run's server over the current one, and nothing
	// about the connection remembers it.
	twoConnections(t)
	st, _ := config.Load()
	st.CurrentServer = "s-api"
	saveState(t, st)
	if _, err := runCmd(t, "connect", "web", "--server", "s-web"); err == nil || !strings.Contains(err.Error(), "s-web") {
		t.Fatalf("connect --server s-web: err = %v, want it to have gone on with s-web", err)
	}
	if _, err := runCmd(t, "connect", "web"); err == nil || !strings.Contains(err.Error(), "s-api") {
		t.Fatalf("connect: err = %v, want the current server s-api", err)
	}
}

func TestInteractiveConnectWithNoAnswerIsTheUsageError(t *testing.T) {
	twoConnections(t)
	_, err := runCmdWithInput(t, "", "--interactive", "connect")
	assertExitCode(t, err, exitcode.UsageConfigError)
}

func TestInteractiveConnectWithNothingConfiguredSaysHowToAddOne(t *testing.T) {
	isolatedHome(t)
	_, err := runCmdWithInput(t, "1\n", "--interactive", "connect")
	assertExitCode(t, err, exitcode.UsageConfigError)
	if !strings.Contains(err.Error(), "config connection add") {
		t.Fatalf("err = %v, want the command that adds a connection", err)
	}
}

// --- config server add: the name, then --host ---

func TestInteractiveServerAddAsksForTheNameThenTheHost(t *testing.T) {
	// The report: `config server add --interactive` answered
	// `required flag(s) "host" not set` and asked nothing.
	isolatedHome(t)
	var out string
	var err error
	captureStdout(t, func() {
		out, err = runCmdWithInput(t, "work\ncontrol.example.com\n", "--interactive", "config", "server", "add")
	})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	name, host := strings.Index(out, "name for the new server:"), strings.Index(out, "control host (--host):")
	if name < 0 || host < 0 || name > host {
		t.Fatalf("want the name asked, then the host:\n%s", out)
	}
	if got := loadState(t).Servers["work"].Host; got != "https://control.example.com" {
		t.Fatalf("saved host = %q, want the one answered", got)
	}
}

func TestServerAddWithoutHostRefusesAsBeforeWhenNobodyCanBeAsked(t *testing.T) {
	// --host is no longer MarkFlagRequired, because cobra enforces that before
	// a command can ask. A script must still see cobra's sentence, its exit
	// code, and the host refused ahead of a missing name.
	isolatedHome(t)
	for _, args := range [][]string{
		{"config", "server", "add", "work"},
		{"config", "server", "add"},
	} {
		_, err := runCmdWithInput(t, "", args...)
		if err == nil || err.Error() != `required flag(s) "host" not set` {
			t.Fatalf("%v: err = %v, want cobra's required-flag refusal", args, err)
		}
		if !isUsageError(err) {
			t.Fatalf("%v: %v would no longer exit 2", args, err)
		}
	}
}

func TestInteractiveServerAddWithNoHostAnsweredIsTheRefusal(t *testing.T) {
	isolatedHome(t)
	_, err := runCmdWithInput(t, "work\n", "--interactive", "config", "server", "add")
	if err == nil || err.Error() != `required flag(s) "host" not set` {
		t.Fatalf("err = %v, want the required-flag refusal", err)
	}
	if _, ok := loadState(t).Servers["work"]; ok {
		t.Fatal("a server was saved with no host")
	}
}

// --- naming a saved server or connection: picked from the list ---

func twoServers(t *testing.T) {
	t.Helper()
	isolatedHome(t)
	st := config.DefaultState()
	_ = st.AddServer(config.ServerEntry{Name: "home", Host: "home.example.com"})
	_ = st.AddServer(config.ServerEntry{Name: "work", Host: "work.example.com"})
	saveState(t, st)
}

func TestInteractiveServerUseAsksWhichServer(t *testing.T) {
	twoServers(t)
	out, err := runCmdWithInput(t, "2\n", "--interactive", "config", "server", "use")
	if err != nil {
		t.Fatalf("use: %v", err)
	}
	if !strings.Contains(out, "1) home") || !strings.Contains(out, "server [1-2]:") {
		t.Errorf("the servers were not listed:\n%s", out)
	}
	if got := loadState(t).CurrentServer; got != "work" {
		t.Fatalf("current server = %q, want the work that was picked", got)
	}
}

func TestInteractiveServerModifyAsksWhichServerAndTheHost(t *testing.T) {
	twoServers(t)
	captureStdout(t, func() {
		if _, err := runCmdWithInput(t, "home\nnew.example.com\n", "--interactive", "config", "server", "modify"); err != nil {
			t.Fatalf("modify: %v", err)
		}
	})
	if got := loadState(t).Servers["home"].Host; got != "https://new.example.com" {
		t.Fatalf("host = %q, want the one answered", got)
	}
}

func TestInteractiveServerRemoveAsksWhichServerThenConfirms(t *testing.T) {
	twoServers(t)
	out, err := runCmdWithInput(t, "1\ny\n", "--interactive", "config", "server", "remove")
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if !strings.Contains(out, `remove the saved server "home"? [y/N]`) {
		t.Errorf("the pick was not confirmed:\n%s", out)
	}
	if _, ok := loadState(t).Servers["home"]; ok {
		t.Fatal("home is still there")
	}
}

func TestInteractiveConnectionAddAsksForTheNameThenThePort(t *testing.T) {
	isolatedHome(t)
	var out string
	captureStdout(t, func() {
		var err error
		out, err = runCmdWithInput(t, "demo\n3000\n", "--interactive", "config", "connection", "add", "--app", "demo")
		if err != nil {
			t.Fatalf("add: %v", err)
		}
	})
	name, port := strings.Index(out, "name for the new connection:"), strings.Index(out, "--service-port")
	if name < 0 || port < 0 || name > port {
		t.Fatalf("want the name asked, then the port:\n%s", out)
	}
	if got := loadState(t).Connections["demo"].ServicePort; got != 3000 {
		t.Fatalf("port = %d, want 3000", got)
	}
}

func TestInteractiveConnectionModifyAndRemoveAskWhichConnection(t *testing.T) {
	twoConnections(t)
	// modify picks, then still needs something to change: the pick is what
	// the error is about.
	_, err := runCmdWithInput(t, "web\n", "--interactive", "config", "connection", "modify")
	if err == nil || !strings.Contains(err.Error(), "nothing to change") {
		t.Fatalf("modify: err = %v, want it to have picked and then found nothing to change", err)
	}
	captureStdout(t, func() {
		_, err = runCmdWithInput(t, "1\ny\n", "--interactive", "config", "connection", "remove")
	})
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, ok := loadState(t).Connections["api"]; ok {
		t.Fatal("api is still there after it was picked and confirmed")
	}
}

func TestNamesStillRequiredWhenNobodyCanBeAsked(t *testing.T) {
	isolatedHome(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"config", "server", "use"}, "config server use <name>"},
		{[]string{"config", "server", "modify"}, "config server modify <name> --host <host>"},
		{[]string{"config", "server", "remove"}, "config server remove <name>"},
		{[]string{"config", "connection", "add"}, "config connection add <name> --app <prefix> --service-port <port>"},
		{[]string{"config", "connection", "remove"}, "config connection remove <name>"},
		{[]string{"login"}, "accepts 1 arg(s), received 0"},
		{[]string{"logs"}, "accepts 1 arg(s), received 0"},
		{[]string{"admin", "user", "show"}, "accepts 1 arg(s), received 0"},
		{[]string{"admin", "role", "grant", "u1"}, "accepts 2 arg(s), received 1"},
		{[]string{"disconnect"}, "disconnect requires a tunnel name or --all"},
	} {
		_, err := runCmdWithInput(t, "answer\n", tc.args...)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%v: err = %v, want %q as before", tc.args, err, tc.want)
		}
	}
}

// --- login, logs, disconnect, admin ---

func TestInteractiveLoginWithNoServersSaysHowToAddOne(t *testing.T) {
	isolatedHome(t)
	_, err := runCmdWithInput(t, "x\n", "--interactive", "login")
	assertExitCode(t, err, exitcode.UsageConfigError)
	if !strings.Contains(err.Error(), "config server add") {
		t.Fatalf("err = %v, want the command that adds a server", err)
	}
}

func TestInteractiveLogsAndDisconnectAskOnlyWhenSomethingRuns(t *testing.T) {
	// No daemon in an isolated home, so nothing runs: say so rather than ask.
	isolatedHome(t)
	for _, args := range [][]string{{"logs"}, {"disconnect"}} {
		out, err := runCmdWithInput(t, "1\n", append([]string{"--interactive"}, args...)...)
		if err == nil || !strings.Contains(err.Error(), "no tunnels are running") {
			t.Errorf("%v: err = %v, want no tunnels are running", args, err)
		}
		if strings.Contains(out, "[1-") {
			t.Errorf("%v: asked to pick from nothing:\n%s", args, out)
		}
	}
}

func TestInteractiveAdminAsksForEachMissingID(t *testing.T) {
	// The CLI has no list of user ids, so they are typed; the command then
	// goes on to the server, which this home has none of.
	isolatedHome(t)
	out, err := runCmdWithInput(t, "u1\nadmin\n", "--interactive", "admin", "role", "grant")
	if !strings.Contains(out, "user id:") || !strings.Contains(out, "role:") {
		t.Errorf("want both ids asked for:\n%s", out)
	}
	if err == nil || strings.Contains(err.Error(), "accepts") {
		t.Fatalf("err = %v, want grant to have gone on past its arguments", err)
	}

	_, err = runCmdWithInput(t, "u1\n", "--interactive", "admin", "role", "grant")
	if err == nil || err.Error() != "accepts 2 arg(s), received 0" {
		t.Fatalf("unanswered: err = %v, want cobra's refusal", err)
	}
}

func TestInteractiveKeyRevocationAsksForTheRightKindOfKey(t *testing.T) {
	// Each revoke asks for the id of the key it revokes. The answer to the
	// [y/N] that follows is no, so nothing reaches a server.
	for _, tc := range []struct {
		kind, ask string
	}{
		{"devicekey", "device key id:"},
		{"apikey", "API key id:"},
	} {
		isolatedHome(t)
		out, _ := runCmdWithInput(t, "u1\nk1\nn\n", "--interactive", "admin", tc.kind, "revoke")
		if !strings.Contains(out, "user id:") || !strings.Contains(out, tc.ask) {
			t.Errorf("admin %s revoke: want %q asked:\n%s", tc.kind, tc.ask, out)
		}
	}
}

// --- CD-031: disconnect's missing name is exit 2 like every other ---

func TestDisconnectWithNoNameIsAUsageError(t *testing.T) {
	isolatedHome(t)
	_, err := runCmdWithInput(t, "", "disconnect")
	assertExitCode(t, err, exitcode.UsageConfigError)
	if err.Error() != "disconnect requires a tunnel name or --all" {
		t.Fatalf("err = %q; the wording was not meant to change", err)
	}
}
