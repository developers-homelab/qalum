// Package server — Control Channel at /connect (WS-001..WS-007, CLI-001..003
// server side).
//
// WS-002 is the easy-to-get-subtly-wrong requirement (R-3): many WebSocket
// libraries complete the handshake before handing control to application
// code. coder/websocket's Accept writes the handshake response itself, so we
// MUST authenticate during the HTTP upgrade request and return HTTP 401
// *before* calling Accept. We do this in the handler's first lines.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/logging"
	"github.com/developers-homelab/qalum/internal/server/trust"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// ControlChannelOptions configures the /connect handler.
type ControlChannelOptions struct {
	Auth           Authenticator // WS-002
	AllowedOrigins []string      // WS-006
	KeepaliveEvery time.Duration // WS-003, default 30s
	PongTimeout    time.Duration // CLI-001, default 10s
	MissedPongsMax int           // WS-004, default 3
	Logger         *slog.Logger
	TunnelRegistry *TunnelRegistry
	ChannelMap     identity.ChannelMap // ID-034 revocation
	// Audit records channel authentication outcomes. AUD-006 requires failed
	// attempts to be in the record, not only in the log; a log line is not an
	// audit record and does not survive log rotation.
	Audit AuditRecorder
	// Trust resolves the originating address behind a proxy hop, so the
	// session row and the audit event name the caller rather than the edge.
	Trust *trust.Resolver
	// Metrics moves the active-channel gauge (OBS-007).
	Metrics LifecycleMetrics

	// WireHandler runs the client→server frame loop on the live channel. When
	// set, the Control Channel handler starts it after liveness supervision
	// and blocks on it; frames the client sends are delivered into the wire.Mux
	// that the DataPlane forwards through (C3). When nil, the handler only runs
	// liveness and blanks on the channel's closeCh (S1 behaviour).
	WireHandler WireLoop
}

// Authenticator resolves a presented credential at upgrade time. WS-002
// requires authentication before the handshake; a failed authenticator causes
// the handler to write 401 and return, never calling Accept.
type Authenticator interface {
	AuthenticateControlChannel(ctx context.Context, r *http.Request) (*identity.Credential, error)
}

// controlChannelHandler is the http.Handler for /connect.
type controlChannelHandler struct {
	opts ControlChannelOptions
}

// newControlChannelHandler constructs the /connect handler.
func newControlChannelHandler(opts ControlChannelOptions) http.Handler {
	if opts.KeepaliveEvery == 0 {
		opts.KeepaliveEvery = 30 * time.Second
	}
	if opts.PongTimeout == 0 {
		opts.PongTimeout = 10 * time.Second
	}
	if opts.MissedPongsMax == 0 {
		opts.MissedPongsMax = 3
	}
	return &controlChannelHandler{opts: opts}
}

