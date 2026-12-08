package edge

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"

	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	exposurecontracts "github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
	"github.com/developers-homelab/qalum/internal/server/routing/wire"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

var errProtocolMismatch = errors.New("client speaks another wire protocol")

// LifecycleMetrics receives tunnel/channel gauge updates (OBS-007).
type LifecycleMetrics interface {
	IncActiveChannels()
	DecActiveChannels()
	IncActiveTunnels()
	DecActiveTunnels()
}

// wireCounters implements exposurecontracts.CounterSource over lock-free atomics.
type wireCounters struct {
	bytesIn  atomic.Int64
	bytesOut atomic.Int64
	requests atomic.Int64
}

func (c *wireCounters) Counters() (int64, int64, int64) {
	return c.bytesIn.Load(), c.bytesOut.Load(), c.requests.Load()
}

// runControlWireLoop negotiates Protocol v2/v3, registers the tunnel with
// modules/exposure, attaches wire.Mux to ChannelMux, and pumps frames until
// disconnect or forced close.
func (h *controlChannelHandler) runControlWireLoop(
	ctx context.Context,
	conn *websocket.Conn,
	ch *liveChannel,
	tp accesscontracts.TunnelPrincipal,
	peer peerClientInfo,
) error {
	logger := h.opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	counters := &wireCounters{}
	var versionMu sync.Mutex
	version := 0

	writeFrame := func(f wire.Frame) error {
		switch f.T {
		case wire.TypeReq:
			counters.requests.Add(1)
		case wire.TypeBody:
			counters.bytesIn.Add(int64(len(f.Data)))
		}
		versionMu.Lock()
		v := version
		versionMu.Unlock()
		isBinary, b, err := protocol.Marshal(f, v)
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

	mux := wire.NewMux(writeFrame)

	// First frame MUST be `register`.
	reg, err := readWireFrame(ctx, conn)
	if err != nil {
		return err
	}
	if reg.T != wire.TypeRegister {
		_ = writeFrame(wire.Frame{T: wire.TypeErr, Reason: "first frame must be register"})
		return errors.New("client did not send register frame")
	}

	// Negotiate protocol version (CD-123..125).
	pmin, pmax := protocol.PeerRange(reg)
	negotiated, ok := protocol.Negotiate(pmin, pmax, protocol.MinProtocolVersion, protocol.MaxProtocolVersion)
	if !ok {
		logger.Warn("control channel refused: incompatible wire protocol",
			"client_protocol_min", pmin, "client_protocol_max", pmax,
			"server_protocol_min", protocol.MinProtocolVersion, "server_protocol_max", protocol.MaxProtocolVersion,
			"credential_id", tp.CredentialID)
		_ = conn.Close(websocket.StatusPolicyViolation, protocol.ProtocolMismatchReason(pmin, pmax))
		return errProtocolMismatch
	}
	versionMu.Lock()
	version = negotiated
	versionMu.Unlock()
	if negotiated >= protocol.ProtocolFlowControl {
		mux.EnableFlowControl()
	}

	mode := exposurecontracts.PrefixEphemeral
	if reg.Mode == "claimed" {
		mode = exposurecontracts.PrefixClaimed
	}
	credLabel := tp.CredentialKind
	if tp.CredentialKind == "device_key" && h.opts.Verifier != nil {
		if dk, err := h.opts.Verifier.GetDeviceKey(ctx, tp.CredentialID); err == nil {
			if dk.Label != "" {
				credLabel = dk.Label
			} else if dk.Hostname != "" {
				credLabel = dk.Hostname
			}
		}
	} else if tp.CredentialKind == "api_key" && h.opts.Access != nil {
		if keys, err := h.opts.Access.ListAPIKeys(ctx, tp.PrincipalID, tp.PrincipalID); err == nil {
			for _, k := range keys {
				if k.ID == tp.CredentialID {
					if name := strings.TrimSpace(k.Name); name != "" {
						credLabel = name
					}
					break
				}
			}
		}
	}

	openRes, aerr := h.opts.Exposure.OpenTunnel(ctx, exposurecontracts.OpenTunnelRequest{
		PrincipalID:          tp.PrincipalID,
		PrincipalLabel:       tp.DisplayName,
		CredentialID:         tp.CredentialID,
		CredentialLabel:      credLabel,
		RequestedPrefix:      reg.Prefix,
		Mode:                 mode,
		AcceptRandomFallback: reg.AcceptRandom,
		ClientAddress:        peer.Address,
		ClientAddressTrusted: peer.Trusted,
		Counters:             counters,
		Channel:              ch,
	})
	if aerr != nil {
		_ = writeFrame(wire.Frame{
			T:            wire.TypeErr,
			Reason:       aerr.Error(),
			NoSubstitute: openRes.Allocation.NoSubstitute,
		})
		return aerr
	}

	alloc := openRes.Allocation
	h.opts.Channels.Set(alloc.Allocated, newPrefixMux(mux))
	if h.opts.Metrics != nil {
		h.opts.Metrics.IncActiveTunnels()
		defer h.opts.Metrics.DecActiveTunnels()
	}

	h.recordAudit(ctx, tp.PrincipalID, tp.CredentialID, "prefix_claimed", map[string]any{
		"requested": alloc.Requested,
		"allocated": alloc.Allocated,
		"mode":      alloc.Mode.String(),
		"reclaimed": alloc.Reclaimed,
	})

	logger.Info("prefix allocated",
		"requested", reg.Prefix,
		"allocated", alloc.Allocated,
		"credential_id", tp.CredentialID,
		"protocol", negotiated)

	var loopErr error
	defer func() {
		h.opts.Channels.Clear(alloc.Allocated)
		mux.Abort()
		fallbackReason := classifyCloseReason(ctx, loopErr)
		bytesIn, bytesOut, reqs := counters.Counters()
		effectiveReason := h.opts.Exposure.CloseTunnel(context.Background(), exposurecontracts.CloseTunnelRequest{
			SessionID:      openRes.SessionID,
			PrincipalID:    tp.PrincipalID,
			CredentialID:   tp.CredentialID,
			Prefix:         alloc.Allocated,
			FallbackReason: fallbackReason,
			BytesIn:        bytesIn,
			BytesOut:       bytesOut,
			Requests:       reqs,
		})
		h.recordAudit(context.Background(), tp.PrincipalID, tp.CredentialID, "prefix_released", map[string]any{
			"allocated": alloc.Allocated,
			"reason":    effectiveReason,
			"bytes_in":  bytesIn,
			"bytes_out": bytesOut,
			"requests":  reqs,
		})
	}()

	if werr := writeFrame(wire.Frame{
		T:          wire.TypeAlloc,
		Prefix:     reg.Prefix,
		Allocated:  alloc.Allocated,
		PublicHost: openRes.PublicHost,
		Proto:      negotiated,
		ProtoMax:   protocol.MaxProtocolVersion,
	}); werr != nil {
		loopErr = werr
		return werr
	}

	for {
		f, err := readWireFrame(ctx, conn)
		if err != nil {
			loopErr = err
			return err
		}
		if f.T == wire.TypeBody {
			counters.bytesOut.Add(int64(len(f.Data)))
		}
		switch f.T {
		case wire.TypeResp, wire.TypeBody, wire.TypeErr, wire.TypeWindow:
			mux.Deliver(f)
		}
	}
}

func readWireFrame(ctx context.Context, conn *websocket.Conn) (wire.Frame, error) {
	typ, r, err := conn.Reader(ctx)
	if err != nil {
		return wire.Frame{}, err
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return wire.Frame{}, err
	}
	return protocol.Unmarshal(typ == websocket.MessageBinary, b)
}

func classifyCloseReason(ctx context.Context, err error) string {
	if ctx.Err() != nil {
		return "shutdown"
	}
	if err == nil {
		return "client_close"
	}
	if status := websocket.CloseStatus(err); status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway {
		return "client_close"
	}
	if strings.Contains(strings.ToLower(err.Error()), "eof") {
		return "client_close"
	}
	return "network_error"
}
