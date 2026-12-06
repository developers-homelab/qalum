package commands

import (
	"bytes"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/localport"
	"github.com/spf13/cobra"
)

// machine replaces the listing with ls for one test.
func machine(t *testing.T, ls ...localport.Listener) {
	t.Helper()
	prev := listListeners
	listListeners = func() ([]localport.Listener, error) { return ls, nil }
	t.Cleanup(func() { listListeners = prev })
}

// connectCmdFor is `connect` with its flags parsed from args and input to
// answer with, for calling resolveAutoPort the way the command does.
func connectCmdFor(t *testing.T, input string, args ...string) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	root := New()
	t.Cleanup(func() { setResolvedLang("") })
	c, _, err := root.Find([]string{"connect"})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	c.SetIn(strings.NewReader(input))
	c.SetOut(&out)
	c.SetErr(&out)
	if err := c.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	return c, &out
}

var lo = netip.MustParseAddr("127.0.0.1")

func autoLocal(t *testing.T) (local, web, other string) {
	t.Helper()
	isolatedHome(t)
	base := t.TempDir()
	local = filepath.Join(base, "repo")
	web = filepath.Join(local, "apps", "web")
	other = filepath.Join(base, "elsewhere")
	for _, d := range []string{web, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return local, web, other
}

func autoConn(local string) (config.ConnectionEntry, config.Auto) {
	c := config.ConnectionEntry{Name: "web", ServiceAuto: true, LocalRoot: local}
	a, _, _ := c.AutoFor()
	return c, a
}

func TestAutoPortTakesTheLocalConfigsServerNotTheOneThatHeldItsPort(t *testing.T) {
	// CD-095: the dev server moved to 5174 because another local holds
	// 5173; the tunnel must reach the dev server.
	local, web, other := autoLocal(t)
	machine(t,
		localport.Listener{Port: 5173, Addr: lo, PID: 100, Name: "node", Cwd: other},
		localport.Listener{Port: 5174, Addr: lo, PID: 200, Name: "node", Cwd: web},
	)
	conn, a := autoConn(local)
	cmd, _ := connectCmdFor(t, "")
	spec, found, err := resolveAutoPort(cmd, conn, a, "proj/.qalum/config", false)
	if err != nil {
		t.Fatal(err)
	}
	if found.Port != 5174 || found.Host != "127.0.0.1" || spec.PID != 200 || spec.Process != "node" ||
		!config.SamePath(spec.Dir, local) {
		t.Errorf("found %+v, spec %+v", found, spec)
	}
}

func TestAutoPortWithNothingListeningIsExit6(t *testing.T) {
	local, _, other := autoLocal(t)
	machine(t,
		localport.Listener{Port: 5173, Addr: lo, PID: 100, Cwd: other},
		localport.Listener{Port: 8000, Addr: lo, PID: 300, CwdErr: os.ErrPermission},
	)
	conn, a := autoConn(local)
	cmd, _ := connectCmdFor(t, "")
	_, _, err := resolveAutoPort(cmd, conn, a, "f", false)
	if codeOf(err) != exitcode.LocalPortNotListen || !strings.Contains(err.Error(), local) ||
		!strings.Contains(err.Error(), "1 listening processes could not be inspected") {
		t.Fatalf("err = %v (code %d), want exit 6 naming the directory and the uninspected process", err, codeOf(err))
	}
}

func TestAutoPortWithSeveralServersAndNobodyToAskIsExit2ListingThem(t *testing.T) {
	local, web, _ := autoLocal(t)
	machine(t,
		localport.Listener{Port: 5173, Addr: lo, PID: 200, Name: "node", Cwd: web},
		localport.Listener{Port: 9229, Addr: lo, PID: 200, Name: "node", Cwd: web}, // the debugger
	)
	conn, a := autoConn(local)
	for _, tc := range []struct {
		name string
		args []string
		json bool
	}{
		{"not interactive", []string{"--no-interactive"}, false},
		{"--json", []string{"--interactive"}, true}, // a stream for a program: nobody to ask
	} {
		cmd, out := connectCmdFor(t, "1\n", tc.args...)
		_, _, err := resolveAutoPort(cmd, conn, a, "repo/.qalum/config", tc.json)
		if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), "5173") ||
			!strings.Contains(err.Error(), "9229") || !strings.Contains(err.Error(), "repo/.qalum/config") {
			t.Errorf("%s: err = %v (code %d), want exit 2 listing both and naming the file", tc.name, err, codeOf(err))
		}
		if out.Len() != 0 {
			t.Errorf("%s: asked anyway: %q", tc.name, out.String())
		}
	}
}

