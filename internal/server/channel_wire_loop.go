package server

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server/routing"
	"github.com/developers-homelab/qalum/internal/server/routing/wire"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// errProtocolMismatch ends a channel whose client speaks another wire protocol.
var errProtocolMismatch = errors.New("client speaks another wire protocol")

// ChannelWireLoop is the server-side frame loop for one live Control Channel.
// It runs after the WS upgrade (WS-001) and authenticates nothing on its own
// (WS-002 already happened). On start it waits for the client's first frame,
// which MUST be `register`; it allocates the requested prefix, attaches the
// wire mux to the channel registry, and signals the allocated prefix back to
// the client. Then it pumps client→server resp/body frames into the mux so
// the DataPlane's streams receive them.
//
// This is the C3 bridge between the Control Channel and the data plane.
type ChannelWireLoop struct {
	Credential *identity.Credential
	Prefixes   *routing.PrefixAllocator
	Channels   *routing.ChannelMux
	Logger     *slog.Logger
	// TunnelHost is the domain allocated tunnels are reachable under. The
	// alloc frame carries prefix+TunnelHost to the client, which cannot derive
	// its public authority from the control host it dialled (CD-003).
	TunnelHost string
	// Sessions and Audit make the tunnel visible after the fact (AUD-001..003,
	// AUD-006). Both may be nil, in which case the loop simply does not
	// record; that is the shape the tests use.
	Sessions routing.SessionStore
	Audit    AuditRecorder
	// Tracker lets a reconnect inside the grace window update the session row
	// it already opened rather than starting a second one (AUD-003).
	Tracker *SessionTracker
	// Metrics moves the active-tunnel gauge (OBS-007).
	Metrics LifecycleMetrics
	// Live is the "who is connected right now" registry the console reads
	// (CN-050). May be nil, in which case the loop simply does not publish
	// itself; that is the shape the older tests use.
	Live *LiveRegistry
	// Names resolves a principal id to something a person recognises, once,
	// when the session row is written. AUD-012 wants that name kept with the
	// row so it survives the principal being deleted -- but the snapshot was
	// being filled with the principal id itself, so every owner column in the
	// session history was 32 hex characters. May be nil, which leaves the
	// snapshot empty rather than wrong.
	Names PrincipalNamer

	onAlloc          func(allocatedPrefix string)
	mux              *wire.Mux
	mu               sync.Mutex
	registeredPrefix string
	// version is the wire protocol this channel negotiated (CD-123).
	version int

	// Session counters (AUD-001). bytesIn is what the public caller sent into
	// the tunnel, bytesOut what the tunnelled application sent back.
	bytesIn   atomic.Int64
	bytesOut  atomic.Int64
	requests  atomic.Int64
	sessionID string
}

// NewChannelWireLoop builds a loop for one connected client. onAlloc is
// invoked once the prefix is allocated (connect command uses it to display
// the public URL).
func NewChannelWireLoop(prefixes *routing.PrefixAllocator, channels *routing.ChannelMux, logger *slog.Logger) *ChannelWireLoop {
	return &ChannelWireLoop{Prefixes: prefixes, Channels: channels, Logger: logger}
}

