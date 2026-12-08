package edge

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/developers-homelab/qalum/internal/logging"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	exposurecontracts "github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
	"github.com/developers-homelab/qalum/internal/server/trust"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// ControlChannelOptions configures the /connect WebSocket Control Channel.
type ControlChannelOptions struct {
	Verifier       accesscontracts.TunnelCredentialVerifier
	Access         accesscontracts.AccessService
	Exposure       exposurecontracts.ExposurePort
	Channels       *ChannelMux
	Trust          *trust.Resolver
	Metrics        LifecycleMetrics
	AllowedOrigins []string
	KeepaliveEvery time.Duration
	PongTimeout    time.Duration
	MissedPongsMax int
	Logger         *slog.Logger
}

type peerClientInfo struct {
	Address string
	Trusted bool
}

type controlChannelHandler struct {
	opts ControlChannelOptions
}

func newControlChannelHandler(opts ControlChannelOptions) http.Handler {
	if opts.KeepaliveEvery <= 0 {
		opts.KeepaliveEvery = 30 * time.Second
	}
	if opts.PongTimeout <= 0 {
		opts.PongTimeout = 10 * time.Second
	}
	if opts.MissedPongsMax <= 0 {
		opts.MissedPongsMax = 3
	}
	return &controlChannelHandler{opts: opts}
}

func (h *controlChannelHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rid := logging.CorrelationFrom(ctx)
	if rid == "" {
		rid = logging.NewCorrelationID()
		ctx = logging.WithCorrelation(ctx, rid)
		r = r.WithContext(ctx)
	}
	peer := h.resolvePeer(r)

	// WS-002: authenticate strictly BEFORE WebSocket handshake.
	tp, err := h.authenticate(ctx, r)
	if err != nil {
		status, code, msg := authFailureStatus(err)
		srverrors.WriteJSON(w, r, status, code, msg)
		if h.opts.Logger != nil {
			h.opts.Logger.Info("control channel upgrade rejected",
				"reason", "auth_failed", "error", err.Error(),
				"status", status, "request_id", rid)
		}
		if !errors.Is(err, accesscontracts.ErrUnavailable) {
			h.recordAudit(ctx, "", "", "auth_failure", map[string]any{
				"source":     peer.Address,
				"trusted":    peer.Trusted,
				"request_id": rid,
			})
		}
		return
	}

	// WS-006: reject foreign Origin when present (absent Origin is CLI, WS-007).
	if origin := r.Header.Get("Origin"); origin != "" {
		if !originAllowed(origin, h.opts.AllowedOrigins) {
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.ErrorCode("origin_not_allowed"), "origin not allowed")
			return
		}
	}

	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: append([]string(nil), h.opts.AllowedOrigins...),
	})
	if err != nil {
		if h.opts.Logger != nil {
			h.opts.Logger.Info("control channel accept failed", "error", err.Error(), "request_id", rid)
		}
		return
	}
	defer c.Close(websocket.StatusInternalError, "internal error")
	c.SetReadLimit(protocol.MaxFrameBytes)

	ch := &liveChannel{
		conn:      c,
		credID:    tp.CredentialID,
		closeOnce: &sync.Once{},
		closeCh:   make(chan struct{}),
	}
	if h.opts.Exposure != nil {
		h.opts.Exposure.TrackChannel(tp.PrincipalID, ch)
		defer h.opts.Exposure.UntrackChannel(tp.PrincipalID, ch)
	}
	if h.opts.Metrics != nil {
		h.opts.Metrics.IncActiveChannels()
		defer h.opts.Metrics.DecActiveChannels()
	}
	if h.opts.Logger != nil {
		h.opts.Logger.Info("control channel connected",
			"credential_id", tp.CredentialID, "principal_id", tp.PrincipalID, "request_id", rid)
		defer h.opts.Logger.Info("control channel disconnected",
			"credential_id", tp.CredentialID, "principal_id", tp.PrincipalID)
	}

	h.recordAudit(ctx, tp.PrincipalID, tp.CredentialID, "auth_success", map[string]any{
		"source":     peer.Address,
		"trusted":    peer.Trusted,
		"request_id": rid,
		"kind":       tp.CredentialKind,
	})

	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	h.supervise(connCtx, ch, tp.CredentialID)

	if h.opts.Exposure != nil && h.opts.Channels != nil {
		if err := h.runControlWireLoop(connCtx, c, ch, tp, peer); err != nil && !isClosedErr(err) {
			if h.opts.Logger != nil {
				h.opts.Logger.Info("control channel wire loop ended with error",
					"credential_id", tp.CredentialID, "error", err.Error())
			}
		}
		return
	}
	<-ch.closeCh
}

