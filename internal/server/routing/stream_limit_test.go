package routing

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

// stream_limit_test.go covers LIM-003: at most maxStreamsPerTunnel concurrent
// streams on one tunnel.
//
// The setting parsed, validated and defaulted, and then reached nothing. These
// tests fail if it goes back to reaching nothing.

// countingMux records how many streams were opened on it.
type countingMux struct {
	mu     sync.Mutex
	opened []string
	sent   []wire.Frame
	err    error
}

func (m *countingMux) OpenStream(_ context.Context, sid string) (*wire.Stream, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	m.opened = append(m.opened, sid)
	return wire.NewMux(func(wire.Frame) error { return nil }).Open(sid), nil
}

func (m *countingMux) Send(f wire.Frame) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, keepFrame(f))
	return nil
}

func (m *countingMux) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.opened)
}

func TestATunnelRefusesMoreThanItsCeiling(t *testing.T) {
	inner := &countingMux{}
	m := WithStreamLimit(inner, 2)
	ctx := context.Background()

	for _, sid := range []string{"a", "b"} {
		if _, err := m.OpenStream(ctx, sid); err != nil {
			t.Fatalf("OpenStream(%s): %v", sid, err)
		}
	}
	if _, err := m.OpenStream(ctx, "c"); !errors.Is(err, ErrTooManyStreams) {
		t.Fatalf("the third stream = %v, want ErrTooManyStreams", err)
	}
	if inner.count() != 2 {
		t.Errorf("the inner mux opened %d streams, want 2", inner.count())
	}
}

func TestAFinishedStreamGivesItsSlotBack(t *testing.T) {
	// Otherwise a tunnel reaches its ceiling once and stays there, which is
	// the failure mode a ceiling is supposed to prevent.
	inner := &countingMux{}
	m := WithStreamLimit(inner, 1)
	ctx := context.Background()

	if _, err := m.OpenStream(ctx, "a"); err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	if _, err := m.OpenStream(ctx, "b"); !errors.Is(err, ErrTooManyStreams) {
		t.Fatalf("the second stream = %v, want ErrTooManyStreams", err)
	}

	releaseStream(m, "a")

	if _, err := m.OpenStream(ctx, "b"); err != nil {
		t.Fatalf("after a release, OpenStream = %v", err)
	}
}

func TestAnEndFrameOnTheRequestBodyDoesNotReleaseTheSlot(t *testing.T) {
	// This was the bug that made the ceiling do nothing at all. End on the
	// *request* body means the request has finished being sent, and for a GET
	// that is immediate -- so every slot was handed back before its response
	// arrived, and two concurrent requests never met the ceiling.
	inner := &countingMux{}
	m := WithStreamLimit(inner, 1)
	ctx := context.Background()

	if _, err := m.OpenStream(ctx, "a"); err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	if err := m.Send(wire.Frame{T: wire.TypeBody, SID: "a", End: true}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if _, err := m.OpenStream(ctx, "b"); !errors.Is(err, ErrTooManyStreams) {
		t.Fatalf("after the request body ended, OpenStream = %v, want ErrTooManyStreams: "+
			"the exchange is still in flight", err)
	}
	// The exchange releases it when the handler returns, which is what the
	// data plane's defer does.
	releaseStream(m, "a")
	if _, err := m.OpenStream(ctx, "b"); err != nil {
		t.Fatalf("after the exchange finished, OpenStream = %v", err)
	}
}

func TestAFailedOpenDoesNotConsumeASlot(t *testing.T) {
	// The slot is reserved before the inner call, so an inner error has to
	// hand it back -- otherwise a tunnel whose mux errors leaks its way to
	// the ceiling and stays there.
	inner := &countingMux{err: errors.New("mux is gone")}
	m := WithStreamLimit(inner, 1)
	ctx := context.Background()

	if _, err := m.OpenStream(ctx, "a"); err == nil {
		t.Fatal("a failing mux reported success")
	}
	inner.err = nil
	if _, err := m.OpenStream(ctx, "b"); err != nil {
		t.Fatalf("the failed open consumed the only slot: %v", err)
	}
}

func TestAZeroCeilingCostsNothing(t *testing.T) {
	// Unlimited must not mean "a lock on every request".
	inner := &countingMux{}
	if got := WithStreamLimit(inner, 0); got != wireMux(inner) {
		t.Fatal("a zero ceiling installed a wrapper")
	}
	if got := WithStreamLimit(inner, -1); got != wireMux(inner) {
		t.Fatal("a negative ceiling installed a wrapper")
	}
}

func TestTheRegistryAppliesTheCeilingToEveryTunnel(t *testing.T) {
	c := NewChannelMux()
	c.MaxStreamsPerTunnel = 1
	inner := &countingMux{}
	c.Set("demo", inner)

	m := c.MuxFor("demo")
	ctx := context.Background()
	if _, err := m.OpenStream(ctx, "a"); err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	if _, err := m.OpenStream(ctx, "b"); !errors.Is(err, ErrTooManyStreams) {
		t.Fatalf("the registry did not apply the ceiling: %v", err)
	}
}

func TestTheCeilingIsPerTunnelAndNotServerWide(t *testing.T) {
	// One client holding requests open must not starve the others.
	c := NewChannelMux()
	c.MaxStreamsPerTunnel = 1
	c.Set("busy", &countingMux{})
	c.Set("quiet", &countingMux{})
	ctx := context.Background()

	if _, err := c.MuxFor("busy").OpenStream(ctx, "a"); err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	if _, err := c.MuxFor("busy").OpenStream(ctx, "b"); !errors.Is(err, ErrTooManyStreams) {
		t.Fatalf("the busy tunnel was not capped: %v", err)
	}
	if _, err := c.MuxFor("quiet").OpenStream(ctx, "a"); err != nil {
		t.Fatalf("one tunnel at its ceiling blocked another: %v", err)
	}
}

func TestOverflowAnswers429WithRetryAfter(t *testing.T) {
	// The ERR table: 429 and not 503. The tunnel is up and the caller should
	// come back, which is a different instruction from "this tunnel is down".
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})

	full := WithStreamLimit(newFakeMux(), 1)
	if _, err := full.OpenStream(context.Background(), "held"); err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	muxes["demo"] = full

	rec := serve(dp, "demo", tunnelRequest())
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 (body %q)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got == "" {
		t.Error("no Retry-After; every client is left to invent its own wait")
	}
	if body := rec.Body.String(); !strings.Contains(body, "rate_limited") {
		t.Errorf("body = %q, want the rate-limited code", body)
	}
}

func TestAnExchangeGivesItsSlotBackWhenTheResponseIsDone(t *testing.T) {
	// The slot covers the whole exchange, not only the request half: a
	// response still streaming is a stream still in flight. But once the
	// handler returns, the next request must be able to get in -- otherwise a
	// tunnel with a ceiling of one serves exactly one request, ever.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})

	m := newFakeMux()
	m.respond = replyOK(200, map[string]string{"Content-Type": "text/plain"}, "ok")
	muxes["demo"] = WithStreamLimit(m, 1)

	for i := 0; i < 3; i++ {
		rec := serve(dp, "demo", tunnelRequest())
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d was refused; the previous exchange did not give its slot back", i+1)
		}
	}
}
