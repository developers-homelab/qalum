package routing

import (
	"context"
	"errors"
	"sync"

	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

// stream_limit.go enforces LIM-003: at most `limits.maxStreamsPerTunnel`
// concurrent streams on one tunnel.
//
// The setting parsed, validated and defaulted, and then reached nothing: no
// code outside internal/config ever read it. A configured ceiling that has no
// effect is worse than no ceiling, because an operator who sets it believes
// the tunnel is bounded.
//
// What it bounds is the tunnel, not the server: one client's application
// hanging on to fifty in-flight requests must not be able to starve the
// others, and the person who can answer for it is the tunnel's owner.

// ErrTooManyStreams is returned when a tunnel is already at its ceiling. The
// data plane turns it into 429 with Retry-After, which is the answer the ERR
// table gives: the caller should come back, not give up, and not be told the
// tunnel is down when it is merely busy.
var ErrTooManyStreams = errors.New("routing: too many concurrent streams on this tunnel")

// limitedMux wraps a wireMux with a concurrency ceiling.
type limitedMux struct {
	inner wireMux
	max   int

	mu   sync.Mutex
	open map[string]struct{}
}

// WithStreamLimit bounds concurrent streams on one tunnel. A non-positive max
// returns the mux unchanged, so "unlimited" costs nothing at runtime rather
// than a lock per request.
func WithStreamLimit(m wireMux, max int) wireMux {
	if m == nil || max <= 0 {
		return m
	}
	return &limitedMux{inner: m, max: max, open: map[string]struct{}{}}
}

// OpenStream refuses once the tunnel is at its ceiling.
func (l *limitedMux) OpenStream(ctx context.Context, sid string) (*wire.Stream, error) {
	l.mu.Lock()
	if len(l.open) >= l.max {
		l.mu.Unlock()
		return nil, ErrTooManyStreams
	}
	l.open[sid] = struct{}{}
	l.mu.Unlock()

	s, err := l.inner.OpenStream(ctx, sid)
	if err != nil {
		// The slot was reserved before the call and has to come back, or a
		// tunnel whose mux errors would leak its way to the ceiling and stay
		// there until the channel closed.
		l.release(sid)
		return nil, err
	}
	return s, nil
}

// Send passes through, and releases nothing.
//
// It used to release on an End frame, which is what made the ceiling do
// nothing at all: End on the *request* body means the request has finished
// being sent, and for a GET that is immediate -- so every slot was handed back
// before its response arrived, and two concurrent requests never met the
// ceiling. The exchange releases its own slot when the handler returns, which
// is the moment the stream is actually over.
func (l *limitedMux) Send(f wire.Frame) error { return l.inner.Send(f) }

// Release frees a stream's slot. It is exported through the wireMux the data
// plane holds so that a response completing -- not only a request ending --
// gives the slot back. The mux underneath releases the stream itself.
func (l *limitedMux) Release(sid string) {
	l.release(sid)
	releaseStream(l.inner, sid)
}

func (l *limitedMux) release(sid string) {
	l.mu.Lock()
	delete(l.open, sid)
	l.mu.Unlock()
}

// Open reports how many streams are in flight, for tests and for the metric.
func (l *limitedMux) Open() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.open)
}

// streamReleaser is implemented by a mux that tracks concurrency. The data
// plane calls it when a response finishes, which is the moment the stream is
// actually done -- Send only sees the request half.
type streamReleaser interface {
	Release(sid string)
}

// releaseStream gives a slot back if the mux is counting them.
func releaseStream(m wireMux, sid string) {
	if r, ok := m.(streamReleaser); ok {
		r.Release(sid)
	}
}
