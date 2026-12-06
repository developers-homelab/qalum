//go:build unix && !linux

package localport

import "context"

// waitPidfd has nothing to wait on outside Linux; WaitExit polls.
func waitPidfd(context.Context, int) bool { return false }
