// Package failure classifies a tunnel failure: what kind it is, what exit code
// it maps to (CD-036), and whether retrying could help (CLI-002 / CLI-003).
//
// It is its own package because several callers need the same answer and must
// not diverge: the daemon decides whether to back off (invariant 6), `connect`
// reports an exit code, and the CLI picks the corrective hint to print. Had
// this stayed in one of them, the others would have grown their own copies,
// and the first disagreement would look exactly like the bug CD-021 exists to
// prevent — a dead tunnel presented as one still trying.
package failure

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/sockerr"
)

// Code names what went wrong, at the granularity the CLI needs to give advice.
//
// It exists because the exit-code taxonomy is deliberately coarser than the
// advice: a prefix the server refused and a tunnel somebody closed from the
// console are both CD-036's `5`, but telling the second user to "try another
// name" sends them to change something that was never wrong (CN-054).
type Code string

const (
	CodeNone          Code = ""
	CodeCancelled     Code = "cancelled"
	CodeClosedByOwner Code = "closed_by_owner"
	CodeRevoked       Code = "revoked"
	CodePrefixRefused Code = "prefix_refused"
	CodeAuth          Code = "auth"
	CodeUnreachable   Code = "unreachable"
	// CodeUnavailable is the server answering that it cannot answer yet: a
	// 503 (its login-state cache is down, ID-081) or a 409 for a challenge it
	// no longer holds (it restarted between issuing and checking it). Like an
	// unreachable server, nothing was said about the credential, and the next
	// attempt -- with a fresh challenge -- can succeed.
	CodeUnavailable Code = "unavailable"
	// CodeProtocolMismatch is a CLI and a server on different qalum
	// releases across a wire protocol change (protocol.ProtocolVersion). No
	// retry makes them agree, including for a tunnel that was up before the
	// server was upgraded: one of the two has to be upgraded.
	CodeProtocolMismatch Code = "protocol_mismatch"
	CodeUnknown          Code = "unknown"
)

// Reason classifies a failure. It is the single table; Classify and Retryable
// are views onto it, so a new case cannot be added to one and forgotten in the
// others.
func Reason(err error) Code {
	if err == nil {
		return CodeNone
	}
	if errors.Is(err, context.Canceled) {
		return CodeCancelled
	}
	// Sentinels first: a reason the protocol defines is not something to
	// pattern-match out of an error string. ErrRevoked happens to contain the
	// word "revoked" today, but if the sentinel decided by its text then
	// rewording the message would silently reclassify it.
	switch {
	case errors.Is(err, client.ErrClosedByOwner):
		return CodeClosedByOwner
	case errors.Is(err, client.ErrRevoked):
		return CodeRevoked
	case errors.Is(err, client.ErrServerUnavailable), errors.Is(err, client.ErrChallengeStale):
		return CodeUnavailable
	case errors.Is(err, client.ErrProtocolMismatch):
		return CodeProtocolMismatch
	}
	// The challenge is fetched before the upgrade, so a server that cannot
	// issue one answers there: 503 is the same "not yet" as on the upgrade,
	// and 401 is the key being unknown or revoked.
	var refused *devicekey.ResponseError
	if errors.As(err, &refused) {
		switch refused.Status {
		case 502, 503, 504:
			return CodeUnavailable
		case 401, 403:
			return CodeAuth
		}
	}

	// Transport drops first, by errno rather than by message. The kernel's
	// wording is not portable: Linux says "connection reset by peer" and
	// Windows says "An existing connection was forcibly closed by the remote
	// host". Matching English text meant a server restart was retryable on one
	// platform and terminal on the other.
	if isTransportDrop(err) {
		return CodeUnreachable
	}

	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "prefix refused"):
		return CodePrefixRefused

	// Authentication: the credential was presented and rejected. Retrying
	// with the same one cannot help (CLI-003).
	case strings.Contains(msg, "invalid credential"),
		strings.Contains(msg, "credential revoked"),
		strings.Contains(msg, "credential expired"),
		strings.Contains(msg, "unauthorized"),
		strings.Contains(msg, "401"),
		strings.Contains(msg, "403"):
		return CodeAuth

	// Transport: the server was never reached, so nothing has been said about
	// the credential either way. Retrying does help.
	case strings.Contains(msg, "connection refused"),
		strings.Contains(msg, "no such host"),
		strings.Contains(msg, "network is unreachable"),
		strings.Contains(msg, "host is unreachable"),
		strings.Contains(msg, "i/o timeout"),
		strings.Contains(msg, "connection reset"),
		strings.Contains(msg, "tls handshake"),
		strings.Contains(msg, "certificate"),
		strings.Contains(msg, "actively refused"),
		strings.Contains(msg, "dial tcp"),
		errors.Is(err, context.DeadlineExceeded):
		return CodeUnreachable
	}
	return CodeUnknown
}