// Serve implements WireLoop. Blocks until ctx cancels or the client closes.
func (l *ChannelWireLoop) Serve(ctx context.Context, conn *websocket.Conn, cred *identity.Credential, logger *slog.Logger) error {
	if logger == nil {
		logger = l.Logger
	}
	l.Credential = cred
	logger.Info("control channel wire loop starting",
		"credential_id", cred.ID, "principal_id", cred.PrincipalID)
	// Build a server-side wire.Mux whose Send writes frames out over the WS.
	write := func(f wire.Frame) error {
		switch f.T {
		case wire.TypeReq:
			l.requests.Add(1)
		case wire.TypeBody:
			l.bytesIn.Add(int64(len(f.Data)))
		}
		// The version is 0 until the handshake has chosen one, and every
		// frame before that is JSON; from protocol 3 a body chunk is a
		// binary message (CD-124).
		l.mu.Lock()
		version := l.version
		l.mu.Unlock()
		isBinary, b, err := protocol.Marshal(f, version)
		if err != nil {
			return err
		}
		typ := websocket.MessageText
		if isBinary {
			typ = websocket.MessageBinary
		}
		w, err := conn.Writer(ctx, typ)
		if err != nil {
			return err
		}
		_, _ = w.Write(b)
		return w.Close()
	}
	l.mu.Lock()
	l.mux = wire.NewMux(write)
	l.mu.Unlock()

	// Wait for the register frame (prefix request).
	reg, err := readFrame(ctx, conn)
	if err != nil {
		return err
	}
	if reg.T != wire.TypeRegister {
		// Not a register frame — refuse the channel.
		_ = write(wire.Frame{T: wire.TypeErr, Reason: "first frame must be register"})
		return errors.New("client did not send register frame")
	}
	// A client speaking another wire protocol is refused before anything is
	// allocated. Let through, it would come up and then break on the first
	// request: protocol 1 cannot decode a header block that carries every
	// value, and a daemon that once connected reconnects to that forever.
	// The refusal is a close reason rather than an err frame, because a
	// protocol-1 client reads any err here as "prefix refused" and would
	// send its user off to pick another name; a close reason it prints.
	//
	// A client names its range (CD-123); the newest version both speak is
	// the one this channel uses, and a client with nothing in common is
	// refused, with both ranges and which end to upgrade.
	pmin, pmax := protocol.PeerRange(reg)
	version, ok := protocol.Negotiate(pmin, pmax, protocol.MinProtocolVersion, protocol.MaxProtocolVersion)
	if !ok {
		logger.Warn("control channel refused: the client speaks no wire protocol version this server does",
			"client_protocol_min", pmin, "client_protocol_max", pmax,
			"server_protocol_min", protocol.MinProtocolVersion, "server_protocol_max", protocol.MaxProtocolVersion,
			"credential_id", cred.ID)
		_ = conn.Close(websocket.StatusPolicyViolation, protocol.ProtocolMismatchReason(pmin, pmax))
		return errProtocolMismatch
	}
	l.mu.Lock()
	l.version = version
	l.mu.Unlock()
	if version >= protocol.ProtocolFlowControl {
		l.mux.EnableFlowControl()
	}
	mode := routing.PrefixEphemeral
	if reg.Mode == "claimed" {
		mode = routing.PrefixClaimed
	}
	res, aerr := l.Prefixes.Allocate(l.Credential.ID, l.Credential.PrincipalID, reg.Prefix, mode, reg.AcceptRandom)
	if aerr != nil {
		// Allocation refused. Send the uniform refusal (HM-013) and close;
		// to a client that accepted a substitute, say whether this server
		// makes one (HM-011).
		_ = write(wire.Frame{T: wire.TypeErr, Reason: aerr.Error(), NoSubstitute: res.NoSubstitute})
		return aerr
	}
	// Attach the channel + mux to the data plane.
	l.mu.Lock()
	l.registeredPrefix = res.Allocated
	l.mu.Unlock()
	l.Prefixes.AttachChannel(res.Allocated, l.Credential.ID, &wsChannel{conn: conn, credID: l.Credential.ID})
	l.Channels.Set(res.Allocated, routing.NewPrefixMux(l.mux))
	if l.onAlloc != nil {
		l.onAlloc(res.Allocated)
	}
	if l.Metrics != nil {
		l.Metrics.IncActiveTunnels()
		defer l.Metrics.DecActiveTunnels()
	}

	// AUD-001..003: the tunnel now exists, so the row that answers "who had
	// this hostname, on which credential, for how long" exists too.
	sid, serr := openSession(ctx, l.Sessions, l.Tracker,
		cred.ID, cred.PrincipalID, l.principalLabel(ctx, cred.PrincipalID), res)
	if serr != nil {
		logger.Error("session not recorded", "error", serr, "credential_id", cred.ID)
	}
	l.sessionID = sid

	// CN-050: publish the tunnel while it is live. Registered here rather than
	// at the upgrade because a channel without an allocated prefix is not yet
	// serving anything, and deregistered by defer so an early return on the
	// alloc write below cannot leave a closed tunnel in the table.
	if l.Live != nil && sid != "" {
		info := clientInfoFrom(ctx)
		l.Live.Register(LiveTunnel{
			SessionID:            sid,
			PrincipalID:          cred.PrincipalID,
			CredentialID:         cred.ID,
			CredentialLabel:      cred.Label,
			Prefix:               res.Allocated,
			PublicHost:           l.publicHost(res.Allocated),
			ClientAddress:        info.Address,
			ClientAddressTrusted: info.Trusted,
			StartedAt:            time.Now().UTC(),
		}, l, &wsChannel{conn: conn, credID: cred.ID})
		defer l.Live.Unregister(sid)
	}

	l.recordAudit(ctx, cred, auditPrefixClaimed, map[string]interface{}{
		"requested": res.Requested,
		"allocated": res.Allocated,
		"mode":      res.Mode.String(),
		"reclaimed": res.Reclaimed,
	})

	// Tell the client what was allocated (HM-009: report allocated alongside
	// requested).
	logger.Info("prefix allocated",
		"requested", reg.Prefix, "allocated", res.Allocated, "credential_id", cred.ID,
		"protocol", version)
	if werr := write(wire.Frame{
		T:          wire.TypeAlloc,
		Prefix:     reg.Prefix,
		Allocated:  res.Allocated,
		PublicHost: l.publicHost(res.Allocated),
		// The version this channel speaks, and the newest this server
		// does: a client sees what it would gain by upgrading.
		Proto:    version,
		ProtoMax: protocol.MaxProtocolVersion,
	}); werr != nil {
		return werr
	}

	// Pump remaining frames into the mux until the client closes.
	for {
		f, err := readFrame(ctx, conn)
		if err != nil {
			// Release the ephemeral prefix into grace (HM-015). Claimed
			// prefixes are unaffected by Release (HM-018).
			l.Prefixes.Release(res.Allocated, l.Credential.ID)
			l.Channels.Clear(res.Allocated)
			// No more frames will arrive for the requests in flight, so a
			// response halfway through ends as broken (ERR-006) instead of
			// leaving its caller waiting on it forever.
			l.mux.Abort()
			// A reason recorded by whoever closed the channel wins over the
			// one inferred from the read error: to this loop an administrative
			// close and a client that vanished look identical, and recording
			// the second for the first blames a user for someone else's action
			// (AUD-002).
			reason := closeReason(ctx, err)
			if recorded := l.Live.ClosingReason(l.sessionID); recorded != "" {
				reason = recorded
			}
			l.finishSession(cred, res.Allocated, reason)
			return err
		}
		if f.T == wire.TypeBody {
			l.bytesOut.Add(int64(len(f.Data)))
		}
		switch f.T {
		case wire.TypeResp, wire.TypeBody, wire.TypeErr, wire.TypeWindow:
			l.mux.Deliver(f)
		default:
			// Ignore unknown frames (e.g. stray register).
		}
	}
}

