package edge

import (
	"context"
	"errors"
	"sync"

	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

// ErrTooManyStreams is returned when a tunnel reaches limits.maxStreamsPerTunnel (LIM-003).
var ErrTooManyStreams = errors.New("edge: too many concurrent streams on this tunnel")

// wireMux is the minimal stream multiplexer surface consumed by DataPlane.
type wireMux interface {
	OpenStream(ctx context.Context, sid string) (*wire.Stream, error)
	Send(f wire.Frame) error
}

type streamReleaser interface {
	Release(sid string)
}

func releaseStream(m wireMux, sid string) {
	if r, ok := m.(streamReleaser); ok {
		r.Release(sid)
	}
}

type prefixMux struct {
	mux *wire.Mux
}

func newPrefixMux(m *wire.Mux) wireMux {
	return &prefixMux{mux: m}
}

func (p *prefixMux) OpenStream(_ context.Context, sid string) (*wire.Stream, error) {
	s := p.mux.Open(sid)
	p.mux.Register(s)
	return s, nil
}

func (p *prefixMux) Send(f wire.Frame) error {
	return p.mux.Send(f)
}

func (p *prefixMux) Release(sid string) {
	p.mux.Unregister(sid)
}

type limitedMux struct {
	inner wireMux
	max   int

	mu   sync.Mutex
	open map[string]struct{}
}

func withStreamLimit(m wireMux, max int) wireMux {
	if m == nil || max <= 0 {
		return m
	}
	return &limitedMux{inner: m, max: max, open: map[string]struct{}{}}
}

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
		l.release(sid)
		return nil, err
	}
	return s, nil
}

func (l *limitedMux) Send(f wire.Frame) error { return l.inner.Send(f) }

func (l *limitedMux) Release(sid string) {
	l.release(sid)
	releaseStream(l.inner, sid)
}

func (l *limitedMux) release(sid string) {
	l.mu.Lock()
	delete(l.open, sid)
	l.mu.Unlock()
}

// ChannelMux maps an allocated tunnel prefix to its live wire.Mux and enforces
// LIM-003 per-tunnel stream limits.
type ChannelMux struct {
	MaxStreamsPerTunnel int
	MaxStreams          func() int

	mu   sync.RWMutex
	muxs map[string]wireMux
}

// NewChannelMux constructs an empty prefix-to-mux registry.
func NewChannelMux() *ChannelMux {
	return &ChannelMux{muxs: map[string]wireMux{}}
}

// Set binds prefix to m, wrapping it with the active LIM-003 stream ceiling.
func (c *ChannelMux) Set(prefix string, m wireMux) {
	limit := c.MaxStreamsPerTunnel
	if c.MaxStreams != nil {
		limit = c.MaxStreams()
	}
	m = withStreamLimit(m, limit)
	c.mu.Lock()
	c.muxs[prefix] = m
	c.mu.Unlock()
}

// Clear detaches prefix from the live data plane.
func (c *ChannelMux) Clear(prefix string) {
	c.mu.Lock()
	delete(c.muxs, prefix)
	c.mu.Unlock()
}

// MuxFor returns the active wireMux for prefix, if any.
func (c *ChannelMux) MuxFor(prefix string) (wireMux, bool) {
	c.mu.RLock()
	m, ok := c.muxs[prefix]
	c.mu.RUnlock()
	return m, ok
}
