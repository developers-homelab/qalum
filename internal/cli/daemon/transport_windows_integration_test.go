//go:build windows && integration

package daemon

import (
	"context"
	"errors"
	"testing"
	"time"
)

// heldPipe is a daemon that holds its pipe and does not answer: the name
// exists, and nothing accepts on it.
func heldPipe(t *testing.T) string {
	t.Helper()
	path := testSocketPath(t)
	ln, err := listenIPC(path)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return path
}

func TestADaemonThatDoesNotAnswerIsNotReportedAsAbsent(t *testing.T) {
	// A pipe that exists is a daemon that exists. Dialling one that does not
	// accept in time used to come back as ErrNoDaemon, and `ps` turned that
	// into "no tunnels are running" -- exit 0, an empty table -- while the
	// daemon held a live tunnel that `connect` then refused to open again.
	path := heldPipe(t)

	_, err := Connect(context.Background(), path)
	if errors.Is(err, ErrNoDaemon) {
		t.Fatalf("a daemon that did not answer was reported as not running: %v", err)
	}
	if !errors.Is(err, ErrDaemonBusy) {
		t.Fatalf("Connect to a held pipe = %v, want ErrDaemonBusy", err)
	}

	// doctor asks through Probe, which must not call it absent either.
	if err := Probe(context.Background(), path); errors.Is(err, ErrNoDaemon) || !errors.Is(err, ErrDaemonBusy) {
		t.Fatalf("Probe of a held pipe = %v, want ErrDaemonBusy", err)
	}
}

func TestConnectWaitsForABusyDaemonInsteadOfStartingAnother(t *testing.T) {
	// A second daemon cannot bind a pipe the first one holds. Spawning one
	// was a process started only to fail, and the error the user got was
	// about starting a daemon rather than about the one that was there.
	// Spawning from this test binary is refused by guardAgainstRecursiveSpawn,
	// so an attempt would surface as that error instead of ErrDaemonBusy.
	path := heldPipe(t)
	old := busyWait
	busyWait = 2500 * time.Millisecond
	t.Cleanup(func() { busyWait = old })

	start := time.Now()
	_, err := ConnectOrSpawn(context.Background(), path)
	if !errors.Is(err, ErrDaemonBusy) {
		t.Fatalf("ConnectOrSpawn against a busy daemon = %v, want ErrDaemonBusy", err)
	}
	// It kept dialling for the wait, rather than giving up on the first try.
	if took := time.Since(start); took < busyWait {
		t.Fatalf("gave up after %s, want at least %s", took, busyWait)
	}
}