// wsChannel adapts the websocket conn to identity.Channel for revocation.
type wsChannel struct {
	conn   *websocket.Conn
	credID string
}

func (w *wsChannel) CredentialID() string { return w.credID }

// Close terminates the channel with a code that matches the reason. The reason
// text is what the client classifies on (CN-054), but the code has to agree
// with it: closing an owner-initiated stop as a policy violation would tell
// every intermediary that the client misbehaved.
func (w *wsChannel) Close(reason identity.CloseReason) {
	code := websocket.StatusPolicyViolation
	switch reason {
	case identity.CloseReasonShutdown:
		code = websocket.StatusGoingAway
	case identity.CloseReasonClosedByOwner:
		code = websocket.StatusNormalClosure
	}
	_ = w.conn.Close(code, string(reason))
}

var _ WireLoop = (*ChannelWireLoop)(nil)

// publicHost is the authority the allocated tunnel answers on. Empty when no
// tunnel domain is configured, in which case the client keeps its CD-003
// rewriting disabled rather than inventing a host.
func (l *ChannelWireLoop) publicHost(allocated string) string {
	if l.TunnelHost == "" || allocated == "" {
		return ""
	}
	return allocated + "." + l.TunnelHost
}

// PrincipalNamer resolves a principal id to a display name.
type PrincipalNamer interface {
	NameOf(ctx context.Context, principalID string) string
}

// principalLabel is the name to keep with the session row. An unresolvable id
// yields an empty snapshot, which the console renders as the id -- an honest
// "we no longer know who this was" -- rather than as a name that is really an
// id wearing a label.
func (l *ChannelWireLoop) principalLabel(ctx context.Context, principalID string) string {
	if l.Names == nil {
		return ""
	}
	return l.Names.NameOf(ctx, principalID)
}
