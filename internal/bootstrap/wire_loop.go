package bootstrap

import (
	"context"
	"log/slog"

	"github.com/coder/websocket"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server"
)

// connectWireHandlerFactory is a WireLoop that builds a fresh ChannelWireLoop
// per Control Channel. The wire loop is stateful (it owns the alloc+attach
// result), so a factory pattern lets the dispatcher hand the per-credential
// state to the loop without re-authenticating (WS-002 already happened).
type connectWireHandlerFactory struct {
	dispatcher *Deps
}

// Serve builds a ChannelWireLoop with this dispatcher's PrefixAllocator and
// ChannelMux and runs it. The authenticated credential (from WS-002) is
// forwarded; the loop never re-authenticates.
func (f *connectWireHandlerFactory) Serve(ctx context.Context, conn *websocket.Conn, cred *identity.Credential, logger *slog.Logger) error {
	loop := server.NewChannelWireLoop(f.dispatcher.Prefixes, f.dispatcher.Channels, logger)
	// CD-003: the client rewrites the application's loopback URLs to its
	// public authority, which it can only learn from us.
	loop.TunnelHost = f.dispatcher.TunnelHost
	if f.dispatcher.Resolver != nil {
		// The tunnel domains change at run time; a channel takes the
		// default as it stands when the channel opens.
		loop.TunnelHost = f.dispatcher.Resolver.DefaultTunnelHost()
	}
	// AUD-001..003: the session row and the prefix events for this channel.
	loop.Sessions = f.dispatcher.Sessions
	loop.Tracker = f.dispatcher.SessionTracker
	if f.dispatcher.Audit != nil {
		loop.Audit = f.dispatcher.Audit
	}
	if f.dispatcher.Metrics != nil {
		loop.Metrics = f.dispatcher.Metrics
	}
	// CN-050: publish the tunnel to the live registry the console reads, so
	// "who is connected right now" comes from the channels this node is
	// serving rather than from rows that merely have no ended_at.
	loop.Live = f.dispatcher.Live
	// AUD-012: keep a name with the session row, so the history says who had a
	// tunnel after the account is gone. The snapshot used to be handed the
	// principal id, which is exactly what it exists to avoid printing.
	loop.Names = principalNamer{f.dispatcher}
	return loop.Serve(ctx, conn, cred, logger)
}

// principalNamer resolves a principal id for the session snapshot.
type principalNamer struct{ deps *Deps }

func (n principalNamer) NameOf(ctx context.Context, principalID string) string {
	if n.deps == nil || n.deps.Principals == nil {
		return ""
	}
	p, err := n.deps.Principals.PrincipalByID(ctx, principalID)
	if err != nil || p == nil {
		return ""
	}
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Subject
}