func (h *controlChannelHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Inject a correlation id per OBS-004 so all downstream responses (401,
	// 403, errors) carry X-Qalum-Request-Id.
	ctx := logging.WithCorrelation(r.Context(), logging.NewCorrelationID())
	r = r.WithContext(ctx)
	rid := reqIDFromCtx(ctx)

	// WS-002: authenticate BEFORE handshake. Return HTTP 401; do NOT upgrade
	// and then close with a WebSocket status code (that obscures the failure
	// from HTTP-layer observability — see milestones R-3).
	peer := h.clientInfo(r)

	cred, err := h.opts.Auth.AuthenticateControlChannel(r.Context(), r)
	if err != nil {
		w.Header().Set("X-Qalum-Request-Id", rid)
		status, code := authFailureStatus(err)
		http.Error(w, `{"error":"`+code+`","code":`+strconv.Itoa(status)+`}`, status)
		if h.opts.Logger != nil {
			h.opts.Logger.Info("control channel upgrade rejected",
				"reason", "auth_failed", "error", err.Error(),
				"status", status, "request_id", rid)
		}
		// AUD-006. The principal is unknown by definition here; the source
		// address and the correlation id are what make a rejected attempt
		// traceable. ID-021: the reason stays generic so the record cannot be
		// used to tell a wrong secret from an unknown one.
		h.recordAuth(r.Context(), nil, auditAuthFailure, map[string]interface{}{
			"source":     peer.Address,
			"trusted":    peer.Trusted,
			"request_id": rid,
		})
		return
	}

	// WS-006: reject foreign Origin when present. Absent Origin (CLI) is OK
	// (WS-007), subject to auth above. No Origin header is the normal CLI case.
	if origin := r.Header.Get("Origin"); origin != "" {
		if !originAllowed(origin, h.opts.AllowedOrigins) {
			w.Header().Set("X-Qalum-Request-Id", rid)
			http.Error(w, `{"error":"origin_not_allowed","code":403}`, http.StatusForbidden)
			return
		}
	}

	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// originPatterns handles WS-006; we also check above for clarity and
		// logging so a 403 appears in access logs rather than a silent reject.
		OriginPatterns: originPatterns(h.opts.AllowedOrigins),
	})
	if err != nil {
		if h.opts.Logger != nil {
			h.opts.Logger.Info("control channel accept failed",
				"error", err.Error(), "request_id", rid)
		}
		return
	}
	defer c.Close(websocket.StatusInternalError, "internal error")
	// Without this the library's 32 KiB default applies, which is smaller than
	// a full body frame once base64 has expanded it -- so a large upload closed
	// the Control Channel instead of failing one request (protocol.MaxFrameBytes).
	c.SetReadLimit(protocol.MaxFrameBytes)

	ch := &liveChannel{
		cred:      cred,
		conn:      c,
		closeOnce: &sync.Once{},
		closeCh:   make(chan struct{}),
		credID:    cred.ID,
	}
	if h.opts.ChannelMap != nil {
		h.opts.ChannelMap.Register(ch)
		defer h.opts.ChannelMap.Unregister(ch.CredentialID(), ch)
	}
	if h.opts.Metrics != nil {
		h.opts.Metrics.IncActiveChannels()
		defer h.opts.Metrics.DecActiveChannels()
	}
	if h.opts.Logger != nil {
		h.opts.Logger.Info("control channel connected",
			"credential_id", cred.ID, "principal_id", cred.PrincipalID,
			"request_id", rid)
	}
	defer func() {
		if h.opts.Logger != nil {
			h.opts.Logger.Info("control channel disconnected",
				"credential_id", cred.ID, "principal_id", cred.PrincipalID)
		}
	}()

	// WS-005: enable TCP keepalive on the underlying socket so a silently
	// dropped path is bounded. coder/websocket exposes the net.Conn via
	// SetReadLimit / Ping; we rely on Keepalive being set in dial/listen opts
	// and the server's listener having KeepAlive enabled (set in Run).

	h.recordAuth(r.Context(), cred, auditAuthSuccess, map[string]interface{}{
		"source":     peer.Address,
		"trusted":    peer.Trusted,
		"request_id": rid,
	})

	// WS-003/WS-004/CLI-001: ping on idle, close after N missed pongs.
	ctx, cancel := context.WithCancel(withClientInfo(r.Context(), peer))
	defer cancel()
	h.supervise(ctx, ch, cred)

	// C3: when a WireHandler is configured, run the client frame loop on the
	// channel (prefix negotiation + resp/body delivery into the data plane's
	// mux). It blocks until ctx cancels or the client disconnects; the ping
	// supervisor keeps running in parallel.
	if h.opts.WireHandler != nil {
		if err := h.opts.WireHandler.Serve(ctx, ch.conn, cred, h.opts.Logger); err != nil && !isClosedErr(err) {
			if h.opts.Logger != nil {
				h.opts.Logger.Info("control channel wire loop ended with error",
					"credential_id", cred.ID, "error", err.Error())
			}
		}
		// The loop ends when the client goes or the channel is closed under
		// it, and either way the channel is over. Waiting on closeCh here
		// held the handler -- its ChannelMap entry, the active-channel gauge,
		// the "disconnected" line -- until the supervisor had missed
		// MissedPongsMax pings: about 90 seconds after every disconnect with
		// the defaults (docs/qc/2026-08-26-capacity.md F-1).
		return
	}
	<-ch.closeCh
}

// isClosedErr reports whether err indicates a normal/peer close, so the wire
// loop shutdown is logged as a disconnect rather than a failure.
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

// liveChannel implements identity.Channel so the ChannelMap can close it on
// revocation (ID-034).
type liveChannel struct {
	cred      *identity.Credential
	conn      *websocket.Conn
	closeOnce *sync.Once
	closeCh   chan struct{}
	credID    string
	mu        sync.Mutex
	closedWhy identity.CloseReason
}

func (c *liveChannel) CredentialID() string { return c.credID }

func (c *liveChannel) Close(reason identity.CloseReason) {
	c.mu.Lock()
	c.closedWhy = reason
	c.mu.Unlock()
	c.closeOnce.Do(func() {
		// ID-035: reason is distinguishable. Map back to a websocket close code.
		code := websocket.StatusPolicyViolation
		switch reason {
		case identity.CloseReasonRevoked:
			code = websocket.StatusPolicyViolation // "credential no longer valid"
		case identity.CloseReasonShutdown:
			code = websocket.StatusGoingAway
		case identity.CloseReasonClosedByOwner:
			// CN-054: a deliberate close, not a policy failure. Normal closure
			// carries the reason text, which is what the client classifies on;
			// the code says "this connection is finished", not "you did
			// something wrong".
			code = websocket.StatusNormalClosure
		}
		_ = c.conn.Close(code, string(reason))
		close(c.closeCh)
	})
}

// supervise sends pings at KeepaliveEvery and closes the channel after
// MissedPongsMax consecutive misses (WS-003/WS-004/CLI-001).
func (h *controlChannelHandler) supervise(ctx context.Context, ch *liveChannel, cred *identity.Credential) {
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
						h.opts.Logger.Info("control channel pong missing",
							"credential_id", cred.ID, "missed", missed)
					}
					if missed >= h.opts.MissedPongsMax {
						if h.opts.Logger != nil {
							h.opts.Logger.Info("control channel closing after missed pongs",
								"credential_id", cred.ID, "missed", missed)
						}
						ch.Close(identity.CloseReasonError)
						return
					}
				} else {
					missed = 0
				}
			}
		}
	}()
	// WS-005: enable TCP keepalive on the channel socket. coder/websocket
	// doesn't expose the raw net.Conn here; the listener sets a keepalive
	// period instead (see publicMux listener config in Run). Keep this note:
	// TCPKeepAlive is configured in the net.Listener via ListenConfig.
}

