package commands

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/remote"
)

// `config connection rename` with no daemon running: the rename and what
// moves with it are daemon.RenameConnection's (tested there); these hold the
// command to its words, its exit codes, the config it writes, and CD-015.

func TestRenameKeepsTheExclusionsAndStartsNoDaemon(t *testing.T) {
	isolatedHome(t)
	mustRun(t, "config", "connection", "add", "web", "--app", "shop", "--service-port", "3000")
	if _, err := remote.SetGlobalAllowed("web", "work", false); err != nil {
		t.Fatal(err)
	}

	var out string
	stdout := captureStdout(t, func() { out = mustRun(t, "config", "connection", "rename", "web", "store") })
	if !strings.Contains(stdout, `renamed connection "web" to "store"`) {
		t.Errorf("stdout = %q", stdout)
	}
	if out != "" {
		t.Errorf("stderr = %q, want nothing", out)
	}
	st := loadState(t)
	if _, ok := st.Connections["web"]; ok || st.Connections["store"].App != "shop" {
		t.Fatalf("connections = %+v", st.Connections)
	}
	f, err := remote.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !f.IsExcluded("store", "work") || f.IsExcluded("web", "work") {
		t.Fatalf("excluded = %+v, want store still excluded from work", f.Excluded)
	}

	// Checking for a running tunnel asked no daemon into being (CD-015).
	sock, err := daemon.DefaultSocketPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := daemon.Probe(context.Background(), sock); !errors.Is(err, daemon.ErrNoDaemon) {
		t.Fatalf("probe after rename = %v, want no daemon", err)
	}
}

func TestRenameRefusalsAreUsageErrors(t *testing.T) {
	isolatedHome(t)
	mustRun(t, "config", "connection", "add", "web", "--service-port", "3000")
	mustRun(t, "config", "connection", "add", "api", "--service-port", "4000")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"web", "api"}, `a connection named "api" already exists`},
		{[]string{"web", "web"}, `a connection named "web" already exists`},
		{[]string{"web", "  "}, `"  " cannot be a connection name`},
		{[]string{"nope", "x"}, `no connection named "nope"`},
		{[]string{"web", "x", "y"}, "config connection rename <name> <new-name>"},
		// Nobody to ask (CD-031): what is missing is named, no default.
		{[]string{"web"}, "config connection rename <name> <new-name>"},
		{nil, "config connection rename <name> <new-name>"},
	} {
		_, err := runCmd(t, append([]string{"config", "connection", "rename"}, c.args...)...)
		if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), c.want) {
			t.Errorf("rename %q = %v (code %d), want exit 2 saying %q", c.args, err, codeOf(err), c.want)
		}
	}
	st := loadState(t)
	if len(st.Connections) != 2 || st.Connections["web"].ServicePort != 3000 || st.Connections["api"].ServicePort != 4000 {
		t.Fatalf("a refused rename changed the config: %+v", st.Connections)
	}
}

func TestRenameAsksForWhatIsMissing(t *testing.T) {
	isolatedHome(t)
	mustRun(t, "config", "connection", "add", "web", "--service-port", "3000")
	var out string
	var err error
	captureStdout(t, func() {
		out, err = runCmdWithInput(t, "1\n \nstore\n", "--interactive", "config", "connection", "rename")
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// A blank answer is no answer, and is asked again.
	if strings.Count(out, `new name for "web":`) != 2 {
		t.Errorf("the questions were:\n%s", out)
	}
	if _, ok := loadState(t).Connections["store"]; !ok {
		t.Fatal("not renamed")
	}
}

func TestRenameInTheLocalConfig(t *testing.T) {
	dir := inLocal(t)
	mustRun(t, "config", "connection", "add", "shop", "--service-port", "5000", "--global")
	mustRun(t, "config", "init")
	path := filepath.Join(dir, ".qalum", "config")
	mustRun(t, "config", "connection", "add", "web", "--service-port", "3000")

	var out string
	captureStdout(t, func() { out = mustRun(t, "config", "connection", "rename", "web", "shop") })
	conns := readLocalJSON(t, path)["connections"].(map[string]any)
	if _, ok := conns["web"]; ok || conns["shop"] == nil {
		t.Fatalf("local connections = %v", conns)
	}
	if user := loadState(t); user.Connections["shop"].ServicePort != 5000 || len(user.Connections) != 1 {
		t.Fatalf("the user config changed: %+v", user.Connections)
	}
	// The user config's shop is shadowed here from now on (CD-091).
	if !strings.Contains(out, `the user config also has a connection named "shop"`) || !strings.Contains(out, path) {
		t.Errorf("no shadowing warning: %q", out)
	}

	// --global renames the user config's, and says the local one shadows
	// the new name.
	mustRun(t, "config", "connection", "add", "api", "--service-port", "4000", "--global")
	captureStdout(t, func() { out = mustRun(t, "config", "connection", "rename", "api", "shop2", "--global") })
	if out != "" {
		t.Errorf("unexpected warning %q", out)
	}
	mustRun(t, "config", "connection", "add", "shop3", "--service-port", "6000")
	captureStdout(t, func() { out = mustRun(t, "config", "connection", "rename", "shop2", "shop3", "--global") })
	if !strings.Contains(out, `the local config `+path+` also has a connection named "shop3"`) {
		t.Errorf("no shadowing warning: %q", out)
	}

	// A name only the other config has is said to be there.
	mustRun(t, "config", "connection", "add", "onlyhere", "--service-port", "7000")
	_, err := runCmd(t, "config", "connection", "rename", "onlyhere", "x", "--global")
	if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), "local config") {
		t.Fatalf("rename --global of a local config's connection = %v, want it to say where it is", err)
	}
}

func TestRenameHelpIsInEveryLanguage(t *testing.T) {
	isolatedHome(t)
	for lang, want := range map[string]string{"en": "Rename a saved connection", "zh-TW": "重新命名已儲存的連線",
		"ja": "保存済みの接続の名前を変更"} {
		out, err := runCmd(t, "--lang", lang, "config", "connection", "rename", "--help")
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("%s help = %v\n%s", lang, err, out)
		}
	}
}