// Classify maps a failure onto CD-036's exit codes. The distinction that
// matters is retryability: 3 tells a caller its credentials are wrong and to
// stop, 4 tells it the server was unreachable and to try again.
func Classify(err error) int {
	switch Reason(err) {
	case CodeNone:
		return exitcode.Success
	case CodeCancelled:
		return exitcode.SIGINT
	case CodeAuth, CodeRevoked:
		return exitcode.AuthFailed
	case CodeUnreachable, CodeUnavailable:
		return exitcode.ServerUnreachable
	case CodePrefixRefused, CodeClosedByOwner:
		// CD-017: the server does not distinguish taken from reserved from
		// refused, and a tunnel closed from the console is terminal for a
		// different reason — but both are "the tunnel did not stay up", not a
		// statement about the credential.
		return exitcode.TunnelFailed
	}
	// CD-036: an error the client cannot classify is 1, not a confident claim
	// that the user's credentials are wrong.
	return exitcode.Unspecified
}

// isTransportDrop reports whether the error is the connection going away,
// whatever the platform calls it. sockerr carries the Windows codes: the
// syscall constants alone never match what a Windows socket returns.
func isTransportDrop(err error) bool {
	switch {
	case sockerr.Dropped(err),
		sockerr.Refused(err),
		errors.Is(err, net.ErrClosed),
		errors.Is(err, io.ErrUnexpectedEOF),
		errors.Is(err, io.EOF):
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return false
}

// RetryableAfterEstablished decides whether a tunnel that had already come up
// should reconnect.
//
// Once the server has accepted the credential and allocated a prefix, anything
// that breaks afterwards is the path, not the request: the credential was
// good a moment ago and the prefix is ours for the grace period. So an error
// this package cannot classify is retryable HERE even though it is terminal
// for a first attempt, where an unrecognised error might well mean the request
// itself was wrong.
//
// Sentinels still win. A tunnel closed from the console (CN-054) or a revoked
// credential (ID-035) is terminal no matter how far it got, because those say
// explicitly that reconnecting is not wanted.
func RetryableAfterEstablished(err error) bool {
	if Retryable(err) {
		return true
	}
	return Reason(err) == CodeUnknown
}

// Retryable reports whether the daemon should back off and try again
// (CLI-002), or stop in the terminal `failed` state (CLI-003, CD-020).
//
// Only a server that was not reached, or that said "not yet", is retryable.
// An unclassified error is NOT: a daemon that retries what it does not understand reconnects forever against a
// condition no backoff will fix, which is the log flooding CLI-003 names. The
// tunnel entering `failed` puts the reason in front of the user instead.
func Retryable(err error) bool {
	switch Reason(err) {
	case CodeUnreachable, CodeUnavailable:
		return true
	}
	return false
}

// Terminal is the inverse of Retryable for a non-nil error, spelled out so
// call sites read as the state they are choosing (CD-020).
func Terminal(err error) bool { return err != nil && !Retryable(err) }
