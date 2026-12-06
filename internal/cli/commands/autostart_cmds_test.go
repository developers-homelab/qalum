package commands

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

func TestARestartPolicyIsSavedWithTheConnection(t *testing.T) {
	// CD-121: set with config connection add|modify --restart.
	isolatedHome(t)
	if _, err := runCmd(t, "config", "connection", "add", "web", "--service-port", "3000", "--restart", "always"); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := runCmd(t, "config", "connection", "modify", "web", "--restart", "unless-stopped"); err != nil {
		t.Fatalf("modify: %v", err)
	}
	st, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Connections["web"].Restart; got != config.RestartUnlessStopped {
		t.Fatalf("restart = %q, want %q", got, config.RestartUnlessStopped)
	}
}

func TestARestartPolicyThatIsNotOneIsAUsageError(t *testing.T) {
	isolatedHome(t)
	_, err := runCmd(t, "config", "connection", "add", "web", "--service-port", "3000", "--restart", "sometimes")
	if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), "unless-stopped") {
		t.Fatalf("err = %v (code %d), want exit 2 naming the policies", err, codeOf(err))
	}
	if _, err := runCmd(t, "config", "connection", "add", "web", "--service-port", "3000"); err != nil {
		t.Fatal(err)
	}
	_, err = runCmd(t, "config", "connection", "modify", "web", "--restart", "sometimes")
	if codeOf(err) != exitcode.UsageConfigError {
		t.Fatalf("modify err = %v (code %d), want exit 2", err, codeOf(err))
	}
}

func TestARestartPolicyInALocalConfigIsRefused(t *testing.T) {
	// The daemon reads only the user config; a policy in a local config
	// config would be a setting that does nothing.
	dir := inLocal(t)
	writeLocal(t, dir, `{"connections":{}}`)
	_, err := runCmd(t, "config", "connection", "add", "web", "--service-port", "3000", "--restart", "always")
	if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), "--global") {
		t.Fatalf("err = %v (code %d), want exit 2 pointing at --global", err, codeOf(err))
	}
	if _, err := runCmd(t, "config", "connection", "add", "web", "--service-port", "3000", "--restart", "always", "--global"); err != nil {
		t.Fatalf("--global: %v", err)
	}
}

func TestAutostartDryRunChangesNothingAndShowsWhatItWouldDo(t *testing.T) {
	isolatedHome(t)
	prev := autostartGOOS
	autostartGOOS = "linux"
	t.Cleanup(func() { autostartGOOS = prev })
	var ran int
	prevRun := autostartRunner
	autostartRunner = func(string, ...string) ([]byte, error) { ran++; return nil, nil }
	t.Cleanup(func() { autostartRunner = prevRun })
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	out, err := runCmd(t, "daemon", "autostart", "enable", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# write ", "__daemon --config-home", "systemctl --user enable qalum-daemon-", "loginctl enable-linger"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run does not show %q:\n%s", want, out)
		}
	}
	if ran != 0 {
		t.Fatalf("a dry run ran %d commands", ran)
	}
	if entries, _ := os.ReadDir(os.Getenv("XDG_CONFIG_HOME")); len(entries) != 0 {
		t.Fatalf("a dry run wrote %v", entries)
	}
}

func TestAutostartEnableRunsThePlatformsCommandAndSaysWhenItNeedsElevation(t *testing.T) {
	isolatedHome(t)
	// windowsEnable joins tmp with `\`, so on Linux os.TempDir() ("/tmp") would
	// produce `/tmp\qalum-daemon-....xml` inside `/`. Point temp env vars at a
	// nested dir inside t.TempDir() so the write lands in a writable temp dir.
	tmp := filepath.Join(t.TempDir(), "win")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TEMP", tmp)
	t.Setenv("TMP", tmp)
	prev := autostartGOOS
	autostartGOOS = "windows"
	t.Cleanup(func() { autostartGOOS = prev })
	var got [][]string
	prevRun := autostartRunner
	autostartRunner = func(name string, args ...string) ([]byte, error) {
		got = append(got, append([]string{name}, args...))
		return []byte("ERROR: Access is denied."), errors.New("exit status 1")
	}
	t.Cleanup(func() { autostartRunner = prevRun })

	_, err := runCmd(t, "daemon", "autostart", "enable")
	if err == nil || !strings.Contains(err.Error(), "Access is denied") || !strings.Contains(err.Error(), "administrator") {
		t.Fatalf("err = %v, want the refusal and how to run it elevated", err)
	}
	if len(got) != 1 || got[0][0] != "schtasks" || got[0][1] != "/Create" || !strings.HasPrefix(got[0][3], `\qalum\daemon-`) {
		t.Fatalf("ran %q", got)
	}
}

func TestAutostartStatusAsksThePlatform(t *testing.T) {
	isolatedHome(t)
	prev := autostartGOOS
	autostartGOOS = "linux"
	t.Cleanup(func() { autostartGOOS = prev })
	prevRun := autostartRunner
	autostartRunner = func(name string, args ...string) ([]byte, error) { return []byte("enabled\n"), nil }
	t.Cleanup(func() { autostartRunner = prevRun })
	out, _, err := runCLI(t, "daemon", "autostart", "status", "--json")
	if err != nil || !strings.Contains(out, `"enabled": true`) {
		t.Fatalf("status = %q, %v", out, err)
	}
}
