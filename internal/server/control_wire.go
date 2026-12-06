package server

import (
	"context"
	"io"
	"log/slog"

	"github.com/coder/websocket"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server/routing/wire"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// WireHandler runs the client→server frame loop on a live Control Channel:
// it reads frames the client sends and delivers them into the channel's
// wire.Mux so the data plane's streams pick them up. This bridges the Control
// Channel upgrade (S1) and the data plane (S2). For C3 this is also where the
// prefix-request frame is handled server-side (allocate + attach).
//
// S2's control_channel.go currently stops at the upgrade + liveness
// supervision and does not run a wire loop; when WireLoop is set on the
// control channel options, the handler defers to it.
type WireLoop interface {
	// ServeContext carries the authenticated credential resolved at the
	// upgrade (WS-002). Implementations must not re-authenticate.
	Serve(ctx context.Context, conn *websocket.Conn, cred *identity.Credential, logger *slog.Logger) error
}

// noopWireLoop does nothing; used when the server is not yet wired to forward
// (e.g. S1-only mode). It just blocks until ctx cancels.
type noopWireLoop struct{}

func (noopWireLoop) Serve(ctx context.Context, conn *websocket.Conn, cred *identity.Credential, logger *slog.Logger) error {
	<-ctx.Done()
	return ctx.Err()
}

// readFrame is a tiny helper reused by the wire loop implementations.
func readFrame(ctx context.Context, conn *websocket.Conn) (wire.Frame, error) {
	typ, r, err := conn.Reader(ctx)
	if err != nil {
		return wire.Frame{}, err
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return wire.Frame{}, err
	}
	// A binary message is a body chunk on protocol 3 (CD-124); everything
	// else is JSON text.
	return protocol.Unmarshal(typ == websocket.MessageBinary, b)
}
