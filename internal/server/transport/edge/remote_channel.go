package edge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	remotecontracts "github.com/developers-homelab/qalum/internal/server/modules/remote/contracts"
	"github.com/developers-homelab/qalum/internal/server/trust"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

const (
	remotePathPrefix        = "/v1/remote/"
	maxRemoteChallengeBody  = 4 << 10
	remoteStatusGoingAway   = websocket.StatusGoingAway
	remoteStatusReplaced    = websocket.StatusCode(protocol.RemoteCloseReplaced)
	remoteStatusRevoked     = websocket.StatusCode(protocol.RemoteCloseRevoked)
	remoteStatusRefused     = websocket.StatusCode(protocol.RemoteCloseNotAllowed)
	defaultRemotePingEvery  = 20 * time.Second
	defaultRemoteDeadAfter  = 60 * time.Second
	defaultRemoteCheckEvery = 30 * time.Second
	defaultRemoteTouchEvery = 60 * time.Second
	defaultRemoteWriteTO    = 10 * time.Second
)

// RemoteChannelOptions configures the /v1/remote/* WebSocket transport.
type RemoteChannelOptions struct {
	Auth            remotecontracts.RemoteAuthenticator
	Commands        remotecontracts.RemoteCommandPort
	Access          accesscontracts.AccessService
	Trust           *trust.Resolver
	Logger          *slog.Logger
	PingInterval    time.Duration
	DeadAfter       time.Duration
	RevalidateEvery time.Duration
	TouchEvery      time.Duration
	WriteTimeout    time.Duration
}

// RemoteChannelHandler serves POST /v1/remote/challenge and GET /v1/remote/connect (RM-020..023).
type RemoteChannelHandler struct {
	opts RemoteChannelOptions
}

// NewRemoteChannelHandler builds the Control Host /v1/remote/* HTTP handler.
func NewRemoteChannelHandler(opts RemoteChannelOptions) *RemoteChannelHandler {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.PingInterval <= 0 {
		opts.PingInterval = defaultRemotePingEvery
	}
	if opts.DeadAfter <= 0 {
		opts.DeadAfter = defaultRemoteDeadAfter
	}
	if opts.RevalidateEvery <= 0 {
		opts.RevalidateEvery = defaultRemoteCheckEvery
	}
	if opts.TouchEvery <= 0 {
		opts.TouchEvery = defaultRemoteTouchEvery
	}
	if opts.WriteTimeout <= 0 {
		opts.WriteTimeout = defaultRemoteWriteTO
	}
	return &RemoteChannelHandler{opts: opts}
}

