//go:build integration

package wire

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

// acquireAsync runs Acquire in the background and reports its result.
func acquireAsync(ctx context.Context, s *Stream, n int) <-chan error {
	done := make(chan error, 1)
	go func() { done <- s.Acquire(ctx, n) }()
	return done
}

func TestASenderStaysWithinTheWindowUntilCreditComes(t *testing.T) {
	m, _, s := flowMux()
	t.Cleanup(func() { m.Unregister("s-1") })
	if err := s.Acquire(context.Background(), protocol.StreamWindow); err != nil {
		t.Fatalf("the first window's worth: %v", err)
	}
	waiting := acquireAsync(context.Background(), s, 1024)
	select {
	case err := <-waiting:
		t.Fatalf("sent past the window: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	m.Deliver(Frame{T: TypeWindow, SID: "s-1", Window: 512})
	select {
	case err := <-waiting:
		t.Fatalf("sent with only half the credit it needed: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	m.Deliver(Frame{T: TypeWindow, SID: "s-1", Window: 512})
	select {
	case err := <-waiting:
		if err != nil {
			t.Fatalf("Acquire after credit: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the credit did not release the sender")
	}
}

func TestAWaitingSenderIsReleasedWhenItsStreamEndsOrItsCallerGoes(t *testing.T) {
	m, _, s := flowMux()
	_ = s.Acquire(context.Background(), protocol.StreamWindow)
	waiting := acquireAsync(context.Background(), s, 1)
	m.Unregister("s-1")
	select {
	case err := <-waiting:
		if !errors.Is(err, ErrStreamEnded) {
			t.Fatalf("Acquire on an ended stream = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a sender waited on a stream that had ended")
	}

	m2, _, s2 := flowMux()
	t.Cleanup(func() { m2.Unregister("s-1") })
	_ = s2.Acquire(context.Background(), protocol.StreamWindow)
	ctx, cancel := context.WithCancel(context.Background())
	waiting = acquireAsync(ctx, s2, 1)
	cancel()
	select {
	case err := <-waiting:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Acquire after the caller left = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a sender waited for a caller that had gone")
	}
}
