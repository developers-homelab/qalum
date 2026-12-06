//go:build integration

package daemon

import (
	"fmt"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

func TestAFirstAttemptTheServerCannotAnswerYetIsRetried(t *testing.T) {
	// A tunnel started while the server restarts, or while its cache is
	// down, gets a 409 for a challenge the server forgot or a 503. Neither
	// is about the credential; before they were named, a first attempt gave
	// up on them for good.
	for name, cause := range map[string]error{
		"503": fmt.Errorf("%w: got 503", client.ErrServerUnavailable),
		"409": fmt.Errorf("%w: got 409", client.ErrChallengeStale),
	} {
		t.Run(name, func(t *testing.T) {
			_, sock := startDaemon(t, Config{Dial: dialFails(cause)})
			c := dialTest(t, sock)
			tun, refused := connectReply(t, c, testSpec("demo"))
			if tun == nil || tun.State != StateReconnecting || !tun.Retryable {
				t.Fatalf("tunnel = %+v, want reconnecting and retryable", tun)
			}
			if refused == nil {
				t.Fatal("connect reported success while the server could not answer yet")
			}
			if refused.ExitCode != exitcode.ServerUnreachable {
				t.Fatalf("exit code = %d, want %d", refused.ExitCode, exitcode.ServerUnreachable)
			}
		})
	}
}
