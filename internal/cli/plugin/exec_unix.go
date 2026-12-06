//go:build !windows

package plugin

import (
	"os"
	"os/exec"
	"syscall"
)

// caughtSignals are held off qalum while a plugin runs: qalum waits for
// the plugin and exits with its status instead of dying first.
var caughtSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT}

// forwarded reports whether a caught signal is passed on to the plugin. The
// terminal sends SIGINT, SIGQUIT and SIGHUP to the whole foreground process
// group, the plugin included; passing them on would deliver them twice.
// SIGTERM is sent to a process (kill, a service manager), so only qalum got it.
func forwarded(s os.Signal) bool { return s == syscall.SIGTERM }

func metadataSysProcAttr() *syscall.SysProcAttr { return nil }

// exitCode is the plugin's exit code, or 128 plus the signal that ended it,
// as a shell reports it.
func exitCode(ee *exec.ExitError) int {
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ee.ExitCode()
}
