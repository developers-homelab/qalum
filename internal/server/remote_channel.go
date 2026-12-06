package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/logging"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_channel.go serves the two endpoints a paired device opens its Remote
// channel with (RM-020..RM-023):
//
//	POST /v1/remote/challenge  {"device_id"} -> {"nonce", "expires_in"}
//	GET  /v1/remote/connect    WebSocket, signed with the Remote key
//
// Both are mounted on the Control Host only, like /v1/auth/: a tunnel domain
// is somebody's application, and these paths there are that application's.
//
// The upgrade is authenticated before the handshake, for the reason the
// Control Channel's is (WS-002): a refusal is an HTTP status a client and an
// access log can read, not a socket that opens and closes.

// remotePathPrefix is the path space the Remote handler owns.
const remotePathPrefix = "/v1/remote/"

// maxRemoteChallengeBody bounds the challenge request: one device id.
const maxRemoteChallengeBody = 4 << 10

// remoteStatusGoingAway and the two Remote close codes, as the library's type.
const (
	remoteStatusGoingAway = websocket.StatusGoingAway
	remoteStatusReplaced  = websocket.StatusCode(protocol.RemoteCloseReplaced)
	remoteStatusRevoked   = websocket.StatusCode(protocol.RemoteCloseRevoked)
	remoteStatusRefused   = websocket.StatusCode(protocol.RemoteCloseNotAllowed)
)

// Handler serves the challenge and the connect endpoint. Anything else under
// the prefix is a JSON 404.
func (h *RemoteHub) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(protocol.RemoteChallengePath, h.handleChallenge)
	mux.HandleFunc(protocol.RemoteConnectPath, h.handleConnect)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
	})
	return mux
}

type remoteChallengeRequest struct {
	DeviceID string `json:"device_id"`
}

type remoteChallengeResponse struct {
	Nonce     string `json:"nonce"`
	ExpiresIn int    `json:"expires_in"`
}

// handleChallenge issues a nonce for an active pairing (RM-020). Every other
// device id -- unknown, pending, revoked, deleted -- is the same 404, so an
// unauthenticated caller learns nothing about which ids exist, and a device
// told 404 knows its pairing is gone either way.
func (h *RemoteHub) handleChallenge(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest,
			"this endpoint accepts POST")
		return
	}
	var req remoteChallengeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRemoteChallengeBody)).Decode(&req); err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"could not read the request body")
		return
	}
	if !strings.HasPrefix(req.DeviceID, identity.RemoteDeviceIDPrefix) || h.opts.Auth == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	nonce, ttl, err := h.opts.Auth.IssueRemoteChallenge(r.Context(), req.DeviceID)
	if err != nil {
		switch {
		case errors.Is(err, identity.ErrNotFound):
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
				"no active Remote pairing has this device id; pair again with qalum remote on")
		case errors.Is(err, identity.ErrUnavailable):
			h.opts.Logger.ErrorContext(r.Context(), "issue remote challenge", "error", err)
			srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
		default:
			h.opts.Logger.ErrorContext(r.Context(), "issue remote challenge", "error", err)
			srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal, "")
		}
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(remoteChallengeResponse{
		Nonce:     protocol.EncodeKey(nonce),
		ExpiresIn: int(ttl.Seconds()),
	})
}

// remoteAuthFailure maps an authentication failure onto the status and the
// error code RM-020 names. A stale nonce and a bad signature are both
// unauthorized: the device fetches another nonce either way, and which of the
// two it was is not for the caller to learn.
func remoteAuthFailure(err error) (int, srverrors.ErrorCode) {
	switch {
	case errors.Is(err, identity.ErrUnavailable):
		return http.StatusServiceUnavailable, srverrors.CodeUnavailable
	case errors.Is(err, identity.ErrRemotePairingRevoked):
		return http.StatusForbidden, "pairing_revoked"
	case errors.Is(err, identity.ErrRemoteNotAllowed):
		return http.StatusForbidden, "remote_not_allowed"
	case errors.Is(err, identity.ErrRemoteDeviceKeyRevoked):
		return http.StatusForbidden, "device_key_revoked"
	case errors.Is(err, identity.ErrNoAudience):
		return http.StatusInternalServerError, srverrors.CodeInternal
	default:
		return http.StatusUnauthorized, srverrors.CodeUnauthorized
	}
}