func TestAutoPortWithSeveralServersAsksWhenItCan(t *testing.T) {
	// The user's choice, for this run, when somebody is there to make it.
	local, web, _ := autoLocal(t)
	machine(t,
		localport.Listener{Port: 5173, Addr: lo, PID: 200, Name: "node", Cwd: web},
		localport.Listener{Port: 9229, Addr: lo, PID: 201, Name: "node", Cwd: web},
	)
	conn, a := autoConn(local)
	cmd, out := connectCmdFor(t, "2\n", "--interactive")
	spec, found, err := resolveAutoPort(cmd, conn, a, "f", false)
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if found.Port != 9229 || spec.PID != 201 {
		t.Errorf("picked %+v, want the second listed", found)
	}
	if !strings.Contains(out.String(), "5173") || !strings.Contains(out.String(), "9229") {
		t.Errorf("the question did not list both: %q", out)
	}

	// An unanswered question is the non-interactive failure, not a guess.
	cmd, _ = connectCmdFor(t, "", "--interactive")
	if _, _, err := resolveAutoPort(cmd, conn, a, "f", false); codeOf(err) != exitcode.UsageConfigError {
		t.Errorf("no answer = %v, want exit 2", err)
	}
}

func TestAutoPortIsRefusedOutsideALocalConfig(t *testing.T) {
	// CD-094: in the user config there is no local config to look in.
	isolatedHome(t)
	saveState(t, &config.State{Connections: map[string]config.ConnectionEntry{}, Servers: map[string]config.ServerEntry{}})
	path := filepath.Join(os.Getenv("QALUM_CONFIG_HOME"), "config")
	if err := os.WriteFile(path, []byte(`{"connections":{"web":{"name":"web","servicePort":"auto"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := runCmd(t, "connect", "web")
	if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), "local config") {
		t.Fatalf("err = %v (code %d), want exit 2 pointing to a local config", err, codeOf(err))
	}
}

func TestPsShowsAnAutomaticPortAndAWaitingTunnel(t *testing.T) {
	// CD-099.
	row := daemon.TunnelInfo{Name: "web", State: daemon.StateConnected, LocalAuto: true, LocalHost: "::1", Local: 5174}
	if got := psLocal(row); got != "5174 auto" {
		t.Errorf("LOCAL = %q, want 5174 auto", got)
	}
	row.Waiting, row.Local = true, 0
	if got := psLocal(row); got != "auto" {
		t.Errorf("waiting LOCAL = %q, want auto", got)
	}
	if got := psStatus(row); !strings.Contains(got, "waiting for the local service") {
		t.Errorf("waiting STATUS = %q", got)
	}
	// A fixed port renders as it always has.
	if got := psLocal(daemon.TunnelInfo{Local: 3000}); got != "3000" {
		t.Errorf("fixed LOCAL = %q", got)
	}
}

func TestDoctorLooksForAnAutomaticPort(t *testing.T) {
	local, web, _ := autoLocal(t)
	machine(t, localport.Listener{Port: 5174, Addr: lo, PID: 200, Name: "node", Cwd: web})
	conn, _ := autoConn(local)
	r, found, isAuto := doctorAutoCheck("connection:web", conn)
	if !isAuto || r.Status != "ok" || found.Port != 5174 || !strings.Contains(r.Message, "5174") {
		t.Errorf("doctor = %+v, %+v, %v", r, found, isAuto)
	}
	machine(t)
	if r, found, _ := doctorAutoCheck("connection:web", conn); r.Status != "fail" || found.Port != 0 {
		t.Errorf("doctor with nothing listening = %+v", r)
	}
}
