//go:build !windows

package sockerr

import "syscall"

var (
	refused = []error{syscall.ECONNREFUSED}
	dropped = []error{syscall.ECONNRESET, syscall.ECONNABORTED, syscall.EPIPE, syscall.EHOSTUNREACH, syscall.ENETUNREACH}
)
