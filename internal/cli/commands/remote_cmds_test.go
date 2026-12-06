package commands

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/remote"
)

func TestRemoteOnWithNoServerSaysHowToChooseOne(t *testing.T) {
	isolatedHome(t)
	_, _, err := runCLI(t, "remote", "on")
	assertExitCode(t, err, exitcode.UsageConfigError)
	if !strings.Contains(err.Error(), "--server") {
		t.Errorf("err = %v, want it to name --server", err)
	}
}

// RM-080: `remote manage on|off` is the owner's switch per server, written to
// remote.json without a daemon; on takes the server as `remote on` does, off
// takes any name; `remote status` shows it, --json included.
func TestRemoteManageTurnsTheConsolesConnectionManagementOnAndOff(t *testing.T) {
	isolatedHome(t)
	st := config.DefaultState()
	if err := st.AddServer(config.ServerEntry{Name: "work", Host: "https://work.example.com"}); err != nil {
		t.Fatal(err)
	}
	st.CurrentServer = "work"
	saveState(t, st)

	_, stderr, err := runCLI(t, "remote", "manage", "on")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "work's console may now add, change and remove") || !strings.Contains(stderr, "qalum remote on --server work") {
		t.Errorf("on = %q", stderr)
	}
	if f, err := remote.Load(); err != nil || !f.Manages("work") {
		t.Fatalf("remote.json after on = (%+v, %v)", f, err)
	}
	if _, stderr, _ := runCLI(t, "remote", "manage", "on", "--server", "work"); !strings.Contains(stderr, "may already") {
		t.Errorf("on again = %q", stderr)
	}

	stdout, _, err := runCLI(t, "remote", "status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Servers []struct {
			Server            string `json:"server"`
			ManageConnections bool   `json:"manage_connections"`
		} `json:"servers"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || len(got.Servers) != 1 || got.Servers[0].Server != "work" || !got.Servers[0].ManageConnections {
		t.Fatalf("status --json = %s (%v)", stdout, err)
	}
	if text, _, _ := runCLI(t, "remote", "status"); !strings.Contains(text, "connection management: on") {
		t.Errorf("status = %q", text)
	}

	// Refused before anything is written: a value that is neither, a server
	// that is not saved.
	_, _, err = runCLI(t, "remote", "manage", "maybe")
	assertExitCode(t, err, exitcode.UsageConfigError)
	_, _, err = runCLI(t, "remote", "manage", "on", "--server", "nowhere")
	assertExitCode(t, err, exitcode.UsageConfigError)
	if f, _ := remote.Load(); f.Manages("nowhere") || f.Manages("maybe") {
		t.Fatalf("a refused command wrote %+v", f.ManageConnections)
	}

	if _, stderr, err := runCLI(t, "remote", "manage", "off"); err != nil || !strings.Contains(stderr, "may no longer") {
		t.Fatalf("off = (%q, %v)", stderr, err)
	}
	if f, _ := remote.Load(); f.Manages("work") {
		t.Fatal("the switch is still on after off")
	}
	// Off for a name no longer saved is accepted, as `remote off` is.
	if _, stderr, err := runCLI(t, "remote", "manage", "off", "--server", "gone"); err != nil || !strings.Contains(stderr, "already may not") {
		t.Fatalf("off for an unsaved name = (%q, %v)", stderr, err)
	}
	if text, _, _ := runCLI(t, "remote", "status", "--server", "work"); !strings.Contains(text, "connection management: off") {
		t.Errorf("status after off = %q", text)
	}
}

func TestADaemonWithoutRemoteIsToldToBeRestarted(t *testing.T) {
	// A daemon from before this build answers /remote with the router's 404;
	// "no such endpoint" would send the user looking at the server instead.
	err := remoteDaemonError(&daemon.APIError{StatusCode: http.StatusNotFound, Code: daemon.ErrorNotFound,
		Message: "no such endpoint: /remote/work", ExitCode: exitcode.UsageConfigError})
	if err == nil || !strings.Contains(err.Error(), "qalum daemon restart") {
		t.Fatalf("err = %v", err)
	}
	// The daemon's own refusals keep their words and codes.
	err = remoteDaemonError(&daemon.APIError{StatusCode: http.StatusNotFound, Code: daemon.ErrorServerNotFound,
		Message: `no server named "x"`, ExitCode: exitcode.UsageConfigError})
	assertExitCode(t, err, exitcode.UsageConfigError)
}