// Handler returns the http.Handler mounted under /v1/remote/ on the Control Host.
func (h *RemoteChannelHandler) Handler() http.Handler {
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

func (h *RemoteChannelHandler) handleChallenge(w http.ResponseWriter, r *http.Request) {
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
	if !strings.HasPrefix(req.DeviceID, remotecontracts.RemoteDeviceIDPrefix) || h.opts.Auth == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	nonce, ttl, err := h.opts.Auth.IssueRemoteChallenge(r.Context(), req.DeviceID)
	if err != nil {
		switch {
		case errors.Is(err, remotecontracts.ErrNotFound):
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
				"no active Remote pairing has this device id; pair again with qalum remote on")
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

func remoteAuthFailure(err error) (int, srverrors.ErrorCode) {
	switch {
	case errors.Is(err, remotecontracts.ErrRemotePairingRevoked):
		return http.StatusForbidden, "pairing_revoked"
	case errors.Is(err, remotecontracts.ErrRemoteNotAllowed):
		return http.StatusForbidden, "remote_not_allowed"
	case errors.Is(err, remotecontracts.ErrRemoteDeviceKeyRevoked):
		return http.StatusForbidden, "device_key_revoked"
	case errors.Is(err, remotecontracts.ErrNoAudience):
		return http.StatusInternalServerError, srverrors.CodeInternal
	default:
		return http.StatusUnauthorized, srverrors.CodeUnauthorized
	}
}

func (h *RemoteChannelHandler) handleConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest,
			"this endpoint accepts GET")
		return
	}
	ctx := r.Context()
	peer := h.resolvePeer(r)
	deviceID := strings.TrimSpace(r.Header.Get(protocol.HeaderRemoteDevice))
	nonce, nerr := base64.RawURLEncoding.DecodeString(strings.TrimSpace(r.Header.Get(protocol.HeaderChallenge)))
	sig := strings.TrimSpace(r.Header.Get(protocol.HeaderSignature))

	var dev *remotecontracts.RemoteDevice
	err := remotecontracts.ErrInvalidToken
	if h.opts.Auth != nil && deviceID != "" && nerr == nil && len(nonce) > 0 && sig != "" {
		dev, err = h.opts.Auth.AuthenticateRemote(ctx, deviceID, nonce, sig)
	}
	if err != nil {
		status, code := remoteAuthFailure(err)
		h.opts.Logger.InfoContext(ctx, "remote channel refused",
			"device_id", deviceID, "status", status, "error", err.Error())
		h.recordAudit(ctx, "", "auth_failure", map[string]any{
			"channel": "remote", "device_id": deviceID, "reason": string(code),
			"source": peer.Address, "trusted": peer.Trusted,
		})
		srverrors.WriteJSON(w, r, status, code, "")
		return
	}

	handle := &wsRemoteHandle{
		writeTimeout: h.opts.WriteTimeout,
	}
	handle.markSeen()

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OnPingReceived: func(context.Context, []byte) bool { handle.markSeen(); return true },
		OnPongReceived: func(context.Context, []byte) { handle.markSeen() },
	})
	if err != nil {
		h.opts.Logger.InfoContext(ctx, "remote channel accept failed", "device_id", dev.ID, "error", err)
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(protocol.RemoteMaxMessageBytes)
	handle.ws = ws

	gen := h.opts.Commands.Attach(dev.ID, dev.PrincipalID, dev.PairingVersion, handle)
	h.recordAudit(ctx, dev.PrincipalID, "auth_success", map[string]any{
		"channel": "remote", "device_id": dev.ID, "generation": gen,
		"source": peer.Address, "trusted": peer.Trusted,
	})
	h.opts.Logger.InfoContext(ctx, "remote channel connected",
		"device_id", dev.ID, "principal_id", dev.PrincipalID, "generation", gen)

	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if err := handle.Send(protocol.RemoteMessage{
		T:              protocol.RemoteHello,
		DeviceID:       dev.ID,
		PairingVersion: dev.PairingVersion,
		Generation:     gen,
		ServerTime:     time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		h.opts.Commands.Detach(dev.ID, gen)
		return
	}

	// Close the narrow window between AuthenticateRemote and Attach (RM-002).
	if err := h.opts.Auth.ValidateRemote(connCtx, dev.ID, dev.PairingVersion); err != nil {
		var refusal *remotecontracts.RemoteRefusal
		if errors.As(err, &refusal) {
			h.opts.Commands.RefuseConn(dev.ID, gen, refusal)
		}
	}

	go h.supervise(connCtx, dev.ID, dev.PairingVersion, gen, handle)
	h.readLoop(connCtx, dev.ID, gen, handle)
	cancel()
	h.opts.Commands.Detach(dev.ID, gen)
	_ = h.opts.Auth.TouchRemote(context.Background(), dev.ID, time.Now().UTC())
	h.opts.Logger.Info("remote channel disconnected", "device_id", dev.ID, "generation", gen)
}

func (h *RemoteChannelHandler) readLoop(ctx context.Context, deviceID string, gen int64, handle *wsRemoteHandle) {
	for {
		typ, data, err := handle.ws.Read(ctx)
		if err != nil {
			return
		}
		handle.markSeen()
		if typ != websocket.MessageText {
			continue
		}
		var m protocol.RemoteMessage
		derr := json.Unmarshal(data, &m)
		switch m.T {
		case protocol.RemoteSnapshot:
			if out := h.opts.Commands.ApplySnapshot(deviceID, gen, m, derr == nil); out == remotecontracts.SnapshotInvalid {
				h.opts.Logger.Info("remote snapshot refused; the device is unsynced until the next valid one",
					"device_id", deviceID, "generation", gen, "seq", m.Seq)
			}
		case protocol.RemoteResult:
			if derr != nil {
				continue
			}
			_, _ = h.opts.Commands.ApplyResult(deviceID, gen, m)
		}
	}
}

func (h *RemoteChannelHandler) supervise(ctx context.Context, deviceID string, pairingVersion int, gen int64, handle *wsRemoteHandle) {
	ping := time.NewTicker(h.opts.PingInterval)
	check := time.NewTicker(h.opts.RevalidateEvery)
	touch := time.NewTicker(h.opts.TouchEvery)
	defer ping.Stop()
	defer check.Stop()
	defer touch.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			if time.Since(handle.lastSeen()) > h.opts.DeadAfter {
				handle.closeWith(remoteStatusGoingAway, "heartbeat timeout")
				return
			}
			pingCtx, cancel := context.WithTimeout(ctx, h.opts.WriteTimeout)
			err := handle.ws.Ping(pingCtx)
			cancel()
			if err == nil {
				handle.markSeen()
			}
		case <-check.C:
			if h.opts.Auth == nil {
				continue
			}
			err := h.opts.Auth.ValidateRemote(ctx, deviceID, pairingVersion)
			if err == nil {
				continue
			}
			var refusal *remotecontracts.RemoteRefusal
			if errors.As(err, &refusal) {
				h.opts.Commands.RefuseConn(deviceID, gen, refusal)
				return
			}
		case <-touch.C:
			if h.opts.Auth != nil {
				_ = h.opts.Auth.TouchRemote(ctx, deviceID, time.Now().UTC())
			}
		}
	}
}

