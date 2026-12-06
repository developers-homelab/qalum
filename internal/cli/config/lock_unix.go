//go:build !windows

package config

import (
	"os"

	"golang.org/x/sys/unix"
)

// lockFile is flock(2): advisory, whole-file, released when the descriptor
// closes, so a process that dies holding it holds nothing.
func lockFile(f *os.File, exclusive bool) error {
	how := unix.LOCK_SH
	if exclusive {
		how = unix.LOCK_EX
	}
	for {
		err := unix.Flock(int(f.Fd()), how)
		if err != unix.EINTR {
			return err
		}
	}
}

func unlockFile(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_UN) }
