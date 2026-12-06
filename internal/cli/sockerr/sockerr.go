// Package sockerr names socket failures by what happened, the same way on
// every platform.
//
// The syscall constants are what Unix kernels return. A Windows socket returns
// its own WSA codes instead -- 10061 for a refused connection, 10054 for a
// reset -- and the constants do not match them:
// errors.Is(WSAECONNRESET, syscall.ECONNRESET) is false. A check written
// against the constants alone is silently wrong on Windows, and a test that
// builds syscall.ECONNRESET by hand passes there all the same.
package sockerr

import "errors"

// Refused reports whether the other end refused the connection: something
// answered for the address and nothing accepts connections on that port.
func Refused(err error) bool { return isAny(err, refused) }

// Dropped reports whether an established connection went away -- reset,
// aborted, or the pipe broken under a write -- or the path to the host is
// gone.
func Dropped(err error) bool { return isAny(err, dropped) }

func isAny(err error, targets []error) bool {
	if err == nil {
		return false
	}
	for _, target := range targets {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}
