//go:build windows

package daemon

import "syscall"

// detachedSysProcAttr detaches the daemon from the console that started it.
//
// Windows has no Setsid; the equivalent is DETACHED_PROCESS, which gives the
// child no console at all, plus CREATE_NEW_PROCESS_GROUP so a Ctrl-C in the
// invoking terminal is not delivered to it. Without these the daemon inherits
// the caller's console and takes the Ctrl-C that was meant for something else,
// which would close every tunnel on the machine.
const (
	detachedProcess       = 0x00000008
	createNewProcessGroup = 0x00000200
)

func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: detachedProcess | createNewProcessGroup,
		HideWindow:    true,
	}
}
