// Package exitcode defines the CLI exit code taxonomy (CD-036). The taxonomy
// MUST distinguish retryable from terminal conditions so CI can decide whether
// re-running could help.
package exitcode

const (
	Success            = 0
	Unspecified        = 1
	UsageConfigError   = 2 // CD-031 / CD-032 (non-interactive missing/force)
	AuthFailed         = 3 // CLI-003 terminal; --no retry
	ServerUnreachable  = 4 // retryable
	TunnelFailed       = 5 // maybe
	LocalPortNotListen = 6
	DaemonStartFailed  = 7
	SIGINT             = 130
)
