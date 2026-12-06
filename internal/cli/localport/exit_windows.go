//go:build windows

package localport

import (
	"context"

	"golang.org/x/sys/windows"
)

// WaitExit closes the returned channel when pid exits, or at once when it
// cannot be waited on (gone already, or not this user's to open). It stops
// waiting when ctx ends.
//
// The handle is held for the whole wait, which also keeps Windows from
// handing the PID to a new process before the wait has seen this one end.
func WaitExit(ctx context.Context, pid int) <-chan struct{} {
	done := make(chan struct{})
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		close(done)
		return done
	}
	go func() {
		defer windows.CloseHandle(h)
		for ctx.Err() == nil {
			ev, err := windows.WaitForSingleObject(h, 250)
			if err != nil || ev == windows.WAIT_OBJECT_0 {
				close(done)
				return
			}
		}
	}()
	return done
}