// handleConnect authenticates a Remote channel and serves it until it closes.
func (h *RemoteHub) handleConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest,
			"this endpoint accepts GET")
		return
	}
	ctx := r.Context()
	source, trusted := h.clientInfo(r)
	deviceID := strings.TrimSpace(r.Header.Get(protocol.HeaderRemoteDevice))
	nonce, nerr := base64.RawURLEncoding.DecodeString(strings.TrimSpace(r.Header.Get(protocol.HeaderChallenge)))
	sig := strings.TrimSpace(r.Header.Get(protocol.HeaderSignature))
	var dev *identity.RemoteDevice
	err := identity.ErrInvalidToken
	if h.opts.Auth != nil && deviceID != "" && nerr == nil && len(nonce) > 0 && sig != "" {
		dev, err = h.opts.Auth.AuthenticateRemote(ctx, deviceID, nonce, sig)
	}
	if err != nil {
		status, code := remoteAuthFailure(err)
		h.opts.Logger.InfoContext(ctx, "remote channel refused",
			"device_id", deviceID, "status", status, "error", err.Error())
		h.recordAuth(ctx, "", auditAuthFailure, map[string]interface{}{
			"channel": "remote", "device_id": deviceID, "reason": string(code),
			"source": source, "trusted": trusted,
		})
		srverrors.WriteJSON(w, r, status, code, "")
		return
	}

	c := &remoteConn{
		hub: h, deviceID: dev.ID, principalID: dev.PrincipalID,
		pairingVersion: dev.PairingVersion, connectedAt: time.Now().UTC(),
		writeTimeout: h.opts.WriteTimeout,
	}
	c.markSeen()
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// The device's own pings and the answers to ours both count as
		// hearing from it (RM-022).
		OnPingReceived: func(context.Context, []byte) bool { c.markSeen(); return true },
		OnPongReceived: func(context.Context, []byte) { c.markSeen() },
	})
	if err != nil {
		h.opts.Logger.InfoContext(ctx, "remote channel accept failed", "device_id", dev.ID, "error", err)
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(protocol.RemoteMaxMessageBytes)
	c.ws = ws
	c.gen = h.gen.Add(1)

	h.recordAuth(ctx, dev.PrincipalID, auditAuthSuccess, map[string]interface{}{
		"channel": "remote", "device_id": dev.ID, "generation": c.gen,
		"source": source, "trusted": trusted,
	})
	old, settled := h.attach(c)
	h.notify(settled)
	if old != nil {
		old.closeWith(remoteStatusReplaced, "replaced")
	}
	h.opts.Logger.InfoContext(ctx, "remote channel connected",
		"device_id", dev.ID, "principal_id", dev.PrincipalID, "generation", c.gen)

	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := c.send(protocol.RemoteMessage{
		T: protocol.RemoteHello, DeviceID: dev.ID, PairingVersion: dev.PairingVersion,
		Generation: c.gen, ServerTime: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		h.notify(h.detach(c))
		return
	}
	// A revocation that committed between the authentication above and the
	// attach found nothing here to close. Checking once more now that the
	// channel is registered closes that window: whatever commits after this
	// read finds the channel and closes it.
	if err := h.opts.Auth.ValidateRemote(connCtx, dev.ID, dev.PairingVersion); err != nil {
		var refusal *identity.RemoteRefusal
		if errors.As(err, &refusal) {
			h.refuseConn(c, refusal)
		}
	}

	go h.supervise(connCtx, c)
	h.readLoop(connCtx, c)
	cancel()
	h.notify(h.detach(c))
	_ = h.opts.Auth.TouchRemote(context.Background(), dev.ID, time.Now().UTC())
	h.opts.Logger.Info("remote channel disconnected", "device_id", dev.ID, "generation", c.gen)
}

// readLoop reads the device's messages until the channel ends. A message that
// is not JSON is skipped; one that says it is a snapshot and cannot be read as
// one counts as an invalid snapshot (RM-030).
func (h *RemoteHub) readLoop(ctx context.Context, c *remoteConn) {
	for {
		typ, data, err := c.ws.Read(ctx)
		if err != nil {
			return
		}
		c.markSeen()
		if typ != websocket.MessageText {
			continue
		}
		var m protocol.RemoteMessage
		derr := json.Unmarshal(data, &m)
		switch m.T {
		case protocol.RemoteSnapshot:
			if out := h.snapshot(c, m, derr == nil); out == snapshotInvalid {
				h.opts.Logger.Info("remote snapshot refused; the device is unsynced until the next valid one",
					"device_id", c.deviceID, "generation", c.gen, "seq", m.Seq)
			}
		case protocol.RemoteResult:
			if derr != nil {
				continue
			}
			if op, ok := h.result(c, m); ok {
				h.notify([]identity.RemoteOp{op})
			}
		}
	}
}

// supervise pings the device every PingInterval, drops it after IdleTimeout of
// silence (RM-022), and re-checks its pairing on every ping (RM-002): a
// revocation another node made, or one this node's hook missed, ends the
// channel within one interval.
func (h *RemoteHub) supervise(ctx context.Context, c *remoteConn) {
	every := h.opts.PingInterval
	if h.opts.IdleTimeout < every {
		every = h.opts.IdleTimeout
	}
	every /= 4
	if every < 5*time.Millisecond {
		every = 5 * time.Millisecond
	}
	t := time.NewTicker(every)
	defer t.Stop()
	lastPing, lastTouch := time.Now(), time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if now.Sub(c.seenAt()) > h.opts.IdleTimeout {
				h.opts.Logger.Info("remote channel idle; closing", "device_id", c.deviceID,
					"generation", c.gen, "idle", now.Sub(c.seenAt()).Round(time.Millisecond))
				// Not a close handshake: the device has not answered for a
				// minute and would not answer that either.
				_ = c.ws.CloseNow()
				return
			}
			if now.Sub(lastPing) < h.opts.PingInterval {
				continue
			}
			lastPing = now
			go c.ping(ctx, h.opts.IdleTimeout)
			if err := h.opts.Auth.ValidateRemote(ctx, c.deviceID, c.pairingVersion); err != nil {
				var refusal *identity.RemoteRefusal
				if errors.As(err, &refusal) {
					h.opts.Logger.Info("remote pairing no longer valid; closing the channel",
						"device_id", c.deviceID, "reason", refusal.Reason, "pairing_kept", refusal.PairingKept)
					h.refuseConn(c, refusal)
					return
				}
				// The store could not be asked. That is not a reason to
				// drop a device; the next tick asks again.
				h.opts.Logger.Warn("remote pairing not re-checked", "device_id", c.deviceID, "error", err)
			}
			if now.Sub(lastTouch) >= h.opts.TouchEvery {
				lastTouch = now
				_ = h.opts.Auth.TouchRemote(ctx, c.deviceID, now.UTC())
			}
		}
	}
}

