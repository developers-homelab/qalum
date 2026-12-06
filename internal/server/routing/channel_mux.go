package routing

import (
	"context"
	"sync"

	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

// ChannelMux maps a prefix (or credential) to its live wire.Mux, used by the
// data plane to open streams on the matching tunnel. One channel owns one mux;
// the mux is the abstraction the public HTTP handler forwards through.
type ChannelMux struct {
	mu       sync.RWMutex
	byPrefix map[string]wireMux
	// MaxStreamsPerTunnel is the LIM-003 ceiling, applied as each tunnel
	// registers. Zero is unlimited, and costs nothing at runtime: the wrapper
	// is not installed at all.
	//
	// It is here rather than on the data plane because the count is per
	// tunnel: one client holding fifty requests open must not starve the
	// others, and a server-wide counter could not tell whose they were.
	MaxStreamsPerTunnel int
	// MaxStreams, when set, is read as each tunnel registers in place of
	// MaxStreamsPerTunnel, which an administrator changes at run time.
	MaxStreams func() int
}

// NewChannelMux builds an empty registry.
func NewChannelMux() *ChannelMux { return &ChannelMux{byPrefix: map[string]wireMux{}} }

// Set associates a mux with a prefix (live tunnel).
func (c *ChannelMux) Set(prefix string, m wireMux) {
	c.mu.Lock()
	defer c.mu.Unlock()
	max := c.MaxStreamsPerTunnel
	if c.MaxStreams != nil {
		max = c.MaxStreams()
	}
	c.byPrefix[prefix] = WithStreamLimit(m, max)
}

// Clear removes a prefix's mux.
func (c *ChannelMux) Clear(prefix string) {
	c.mu.Lock()
	delete(c.byPrefix, prefix)
	c.mu.Unlock()
}

// MuxFor returns the live mux for a prefix, or nil.
func (c *ChannelMux) MuxFor(prefix string) wireMux {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.byPrefix[prefix]
}

// wireMux is implemented by the concrete server-side mux and by test doubles.
// (Declared in data_plane.go.)

// prefixMux is a concrete server-side wire.Mux wrapper used for forwarding. It
// delegates Send to a connection writer and OpenStream creates a local Stream
// that incoming client frames are delivered into.
type prefixMux struct {
	mux *wire.Mux
	// deliver is called by the WS read loop to route incoming client frames
	// into the matching stream.
}

// NewPrefixMux wraps a wire.Mux into a wireMux for the data plane.
func NewPrefixMux(m *wire.Mux) wireMux { return &prefixMux{mux: m} }

func (p *prefixMux) OpenStream(ctx context.Context, sid string) (*wire.Stream, error) {
	s := p.mux.Open(sid)
	p.mux.Register(s)
	return s, nil
}

func (p *prefixMux) Send(f wire.Frame) error { return p.mux.Send(f) }

// Release drops a finished stream from the mux, which the data plane does when
// the exchange ends. Nothing did before: every request left its stream
// registered for the life of the channel, and a stream whose application
// answered after the caller had been given up on kept its pump goroutine
// blocked writing into a pipe nobody would read again.
func (p *prefixMux) Release(sid string) { p.mux.Unregister(sid) }
