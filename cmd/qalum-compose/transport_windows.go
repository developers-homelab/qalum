//go:build windows

package main

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// dialIPC opens the daemon's named pipe. go-winio retries a busy pipe until
// the deadline.
func dialIPC(ctx context.Context, endpoint string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	return winio.DialPipeContext(ctx, endpoint)
}

// isNotRunning: a named pipe exists only while its server holds it, so a pipe
// that is not there is exactly "no daemon".
func isNotRunning(err error) bool {
	return errors.Is(err, windows.ERROR_FILE_NOT_FOUND)
}

const dialTimeout = 2 * time.Second
