//go:build !windows

package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// This file is the Unix transport — Linux and macOS both build it. Windows
// uses a named pipe in transport_windows.go. The two files expose the same
// handful of functions so nothing above them has to know which platform it is
// on.

// listenIPC binds the Unix domain socket. Binding IS the mutual exclusion
// required by CD-010: bind fails with EADDRINUSE when the path already exists,
// so there is no window between deciding the path is free and taking it. The
// old code removed the path first and then bound, which reopened exactly the
// race CD-010 names.
func listenIPC(path string) (net.Listener, error) {
	if err := checkSunPath(path); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// CD-012: the socket carries authenticated tunnel control, so 0600. The
	// parent directory is already 0700, so the moment between bind and chmod
	// exposes nothing.
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

// dialIPC connects to a listening daemon.
func dialIPC(ctx context.Context, path string) (net.Conn, error) {
	d := &net.Dialer{Timeout: dialTimeout}
	return d.DialContext(ctx, "unix", path)
}

// removeStale unlinks a socket left behind by a daemon that crashed or a
// machine that rebooted (CD-011). A Unix socket outlives its process, so this
// is the case that needs cleaning up.
func removeStale(path string) { _ = os.Remove(path) }

// socketExists reports whether a socket file is present, which on Unix is what
// distinguishes "no daemon has ever run" from "a daemon left this behind".
func socketExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// isStale reports whether a dial failure is the one CD-011 names: ECONNREFUSED
// against a socket path that still exists, so nothing is listening behind it.
func isStale(path string, dialErr error) bool {
	return errors.Is(dialErr, syscall.ECONNREFUSED) && socketExists(path)
}

// isAddrInUse reports whether another daemon already holds the socket. CD-010
// turns this into "someone else won the race", not an error.
func isAddrInUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, syscall.EEXIST)
}

// isNotRunning reports whether a dial failure means no daemon is listening, as
// opposed to one that is listening and refusing us.
func isNotRunning(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ENOENT) ||
		os.IsNotExist(err)
}

// isBusy reports a daemon that is listening and did not take the connection
// in time: a dial that ran out of time, or EAGAIN from a full backlog.
func isBusy(err error) bool {
	var ne net.Error
	return errors.Is(err, syscall.EAGAIN) ||
		errors.Is(err, context.DeadlineExceeded) ||
		(errors.As(err, &ne) && ne.Timeout())
}

// socketPathFor is the config home's socket (CD-012): `<home>/run/daemon.sock`,
// in a directory created 0700. It lives in the config home, as Docker's
// rootless socket lives in a directory of the user's, so it is the same path
// for the CLI, for a daemon started at boot with no $TMPDIR or
// $XDG_RUNTIME_DIR, and for any other client: nothing about the session that
// asks changes the answer. CD-010 scopes the daemon to a config home, and so
// does the path; the scope is not needed to tell two homes apart.
func socketPathFor(home, _ string) (string, error) {
	p := filepath.Join(home, "run", "daemon.sock")
	if err := checkSunPath(p); err != nil {
		return "", err
	}
	return p, nil
}

// maxSunPath is the usable length of sockaddr_un.sun_path, which is a
// fixed-size array in the kernel and differs per platform: 104 bytes on
// macOS and the BSDs, 108 on Linux, both including the terminating NUL.
//
// Exceeding it does not fail as "path too long" anywhere the user would look —
// bind reports "invalid argument", which reads as a bug in qalum rather
// than a long path. A config home deep enough to push `run/daemon.sock` past it
// is the case this has to catch now.
func maxSunPath() int {
	if runtime.GOOS == "linux" {
		return 108 - 1
	}
	return 104 - 1
}

func checkSunPath(path string) error {
	if len(path) <= maxSunPath() {
		return nil
	}
	return fmt.Errorf(
		"daemon socket path is %d bytes, over this platform's %d-byte limit: %s\n"+
			"use a shorter QALUM_CONFIG_HOME",
		len(path), maxSunPath(), path)
}

const dialTimeout = 2 * time.Second

// isPipeGone has nothing to add on Unix: a socket that went away is ECONNRESET
// or EPIPE, which isConnGone already checks.
func isPipeGone(error) bool { return false }
