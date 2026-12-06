package failure

import (
	"errors"
	"fmt"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// A server that answers "not yet" -- 503 because its login-state cache is
// down, or 409 because it restarted and forgot the challenge this attempt
// signed -- has said nothing about the credential. Before these were named
// they fell through to CodeUnknown, which is terminal on a first attempt: a
// tunnel started while the server restarted gave up instead of retrying.

func TestAServerThatSaysNotYetIsRetried(t *testing.T) {
	for _, err := range []error{
		fmt.Errorf("%w: expected handshake response status code 101 but got 503", client.ErrServerUnavailable),
		fmt.Errorf("%w: expected handshake response status code 101 but got 409", client.ErrChallengeStale),
		fmt.Errorf("client: could not get a challenge: %w",
			&devicekey.ResponseError{Status: 503, Message: "the server cannot reach a service it needs; try again shortly"}),
	} {
		if got := Reason(err); got != CodeUnavailable {
			t.Errorf("Reason(%q) = %q, want %q", err, got, CodeUnavailable)
		}
		if !Retryable(err) {
			t.Errorf("Retryable(%q) = false; the next attempt, with a fresh challenge, can succeed", err)
		}
		if got := Classify(err); got != exitcode.ServerUnreachable {
			t.Errorf("Classify(%q) = %d, want %d (retry helps)", err, got, exitcode.ServerUnreachable)
		}
	}
}

func TestAChallengeRefusedForTheKeyIsStillAnAuthenticationFailure(t *testing.T) {
	// The challenge endpoint's 401 is an unknown or revoked key: CLI-003.
	err := fmt.Errorf("client: could not get a challenge: %w",
		&devicekey.ResponseError{Status: 401, Message: "this device key is not registered or has been revoked; run qalum login again"})
	if Retryable(err) || Classify(err) != exitcode.AuthFailed {
		t.Fatalf("Retryable = %v, Classify = %d; want terminal and %d", Retryable(err), Classify(err), exitcode.AuthFailed)
	}
}

func TestNotYetIsAlsoRetriedAfterATunnelWasUp(t *testing.T) {
	if !RetryableAfterEstablished(fmt.Errorf("%w: got 503", client.ErrServerUnavailable)) {
		t.Fatal("an established tunnel gave up on a 503")
	}
	// The sentinels that mean "do not come back" still win.
	if RetryableAfterEstablished(errors.Join(client.ErrRevoked)) {
		t.Fatal("a revoked credential was retried")
	}
}
