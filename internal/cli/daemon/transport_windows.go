//go:build windows

package daemon

import (
	"context"
	"errors"
	"net"
	"os/user"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// CD-012 asks for a named pipe with an ACL equivalent to the Unix socket's
// 0600. The previous code returned a pipe path from DefaultSocketPath and then
// handed it to net.Listen("tcp", ...), which cannot work — and had it worked,
// a loopback port is reachable by every account on the machine, which is not
// equivalent to 0600 at all.
//
// listenIPC creates the pipe as the FIRST instance, so creation fails when one
// already exists. That is the exclusive creation CD-010 requires, with no
// check-then-bind window.
func listenIPC(path string) (net.Listener, error) {
	sddl, err := ownerOnlySDDL()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: sddl})
}

// ownerOnlySDDL grants full control to the invoking user and to LocalSystem,
// and denies inheritance so nothing widens it. Naming the user's SID rather
// than a well-known alias is what makes it equivalent to 0600: another
// interactive account on the same machine gets no access.
func ownerOnlySDDL() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	// user.Current().Uid is the SID string on Windows.
	return "D:P(A;;GA;;;" + u.Uid + ")(A;;GA;;;SY)", nil
}

func dialIPC(ctx context.Context, path string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	return winio.DialPipeContext(ctx, path)
}

// removeStale is a no-op on Windows: a named pipe exists only while its server
// process holds it, so there is no stale entry to unlink. CD-011's cleanup is
// a Unix-only concern.
func removeStale(string) {}

// socketExists probes the pipe rather than the filesystem — a pipe has no
// directory entry to stat.
func socketExists(path string) bool {
	c, err := winio.DialPipe(path, durationPtr(200*time.Millisecond))
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func durationPtr(d time.Duration) *time.Duration { return &d }

// isStale is always false on Windows, for the same reason removeStale is a
// no-op: a pipe that has no server does not exist.
func isStale(string, error) bool { return false }

// isAddrInUse reports whether pipe creation lost the race to another daemon.
// FILE_CREATE on an existing pipe reports a name collision; ERROR_ACCESS_DENIED
// is what the Win32 layer surfaces for the same situation.
func isAddrInUse(err error) bool {
	return errors.Is(err, windows.ERROR_ALREADY_EXISTS) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_PIPE_BUSY) ||
		errors.Is(err, windows.STATUS_OBJECT_NAME_COLLISION)
}

// isNotRunning reports whether no pipe of this name exists, which on Windows
// is exactly "no daemon": the pipe lives only while its server holds it.
func isNotRunning(err error) bool {
	return errors.Is(err, windows.ERROR_FILE_NOT_FOUND)
}

// isBusy reports a pipe that exists and did not take the connection in time.
// go-winio retries ERROR_PIPE_BUSY until the dial's deadline and returns any
// other error at once, so a timeout means the pipe was there all along. These
// were in isNotRunning, and a daemon slow to accept was reported as absent.
func isBusy(err error) bool {
	return errors.Is(err, windows.ERROR_PIPE_BUSY) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, winio.ErrTimeout)
}

// socketPathFor builds the per-config-home pipe name. CD-010 scopes the daemon
// to a config home; the pipe namespace is machine-global, so the scope has to
// be in the name or two homes would fight over one daemon. The scope is the
// first 8 hex digits of the SHA-256 of the config home's absolute, cleaned
// path (SocketScope).
func socketPathFor(_, scope string) (string, error) {
	return `\\.\pipe\qalum-daemon-` + scope, nil
}

// checkSunPath has nothing to check on Windows: a pipe name is not bound by
// sockaddr_un.
func checkSunPath(string) error { return nil }

const dialTimeout = 2 * time.Second

// isPipeGone reports a pipe whose other end went away mid-exchange.
func isPipeGone(err error) bool {
	return errors.Is(err, windows.ERROR_BROKEN_PIPE) ||
		errors.Is(err, windows.ERROR_NO_DATA) ||
		errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) ||
		errors.Is(err, winio.ErrFileClosed)
}
