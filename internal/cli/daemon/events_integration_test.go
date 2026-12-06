//go:build integration

package daemon

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

// follow subscribes to /events for the rest of the test.
func follow(t *testing.T, c *Client) *Stream[Event] {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s, err := c.Events(ctx)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// nextEvent reads one event. It has no deadline: an event that never comes is
// a hang, which go test -timeout reports with every goroutine's stack.
func nextEvent(t *testing.T, s *Stream[Event]) (Event, error) {
	t.Helper()
	return s.Next()
}

func TestFollowingEventsPausesTheIdleCountdownAndLeavingRestartsIt(t *testing.T) {
	// CD-013: the desktop app follows /events and shows the tunnels. A daemon
	// that shut itself down underneath it, because no tunnel happened to be
	// open, would look to the app like a crash.
	d, sock := startDaemon(t, Config{IdleAfter: 1500 * time.Millisecond})
	c := dialTest(t, sock)
	s := follow(t, c)

	time.Sleep(3 * time.Second) // twice the idle period
	select {
	case <-d.stopped:
		t.Fatal("the daemon shut down while a client was following its events")
	default:
	}
	st, err := c.Info(testCtx(t))
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	// CD-014: no countdown, and why.
	if st.IdleInMs != -1 || st.IdlePaused != IdlePausedSubscribers || st.Subscribers != 1 {
		t.Fatalf("status = idle %d, paused %q, subscribers %d; want -1, %q, 1",
			st.IdleInMs, st.IdlePaused, st.Subscribers, IdlePausedSubscribers)
	}

	_ = s.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		st, err := c.Info(testCtx(t))
		if err == nil && st.Subscribers == 0 && st.IdleInMs >= 0 {
			if st.IdlePaused != "" {
				t.Fatalf("a running countdown still says it is paused by %q", st.IdlePaused)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the countdown did not restart after the last subscriber left: %+v %v", st, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case <-d.stopped:
	case <-time.After(4 * time.Second):
		t.Fatal("the daemon did not shut down once nobody followed it and nothing was open")
	}
}

func TestStatusSaysTunnelsKeepTheDaemonUp(t *testing.T) {
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})
	c := dialTest(t, sock)
	mustOpen(t, c, testSpec("demo"))
	st, err := c.Info(testCtx(t))
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	if st.IdleInMs != -1 || st.IdlePaused != IdlePausedTunnels {
		t.Fatalf("status = idle %d, paused %q; want -1, %q", st.IdleInMs, st.IdlePaused, IdlePausedTunnels)
	}
}

func TestEventsFollowATunnelFromOpenToClosed(t *testing.T) {
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})
	c := dialTest(t, sock)
	s := follow(t, c)

	mustOpen(t, c, testSpec("demo"))
	if _, err := c.CloseTunnel(testCtx(t), "demo"); err != nil {
		t.Fatalf("close: %v", err)
	}

	var seen []string
	sawConnected, sawStopped := false, false
	for {
		e, err := nextEvent(t, s)
		if err != nil {
			t.Fatalf("events ended early after %v: %v", seen, err)
		}
		if e.Type != EventTypeTunnel || e.Name != "demo" || e.Tunnel == nil || e.Time == "" {
			t.Fatalf("event = %+v, want a dated tunnel event for demo with the tunnel", e)
		}
		seen = append(seen, e.Action+":"+string(e.Tunnel.State))
		switch {
		case e.Action == EventState && e.Tunnel.State == StateConnected:
			sawConnected = true
		case e.Action == EventState && e.Tunnel.State == StateStopped:
			sawStopped = true
		}
		if e.Action == EventRemoved {
			break
		}
	}
	if seen[0] != EventCreated+":"+string(StateConnecting) || !sawConnected || !sawStopped {
		t.Fatalf("events = %v, want created, then connected, then stopped, then removed", seen)
	}
}

func TestEventsSayTheDaemonIsStoppingAndThenEnd(t *testing.T) {
	d, sock := startDaemon(t, Config{})
	c := dialTest(t, sock)
	s := follow(t, c)
	d.Stop()
	e, err := nextEvent(t, s)
	if err != nil || e.Type != EventTypeDaemon || e.Action != EventStopping {
		t.Fatalf("event = %+v, %v; want the daemon stopping", e, err)
	}
	if _, err := nextEvent(t, s); !errors.Is(err, io.EOF) && !errors.Is(err, ErrDaemonGone) {
		t.Fatalf("after stopping the stream went on: %v", err)
	}
}
