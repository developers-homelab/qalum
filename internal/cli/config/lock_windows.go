//go:build windows

package config

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockFile is LockFileEx on the lock file's first byte, waiting for it. The
// lock goes with the handle, so a process that dies holding it holds nothing.
func lockFile(f *os.File, exclusive bool) error {
	var flags uint32
	if exclusive {
		flags = windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	var ol windows.Overlapped
	return windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &ol)
}

func unlockFile(f *os.File) error {
	var ol windows.Overlapped
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
}