func (h *RemoteChannelHandler) resolvePeer(r *http.Request) peerClientInfo {
	if h.opts.Trust == nil {
		return peerClientInfo{Address: r.RemoteAddr, Trusted: false}
	}
	info := h.opts.Trust.Resolve(r)
	return peerClientInfo{Address: info.ClientIP, Trusted: info.ClientIPTrusted}
}

func (h *RemoteChannelHandler) recordAudit(ctx context.Context, principalID, event string, detail map[string]any) {
	if h.opts.Access == nil {
		return
	}
	_ = h.opts.Access.RecordAudit(ctx, principalID, "", event, detail)
}

// wsRemoteHandle implements remotecontracts.RemoteChannelHandle over a coder/websocket.Conn.
type wsRemoteHandle struct {
	ws           *websocket.Conn
	writeTimeout time.Duration
	writeMu      sync.Mutex
	seenUnixNano atomic.Int64
	closeOnce    sync.Once
}

func (c *wsRemoteHandle) markSeen() {
	c.seenUnixNano.Store(time.Now().UnixNano())
}

func (c *wsRemoteHandle) lastSeen() time.Time {
	return time.Unix(0, c.seenUnixNano.Load())
}

func (c *wsRemoteHandle) Send(msg protocol.RemoteMessage) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	wctx, cancel := context.WithTimeout(context.Background(), c.writeTimeout)
	defer cancel()
	return c.ws.Write(wctx, websocket.MessageText, b)
}

func (c *wsRemoteHandle) closeWith(code websocket.StatusCode, reason string) {
	c.closeOnce.Do(func() {
		if c.ws != nil {
			_ = c.ws.Close(code, reason)
		}
	})
}

func (c *wsRemoteHandle) Revoke(reason string)         { c.closeWith(remoteStatusRevoked, reason) }
func (c *wsRemoteHandle) Refuse(reason string)         { c.closeWith(remoteStatusRefused, reason) }
func (c *wsRemoteHandle) Replace()                     { c.closeWith(remoteStatusReplaced, "replaced") }
func (c *wsRemoteHandle) CloseGoingAway(reason string) { c.closeWith(remoteStatusGoingAway, reason) }

var _ remotecontracts.RemoteChannelHandle = (*wsRemoteHandle)(nil)