// originAllowed reports whether origin is in the allowlist (WS-006).
func originAllowed(origin string, allowed []string) bool {
	if len(allowed) == 0 {
		return false // explicit allowlist; absence blocks all browser origins
	}
	for _, a := range allowed {
		if a == origin {
			return true
		}
		// Match scheme+host(+port) patterns.
		if strings.Contains(a, "*") {
			if matchOriginPattern(a, origin) {
				return true
			}
		}
	}
	return false
}

func originPatterns(allowed []string) []string {
	// coder/websocket's OriginPatterns allows glob patterns like "*.example.com".
	out := make([]string, 0, len(allowed))
	for _, a := range allowed {
		out = append(out, a)
	}
	return out
}

func matchOriginPattern(pattern, origin string) bool {
	// crude: treat patterns like "https://*.example.com" by splitting scheme.
	pfx := ""
	if i := strings.Index(pattern, "://"); i >= 0 {
		pfx = pattern[:i+3]
		pattern = pattern[i+3:]
	}
	if pfx != "" && !strings.HasPrefix(origin, pfx) {
		return false
	}
	rest := origin[len(pfx):]
	return globMatch(pattern, rest)
}

func globMatch(pattern, s string) bool {
	if pattern == "" || pattern == s {
		return pattern == s
	}
	idx := strings.Index(pattern, "*")
	if idx < 0 {
		return false
	}
	// "*.example.com" stands for exactly one label, the same rule HM-004
	// applies to tunnel hosts. Matching on the suffix alone would admit
	// a.b.example.com, and origin checking is the only browser-supplied
	// signal WS-006 has to work with.
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[1:] // ".example.com"
		if !strings.HasSuffix(s, suffix) {
			return false
		}
		label := s[:len(s)-len(suffix)]
		return label != "" && !strings.Contains(label, ".")
	}
	// "api*" matches any non-empty continuation, but still within one label.
	prefix := pattern[:idx]
	if !strings.HasPrefix(s, prefix) {
		return false
	}
	rest := s[len(prefix):]
	return rest != "" && !strings.Contains(rest, ".")
}

var _ = fmt.Sprintf
var _ = net.Listen

// clientInfo resolves the originating address for this upgrade. Behind a
// trusted hop that is the forwarded address; otherwise it is the transport
// peer, which is what TP-004 requires when the hop cannot be trusted.
//
// Trusted records whether the proxy configuration vouched for the address, so
// a reader of the session row can tell an attested client address from the
// transport peer we fell back to (TP-004). The resolver answers it, as it
// does for the console: asking IsTrustedHop of the peer here knew neither
// trustedHopCount nor the PROXY protocol header.
func (h *controlChannelHandler) clientInfo(r *http.Request) clientInfo {
	info := h.opts.Trust.Resolve(r)
	return clientInfo{Address: info.ClientIP, Trusted: info.ClientIPTrusted}
}

// recordAuth writes one authentication outcome to the audit trail.
func (h *controlChannelHandler) recordAuth(ctx context.Context, cred *identity.Credential, event string, detail map[string]interface{}) {
	if h.opts.Audit == nil {
		return
	}
	var principalID, credID string
	if cred != nil {
		principalID, credID = cred.PrincipalID, cred.ID
	}
	if err := h.opts.Audit.Record(ctx, principalID, credID, event, detail); err != nil && h.opts.Logger != nil {
		h.opts.Logger.Error("audit event not recorded", "event", event, "error", err)
	}
}

// authFailureStatus maps an authentication failure onto the status the upgrade
// answers with.
//
// A client told 401 for everything cannot tell "my key is gone, log in again"
// from "my challenge went stale, ask for another", and those have opposite
// recoveries: one is terminal and one is an immediate retry. The body stays
// coarse -- it never says whether a secret was wrong or unknown (ID-021) --
// but the status says what to do next.
func authFailureStatus(err error) (int, string) {
	switch {
	case errors.Is(err, identity.ErrUnavailable):
		// The server could not look the challenge up. Neither the credential
		// nor the nonce has been judged, so neither is blamed.
		return http.StatusServiceUnavailable, "unavailable"
	case errors.Is(err, identity.ErrUnknownChallenge):
		// Not a credential problem: fetch a new challenge and try again.
		return http.StatusConflict, "challenge_expired"
	case errors.Is(err, identity.ErrRevoked), errors.Is(err, identity.ErrSuspended):
		// Terminal. The client stops rather than backing off (ID-035).
		return http.StatusForbidden, "revoked"
	default:
		return http.StatusUnauthorized, "unauthorized"
	}
}
