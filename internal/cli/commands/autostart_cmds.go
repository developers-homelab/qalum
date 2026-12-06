package commands

import (
	"fmt"
	"github.com/developers-homelab/qalum/internal/cli/realpath"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/autostart"
	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/spf13/cobra"
)

// autostart_cmds.go is `qalum daemon autostart` (CD-122): start this config
// home's daemon when the machine starts, before anybody logs in, so the
// connections with a restart policy (CD-121) come up with it.

// autostartRunner runs the platform's commands; a seam for tests.
var autostartRunner autostart.Runner = autostart.ExecRunner

// autostartGOOS is the platform whose entry is made; a seam for tests.
var autostartGOOS = runtime.GOOS

func daemonAutostartCmd() *cobra.Command {
	c := &cobra.Command{Use: "autostart", Short: "Start the daemon when this machine starts"}
	var dryRun, jsonOut bool
	enable := &cobra.Command{
		Use:   "enable",
		Short: "Start this config home's daemon at boot, before anybody logs in",
		RunE:  func(cmd *cobra.Command, args []string) error { return autostartChange(cmd, true, dryRun) },
	}
	enable.Flags().BoolVar(&dryRun, "dry-run", false, "only say what would be done; change nothing")
	disable := &cobra.Command{
		Use:   "disable",
		Short: "Stop starting the daemon at boot",
		RunE:  func(cmd *cobra.Command, args []string) error { return autostartChange(cmd, false, dryRun) },
	}
	disable.Flags().BoolVar(&dryRun, "dry-run", false, "only say what would be done; change nothing")
	status := &cobra.Command{
		Use:   "status",
		Short: "Say whether the daemon starts at boot",
		RunE:  func(cmd *cobra.Command, args []string) error { return autostartStatus(cmd, jsonOut) },
	}
	status.Flags().BoolVar(&jsonOut, "json", false, "emit JSON output")
	c.AddCommand(enable, disable, status)
	return c
}

// autostartEntry is this config home's boot entry.
func autostartEntry() (autostart.Entry, error) {
	scope, err := daemon.SocketScope()
	if err != nil {
		return autostart.Entry{}, err
	}
	exe, err := executablePath()
	if err != nil {
		return autostart.Entry{}, err
	}
	if real, err := realpath.Of(exe); err == nil {
		exe = real
	}
	home, err := config.Home()
	if err != nil {
		return autostart.Entry{}, err
	}
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	u, err := user.Current()
	if err != nil {
		return autostart.Entry{}, err
	}
	who := u.Username
	if autostartGOOS == "windows" {
		who = u.Uid // the SID: a name can be renamed, a SID cannot
	}
	if i := strings.LastIndex(who, `\`); i >= 0 && autostartGOOS != "windows" {
		who = who[i+1:]
	}
	userHome, _ := os.UserHomeDir()
	return autostart.Entry{Scope: scope, Exe: exe, ConfigHome: home, User: who, Home: userHome}, nil
}

func autostartChange(cmd *cobra.Command, enable, dryRun bool) error {
	e, err := autostartEntry()
	if err != nil {
		return err
	}
	var plan autostart.Plan
	if enable {
		plan, err = autostart.EnablePlan(e, autostartGOOS, os.TempDir())
	} else {
		plan, err = autostart.DisablePlan(e, autostartGOOS)
	}
	if err != nil {
		return exitErr{msg: tr("daemon.autostart.unsupported", "OS", autostartGOOS), code: exitcode.UsageConfigError}
	}
	out := cmd.OutOrStdout()
	if dryRun {
		for _, f := range plan.Write {
			fmt.Fprintf(out, "# write %s\n%s\n", f.Path, printable(f.Content))
		}
		for _, p := range plan.Remove {
			fmt.Fprintf(out, "# remove %s\n", p)
		}
		for _, c := range plan.Run {
			fmt.Fprintf(out, "# run\n%s\n", strings.Join(c, " "))
		}
		for _, m := range plan.Manual {
			fmt.Fprintf(out, "# by hand\n%s\n", m)
		}
		return nil
	}
	if err := autostart.Apply(plan, autostartRunner); err != nil {
		hint := ""
		if autostartGOOS == "windows" {
			hint = "\n\n  " + tr("daemon.autostart.elevatedHint")
		}
		return exitErr{msg: tr("daemon.autostart.failed", "Err", err.Error()) + hint, code: exitcode.Unspecified}
	}
	if len(plan.Manual) > 0 {
		fmt.Fprintln(out, tr("daemon.autostart.manual"))
		for _, m := range plan.Manual {
			fmt.Fprintln(out, "  "+m)
		}
	} else if enable {
		fmt.Fprintln(cmd.ErrOrStderr(), tr("daemon.autostart.enabled", "Home", e.ConfigHome))
	} else {
		fmt.Fprintln(cmd.ErrOrStderr(), tr("daemon.autostart.disabled", "Home", e.ConfigHome))
	}
	for _, n := range plan.Notes {
		fmt.Fprintln(cmd.ErrOrStderr(), "  "+tr(n))
	}
	if enable && !anyRestartPolicy() {
		fmt.Fprintln(cmd.ErrOrStderr(), "\n  "+tr("daemon.autostart.noPolicy"))
	}
	return nil
}

func autostartStatus(cmd *cobra.Command, jsonOut bool) error {
	e, err := autostartEntry()
	if err != nil {
		return err
	}
	on, err := autostart.Enabled(e, autostartGOOS, autostartRunner)
	if err != nil {
		return exitErr{msg: tr("daemon.autostart.unsupported", "OS", autostartGOOS), code: exitcode.UsageConfigError}
	}
	if jsonOut {
		return emitJSON(map[string]any{"enabled": on, "config_home": e.ConfigHome})
	}
	if on {
		fmt.Println(tr("daemon.autostart.statusOn", "Home", e.ConfigHome))
	} else {
		fmt.Println(tr("daemon.autostart.statusOff", "Home", e.ConfigHome))
	}
	return nil
}

// anyRestartPolicy reports whether a saved connection would be opened by a
// daemon started at boot. Without one the boot daemon has nothing to do.
func anyRestartPolicy() bool {
	st, err := config.Load()
	if err != nil {
		return false
	}
	for _, c := range st.Connections {
		if c.Restart == config.RestartAlways || c.Restart == config.RestartUnlessStopped {
			return true
		}
	}
	return false
}

// printable shows a staged file in --dry-run: UTF-16 (the Windows task) as
// text.
func printable(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		var sb strings.Builder
		for i := 2; i+1 < len(b); i += 2 {
			sb.WriteRune(rune(uint16(b[i]) | uint16(b[i+1])<<8))
		}
		return sb.String()
	}
	return string(b)
}