func (h *RemoteHub) clientInfo(r *http.Request) (string, bool) {
	if h.opts.Trust == nil {
		return r.RemoteAddr, false
	}
	info := h.opts.Trust.Resolve(r)
	return info.ClientIP, info.ClientIPTrusted
}

func (h *RemoteHub) recordAuth(ctx context.Context, principalID, event string, detail map[string]interface{}) {
	if h.opts.Audit == nil {
		return
	}
	detail["request_id"] = logging.CorrelationFrom(ctx)
	if err := h.opts.Audit.Record(ctx, principalID, "", event, detail); err != nil {
		h.opts.Logger.Error("audit event not recorded", "event", event, "error", err)
	}
}

// remoteConn is one accepted Remote channel.
type remoteConn struct {
	hub            *RemoteHub
	ws             *websocket.Conn
	deviceID       string
	principalID    string
	pairingVersion int
	gen            int64
	connectedAt    time.Time
	writeTimeout   time.Duration

	lastSeen  atomic.Int64 // unix nanoseconds
	pinging   atomic.Bool
	closeOnce sync.Once
}

func (c *remoteConn) markSeen()         { c.lastSeen.Store(time.Now().UnixNano()) }
func (c *remoteConn) seenAt() time.Time { return time.Unix(0, c.lastSeen.Load()) }

// send writes one message. The library allows concurrent writers; each write
// has its own deadline, so one stuck device holds up nothing but itself.
func (c *remoteConn) send(m protocol.RemoteMessage) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.writeTimeout)
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageText, b)
}

// ping sends one ping and waits for its pong, at most one in flight: a device
// that stopped answering must not collect a goroutine per interval.
func (c *remoteConn) ping(ctx context.Context, timeout time.Duration) {
	if !c.pinging.CompareAndSwap(false, true) {
		return
	}
	defer c.pinging.Store(false)
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := c.ws.Ping(pctx); err == nil {
		c.markSeen()
	}
}

// revoke tells the device why, then closes with 4003 (RM-002). The message is
// written with a short deadline: a device that cannot take it is closed all
// the same.
func (c *remoteConn) revoke(reason string) {
	b, _ := json.Marshal(protocol.RemoteMessage{T: protocol.RemoteRevoke, Reason: reason})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = c.ws.Write(ctx, websocket.MessageText, b)
	cancel()
	c.closeWith(remoteStatusRevoked, reason)
}

// refuse closes with 4004 and no revoke message: the pairing stands, so the
// device keeps it and is refused at the handshake until it may connect again
// (RM-002).
func (c *remoteConn) refuse(reason string) {
	c.closeWith(remoteStatusRefused, reason)
}

// closeWith starts a close handshake in the background. The handshake waits
// for the device's answer, which nobody here should.
func (c *remoteConn) closeWith(code websocket.StatusCode, reason string) {
	c.closeOnce.Do(func() {
		go func() { _ = c.ws.Close(code, reason) }()
	})
}
