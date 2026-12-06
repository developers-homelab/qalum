//go:build !unix && !windows

package localport

import "context"

// WaitExit cannot wait anywhere else; it reports the process gone at once,
// so a follower stops forwarding rather than trusting a port it cannot watch.
func WaitExit(context.Context, int) <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}
