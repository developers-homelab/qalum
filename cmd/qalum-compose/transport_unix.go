//go:build !windows

package main

import (
	"context"
	"errors"
	"net"
	"os"
	"syscall"
	"time"
)

// dialIPC connects to the daemon's Unix socket.
func dialIPC(ctx context.Context, endpoint string) (net.Conn, error) {
	d := &net.Dialer{Timeout: dialTimeout}
	return d.DialContext(ctx, "unix", endpoint)
}

// isNotRunning: no socket file, or a socket nothing listens behind (one a
// daemon that crashed left; the daemon removes it when it next starts).
func isNotRunning(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ENOENT) ||
		os.IsNotExist(err)
}

const dialTimeout = 2 * time.Second
