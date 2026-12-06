//go:build windows

package sockerr

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// What a Windows socket returns, with the syscall constants kept for errors
// that Go itself builds from them.
var (
	refused = []error{windows.WSAECONNREFUSED, syscall.ECONNREFUSED}
	dropped = []error{
		windows.WSAECONNRESET, windows.WSAECONNABORTED, windows.WSAEHOSTUNREACH, windows.WSAENETUNREACH,
		syscall.ECONNRESET, syscall.ECONNABORTED, syscall.EPIPE, syscall.EHOSTUNREACH, syscall.ENETUNREACH,
	}
)