func (h *controlChannelHandler) authenticate(ctx context.Context, r *http.Request) (accesscontracts.TunnelPrincipal, error) {
	if h.opts.Verifier == nil {
		return accesscontracts.TunnelPrincipal{}, accesscontracts.ErrUnauthorized
	}
	// Path 1: Ed25519 device key headers (AUTH-030).
	if keyID := strings.TrimSpace(r.Header.Get(protocol.HeaderDeviceKeyID)); keyID != "" {
		return h.opts.Verifier.VerifyDeviceKeyChallenge(ctx, accesscontracts.SignedRequest{
			KeyID:     keyID,
			Challenge: strings.TrimSpace(r.Header.Get(protocol.HeaderChallenge)),
			Signature: strings.TrimSpace(r.Header.Get(protocol.HeaderSignature)),
		})
	}
	// Path 2: Bearer API key (AUTH-001).
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
		token := strings.TrimSpace(authz[7:])
		if token != "" {
			return h.opts.Verifier.VerifyAPIKey(ctx, token)
		}
	}
	return accesscontracts.TunnelPrincipal{}, accesscontracts.ErrUnauthorized
}

type liveChannel struct {
	conn      *websocket.Conn
	credID    string
	closeOnce *sync.Once
	closeCh   chan struct{}
}

func (c *liveChannel) CredentialID() string { return c.credID }

func (c *liveChannel) Close(reason string) {
	c.closeOnce.Do(func() {
		code := websocket.StatusPolicyViolation
		switch reason {
		case "shutdown":
			code = websocket.StatusGoingAway
		case "closed_by_owner":
			code = websocket.StatusNormalClosure
		}
		_ = c.conn.Close(code, reason)
		close(c.closeCh)
	})
}

func (h *controlChannelHandler) supervise(ctx context.Context, ch *liveChannel, credID string) {
	go func() {
		ticker := time.NewTicker(h.opts.KeepaliveEvery)
		defer ticker.Stop()
		missed := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pingCtx, cancel := context.WithTimeout(ctx, h.opts.PongTimeout)
				err := ch.conn.Ping(pingCtx)
				cancel()
				if err != nil {
					missed++
					if h.opts.Logger != nil {
						h.opts.Logger.Info("control channel pong missing", "credential_id", credID, "missed", missed)
					}
					if missed >= h.opts.MissedPongsMax {
						if h.opts.Logger != nil {
							h.opts.Logger.Info("control channel closing after missed pongs", "credential_id", credID, "missed", missed)
						}
						ch.Close("error")
						return
					}
				} else {
					missed = 0
				}
			}
		}
	}()
}

func (h *controlChannelHandler) resolvePeer(r *http.Request) peerClientInfo {
	if h.opts.Trust == nil {
		return peerClientInfo{Address: r.RemoteAddr, Trusted: false}
	}
	info := h.opts.Trust.Resolve(r)
	return peerClientInfo{Address: info.ClientIP, Trusted: info.ClientIPTrusted}
}

func (h *controlChannelHandler) recordAudit(ctx context.Context, principalID, credID, event string, detail map[string]any) {
	if h.opts.Access == nil {
		return
	}
	if err := h.opts.Access.RecordAudit(ctx, principalID, credID, event, detail); err != nil && h.opts.Logger != nil {
		h.opts.Logger.Error("audit event not recorded", "event", event, "error", err)
	}
}

func authFailureStatus(err error) (int, srverrors.ErrorCode, string) {
	switch {
	case errors.Is(err, accesscontracts.ErrUnavailable):
		return http.StatusServiceUnavailable, srverrors.CodeUnavailable, ""
	case errors.Is(err, accesscontracts.ErrChallengeReplay):
		return http.StatusConflict, srverrors.ErrorCode("challenge_expired"), "challenge unknown or already used"
	case errors.Is(err, accesscontracts.ErrCredentialRevoked), errors.Is(err, accesscontracts.ErrAccountSuspended):
		return http.StatusForbidden, srverrors.ErrorCode("revoked"), "credential or account is no longer active"
	default:
		return http.StatusUnauthorized, srverrors.CodeUnauthorized, ""
	}
}

func isClosedErr(err error) bool {
	if err == nil {
		return true
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "eof") ||
		strings.Contains(s, "statusnormalclosure") ||
		strings.Contains(s, "closed") ||
		strings.Contains(s, "connection reset")
}

func originAllowed(origin string, allowed []string) bool {
	if len(allowed) == 0 {
		return false
	}
	for _, a := range allowed {
		if a == origin {
			return true
		}
		if strings.Contains(a, "*") && matchOriginPattern(a, origin) {
			return true
		}
	}
	return false
}

func matchOriginPattern(pattern, origin string) bool {
	pfx := ""
	if i := strings.Index(pattern, "://"); i >= 0 {
		pfx = pattern[:i+3]
		pattern = pattern[i+3:]
	}
	if pfx != "" && !strings.HasPrefix(origin, pfx) {
		return false
	}
	return globMatch(pattern, origin[len(pfx):])
}

func globMatch(pattern, s string) bool {
	if pattern == "" || pattern == s {
		return pattern == s
	}
	idx := strings.Index(pattern, "*")
	if idx < 0 {
		return false
	}
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[1:]
		if !strings.HasSuffix(s, suffix) {
			return false
		}
		label := s[:len(s)-len(suffix)]
		return label != "" && !strings.Contains(label, ".")
	}
	prefix := pattern[:idx]
	if !strings.HasPrefix(s, prefix) {
		return false
	}
	rest := s[len(prefix):]
	return rest != "" && !strings.Contains(rest, ".")
}
