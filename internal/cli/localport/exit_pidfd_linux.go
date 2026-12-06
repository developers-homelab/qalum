//go:build linux

package localport

import (
	"context"

	"golang.org/x/sys/unix"
)

// waitPidfd waits on a pidfd, which the kernel makes readable when the
// process exits (Linux 5.3 and later). It reports false when there is no
// pidfd to wait on, and the caller polls instead; it also returns false if ctx
// ends first, which the caller's own loop then notices.
func waitPidfd(ctx context.Context, pid int) bool {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for ctx.Err() == nil {
		n, err := unix.Poll(fds, 250)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return false
		}
		if n > 0 {
			return true
		}
	}
	return false
}
