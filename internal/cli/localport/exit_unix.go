//go:build unix

package localport

import (
	"context"
	"errors"
	"syscall"
	"time"
)

// exitPoll is how often a process is checked for on systems without a way to
// be told it ended. It bounds how long a tunnel can go on forwarding to a port
// its server has given up.
const exitPoll = 100 * time.Millisecond

// WaitExit closes the returned channel when pid exits, or at once when it is
// not there. It stops waiting when ctx ends.
func WaitExit(ctx context.Context, pid int) <-chan struct{} {
	done := make(chan struct{})
	if !alive(pid) {
		close(done)
		return done
	}
	go func() {
		if waitPidfd(ctx, pid) {
			close(done)
			return
		}
		t := time.NewTicker(exitPoll)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if !alive(pid) {
					close(done)
					return
				}
			}
		}
	}()
	return done
}

// alive reports whether pid exists. EPERM means it does, as somebody else's.
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
