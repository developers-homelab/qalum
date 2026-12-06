//go:build !windows

package daemon

import "syscall"

// detachedSysProcAttr puts the daemon in its own session on Linux and macOS,
// so it survives the shell that started it (C-1, §5.1). Without Setsid the
// daemon shares the invoking terminal's session and dies with it on hangup —
// which is precisely the property `connect` exists to provide.
func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
