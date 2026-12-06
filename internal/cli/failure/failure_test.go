package failure

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// This package answers one question — should the daemon try again — and two
// callers depend on the answer: the daemon's backoff loop (CLI-002) and
// `connect`'s exit code (CD-036). Getting it wrong in either direction is
// expensive: retrying a rejected credential invites lockout and floods the
// logs (CLI-003), while giving up on a dropped connection means a transient
// fault needs a human.

func TestAuthenticationFailuresAreTerminal(t *testing.T) {
	// CLI-003: the client MUST NOT treat a 401/403 as retryable with the same
	// credentials.
	for _, err := range []error{
		errors.New("invalid credential"),
		errors.New("credential revoked"),
		errors.New("credential expired"),
		errors.New("unauthorized"),
		errors.New("expected handshake response status code 101 but got 401"),
		errors.New("server returned 403"),
		fmt.Errorf("wrapped: %w", client.ErrRevoked),
	} {
		if got := Classify(err); got != exitcode.AuthFailed {
			t.Errorf("Classify(%q) = %d, want %d", err, got, exitcode.AuthFailed)
		}
		if Retryable(err) {
			t.Errorf("Retryable(%q) = true; retrying the same credential cannot help (CLI-003)", err)
		}
	}
}

func TestTransportFailuresAreRetryable(t *testing.T) {
	// The server was never reached, so nothing has been said about the
	// credential either way. CLI-002 reconnects.
	for _, err := range []error{
		errors.New("dial tcp 127.0.0.1:18080: connection refused"),
		errors.New("no such host"),
		errors.New("network is unreachable"),
		errors.New("i/o timeout"),
		errors.New("connection reset by peer"),
		errors.New("tls handshake timeout"),
		errors.New("connectex: No connection could be made because the target machine actively refused it"),
		context.DeadlineExceeded,
	} {
		if got := Classify(err); got != exitcode.ServerUnreachable {
			t.Errorf("Classify(%q) = %d, want %d", err, got, exitcode.ServerUnreachable)
		}
		if !Retryable(err) {
			t.Errorf("Retryable(%q) = false; an unreached server is the case retrying fixes", err)
		}
	}
}

func TestARefusedPrefixIsTerminalButNotAnAuthFailure(t *testing.T) {
	// CD-017: the server does not distinguish taken from reserved from
	// refused. What matters here is that the name is the problem, not the
	// credential — sending the user to `qalum login` would be wrong advice.
	err := errors.New("client: prefix refused by server")
	if got := Classify(err); got != exitcode.TunnelFailed {
		t.Fatalf("Classify = %d, want %d", got, exitcode.TunnelFailed)
	}
	if Retryable(err) {
		t.Fatal("a refused prefix was reported as retryable; the same name will be refused again")
	}
}

func TestATunnelClosedFromTheConsoleIsTerminalAndNotAnAuthFailure(t *testing.T) {
	// CN-054: somebody closed this tunnel on purpose. Reconnecting would undo
	// a deliberate action, and the credential is still perfectly good.
	err := fmt.Errorf("forward loop ended: %w", client.ErrClosedByOwner)
	if got := Classify(err); got != exitcode.TunnelFailed {
		t.Fatalf("Classify = %d, want %d", got, exitcode.TunnelFailed)
	}
	if Retryable(err) {
		t.Fatal("a tunnel closed from the console was reported as retryable")
	}
}

func TestAnUnclassifiedErrorIsNotRetried(t *testing.T) {
	// CD-036 puts an unrecognised error at 1 rather than confidently claiming
	// the credential is wrong. It must also not be retried: a daemon that
	// retries what it does not understand reconnects forever against something
	// no backoff will fix, which is the log flooding CLI-003 names.
	err := errors.New("something no table has an entry for")
	if got := Classify(err); got != exitcode.Unspecified {
		t.Fatalf("Classify = %d, want %d", got, exitcode.Unspecified)
	}
	if Retryable(err) {
		t.Fatal("an unclassified error was reported as retryable")
	}
	if !Terminal(err) {
		t.Fatal("an unclassified error should be terminal")
	}
}

func TestCancellationIsNotAFailure(t *testing.T) {
	// The user pressed Ctrl-C or ran `disconnect`. CD-036 has a code for it,
	// and it is not something to retry.
	if got := Classify(context.Canceled); got != exitcode.SIGINT {
		t.Fatalf("Classify(context.Canceled) = %d, want %d", got, exitcode.SIGINT)
	}
	if Retryable(context.Canceled) {
		t.Fatal("a cancelled context was reported as retryable")
	}
}

