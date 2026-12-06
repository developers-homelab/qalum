//go:build windows

package plugin

import (
	"os"
	"os/exec"
	"syscall"
)

// caughtSignals are held off qalum while a plugin runs. Windows delivers
// Ctrl-C (os.Interrupt) and closing the console (SIGTERM) to every process on
// the console, the plugin included, so none is passed on.
var caughtSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}

func forwarded(os.Signal) bool { return false }

// createNoWindow keeps a console plugin from opening a console window while it
// answers for its metadata through pipes.
const createNoWindow = 0x08000000

func metadataSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: createNoWindow, HideWindow: true}
}

// exitCode is the plugin's exit code as it is.
func exitCode(ee *exec.ExitError) int { return ee.ExitCode() }
