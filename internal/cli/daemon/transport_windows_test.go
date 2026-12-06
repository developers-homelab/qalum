//go:build windows && integration

package daemon

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAPipeThatDoesNotExistIsStillNotRunning(t *testing.T) {
	// The other half: no pipe at all is the stopped daemon CD-015 is about,
	// and it is answered at once, not after a dial timeout.
	start := time.Now()
	_, err := Connect(context.Background(), testSocketPath(t))
	if !errors.Is(err, ErrNoDaemon) {
		t.Fatalf("Connect to a missing pipe = %v, want ErrNoDaemon", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("reporting a missing pipe took %s", took)
	}
}