func TestNoErrorIsSuccess(t *testing.T) {
	if got := Classify(nil); got != exitcode.Success {
		t.Fatalf("Classify(nil) = %d, want %d", got, exitcode.Success)
	}
	if Terminal(nil) {
		t.Fatal("Terminal(nil) = true; there is no failure to be terminal about")
	}
}

func TestSentinelsWinOverTheErrorText(t *testing.T) {
	// A reason the protocol defines is not something to pattern-match out of a
	// string. ErrRevoked carries the word "revoked" today, but the sentinel is
	// what must decide — otherwise rewording the sentinel's message silently
	// reclassifies it.
	wrapped := fmt.Errorf("control channel closed: %w", client.ErrRevoked)
	if got := Classify(wrapped); got != exitcode.AuthFailed {
		t.Fatalf("Classify = %d, want %d", got, exitcode.AuthFailed)
	}
}

func TestATransportDropIsRetryableOnEveryPlatform(t *testing.T) {
	// CLI-002 exists so a dropped path does not need a human. The kernel's
	// wording for a dropped connection is not portable — Linux says
	// "connection reset by peer", Windows says "An existing connection was
	// forcibly closed by the remote host" — so classifying on the message
	// made a server restart retryable on one platform and terminal on the
	// other. Every tunnel on a Windows machine stayed dead after a deploy.
	for name, err := range map[string]error{
		"ECONNRESET wrapped by net":  fmt.Errorf("failed to read frame header: %w", &net.OpError{Op: "read", Err: syscall.ECONNRESET}),
		"EPIPE on write":             fmt.Errorf("write: %w", syscall.EPIPE),
		"connection aborted":         fmt.Errorf("read: %w", syscall.ECONNABORTED),
		"listener closed underneath": fmt.Errorf("accept: %w", net.ErrClosed),
		"truncated frame":            fmt.Errorf("frame: %w", io.ErrUnexpectedEOF),
		"peer hung up":               fmt.Errorf("read: %w", io.EOF),
	} {
		if got := Reason(err); got != CodeUnreachable {
			t.Errorf("%s: Reason = %q, want %q", name, got, CodeUnreachable)
		}
		if !Retryable(err) {
			t.Errorf("%s: Retryable = false; CLI-002 requires reconnecting from a dropped path", name)
		}
	}
}

func TestAnUnclassifiedErrorAfterEstablishingIsRetryable(t *testing.T) {
	// The credential was accepted and a prefix allocated moments ago, so
	// whatever broke afterwards is the path, not the request. Treating it as
	// terminal strands a tunnel that a restarted server would take straight
	// back — and the prefix is still reserved for it during the grace period.
	err := errors.New("wsarecv: an existing connection was forcibly closed by the remote host")
	if Retryable(err) {
		t.Skip("this error is already classified as a transport drop")
	}
	if !RetryableAfterEstablished(err) {
		t.Fatal("an unclassified error after establishing was treated as terminal")
	}
}

func TestASentinelStaysTerminalEvenAfterEstablishing(t *testing.T) {
	// CN-054 and ID-035 say explicitly that reconnecting is not wanted, so
	// "it was working a second ago" must not override them.
	for name, err := range map[string]error{
		"closed from the console": fmt.Errorf("ended: %w", client.ErrClosedByOwner),
		"credential revoked":      fmt.Errorf("ended: %w", client.ErrRevoked),
	} {
		if RetryableAfterEstablished(err) {
			t.Errorf("%s: reconnected against an explicit instruction not to", name)
		}
	}
}

func TestAProtocolMismatchIsTerminalEvenAfterEstablishing(t *testing.T) {
	// A server upgraded under a running tunnel across a wire protocol change
	// refuses every reconnect the same way; backing off for ever would hide
	// that one of the two binaries has to be upgraded. Exit 1, not 3: nothing
	// is wrong with the credential.
	err := fmt.Errorf("%w (server 1, this CLI 2); run the same qalum release on both", client.ErrProtocolMismatch)
	if got := Reason(err); got != CodeProtocolMismatch {
		t.Fatalf("Reason = %q, want %q", got, CodeProtocolMismatch)
	}
	if Retryable(err) || RetryableAfterEstablished(err) {
		t.Fatal("a protocol mismatch was retried")
	}
	if got := Classify(err); got != exitcode.Unspecified {
		t.Fatalf("exit code = %d, want %d", got, exitcode.Unspecified)
	}
}
