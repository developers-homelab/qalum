// Package server wires the QALUM control and data plane. It is the only
// package that owns listeners. Public traffic is separated from the admin
// listener (OBS-003) so health and metrics are not reachable through any
// registered domain.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/logging"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/internal/server/metrics"
	"github.com/developers-homelab/qalum/internal/server/proxyproto"
	"github.com/developers-homelab/qalum/internal/server/routing"
	"github.com/developers-homelab/qalum/internal/server/trust"
)

// Server holds the configured listeners. The data-plane handlers land in S2;
// S0 establishes the two-listener shape and health endpoints. S1 wires the
// Control Channel at /connect (WS-001..WS-007).
type Server struct {
	cfg    *config.Config
	logger *slog.Logger
	public *http.Server
	admin  *http.Server
	debug  *http.Server // OBS-008; nil when server.debugListen is empty

	controlOpts   *ControlChannelOptions
	tunnels       *TunnelRegistry
	dataPlane     *routing.DataPlane // S2: resolves + forwards public requests
	authHandler   http.Handler       // I2: /v1/auth/* — discovery, device-key login, local accounts
	consoleAPI    http.Handler       // v0.2: /v1/console/* — management API (CN-003)
	consolePage   http.Handler       // v0.2: /console/* — the embedded frontend (CN-073)
	remote        http.Handler       // 0.7: /v1/remote/* — Qalum Remote channels (RM-020)
	trustResolver *trust.Resolver    // S3: trusted-proxy forwarded metadata resolution
	metrics       *metrics.Metrics   // S4: OBS-002 Prometheus metrics
	draining      atomic.Bool        // S4: SC-005 graceful drain flag
}

// New constructs a Server from cfg. It does not start listeners.
func New(cfg *config.Config, logger *slog.Logger) (*Server, error) {
	if cfg == nil {
		return nil, errors.New("server: config is nil")
	}
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		cfg:     cfg,
		logger:  logger,
		tunnels: NewTunnelRegistry(),
	}

	// SRV-002: the server MUST operate correctly with no Edge Proxy present,
	// over plain HTTP on its configured listener, for development/testing.
	// No TLS assumption here; public TLS is a Deployment concern (TLS-001).
	s.public = &http.Server{
		Addr:              cfg.Server.Listen,
		Handler:           s.publicMux(),
		ReadHeaderTimeout: 10 * time.Second,
		// LIM-001: bound the request header block. The configured value was
		// declared and never read, so the only ceiling was net/http's own
		// 1MB default -- a 32KB header passed with maxHeaderBytes set to
		// 4096. It belongs on the Server rather than in a handler because the
		// point of the limit is to stop reading, not to answer after having
		// read; net/http answers 431, which is the code the ERR table names.
		MaxHeaderBytes: headerLimit(cfg.Limits.MaxHeaderBytes),
	}
	// Admin listener: health + metrics only. Public traffic MUST NOT route here
	// (OBS-003).
	s.admin = &http.Server{
		Addr:              cfg.Server.AdminListen,
		Handler:           s.adminMux(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	// Debug listener: runtime profiles only, on a listener of its own so the
	// admin listener keeps carrying health and metrics only (OBS-008, CN-004).
	if cfg.Server.DebugListen != "" {
		s.debug = &http.Server{
			Addr:              cfg.Server.DebugListen,
			Handler:           debugMux(),
			ReadHeaderTimeout: 10 * time.Second,
		}
	}
	return s, nil
}

// headerLimit converts the configured header ceiling to what http.Server
// wants. Zero means "unset", and net/http reads zero as "use the 1MB default"
// -- which is the behaviour a deployment that set nothing already has, so
// zero is passed through rather than turned into an accidental hard cap.
func headerLimit(v config.ByteSize) int {
	if v == 0 {
		return 0
	}
	const maxInt = int(^uint(0) >> 1)
	if uint64(v) > uint64(maxInt) {
		return maxInt
	}
	return int(v)
}

// SetControlChannel wires the Control Channel handler with the given options.
// When called, /connect is served on the public listener and pings/reconnect
// supervision (WS-003/WS-004/CLI-001) is active. When not called, S2 routing
// still works without a configured Control Channel (testing seam).
func (s *Server) SetControlChannel(opts ControlChannelOptions) {
	if opts.Logger == nil {
		opts.Logger = s.logger
	}
	if opts.TunnelRegistry == nil {
		opts.TunnelRegistry = s.tunnels
	}
	s.controlOpts = &opts
	s.public.Handler = s.publicMux()
}

// SetDataPlane installs the S2 routing + forwarding plane. When set, the
// public listener resolves the effective authority and serves tunneled hosts
// via the tunnel's wire.Mux (S2 data plane). When not set, S1 behaviour applies
// (/connect + 404 catch-all) so the server still starts for development.
func (s *Server) SetDataPlane(dp *routing.DataPlane) {
	s.dataPlane = dp
	s.public.Handler = s.publicMux()
}

// SetAuthHandler installs the authentication endpoints. It owns the whole
// /v1/auth/ prefix: discovery (CD-004) and the device-key login of
// AUTH-010..AUTH-016. Routing only part of the prefix to it once left a
// registered handler that nothing could reach.
func (s *Server) SetAuthHandler(handler http.Handler) {
	s.authHandler = handler
	s.public.Handler = s.publicMux()
}

// SetConsoleAPI installs the v0.2 management API. It owns the whole
// /v1/console/ prefix and, like the auth handler, is served ONLY on the
// Control Host (CN-003): the routing layer guarantees a tunnel domain never
// reaches that branch, so a tunnelled request cannot reach user administration
// even with a valid token.
func (s *Server) SetConsoleAPI(handler http.Handler) {
	s.consoleAPI = handler
	s.public.Handler = s.publicMux()
}

// SetRemote installs Qalum Remote's challenge and channel endpoints. It owns
// the whole /v1/remote/ prefix and, like the authentication endpoints, is
// served ONLY on the Control Host: on a tunnel domain those paths belong to the
// tunnelled application (RM-020).
func (s *Server) SetRemote(handler http.Handler) {
	s.remote = handler
	s.public.Handler = s.publicMux()
}

// RegisterOnShutdown runs f when the public listener starts to shut down. It
// is for a response held open on purpose -- the console's event stream --
// which Shutdown would otherwise wait on until the drain window ran out.
func (s *Server) RegisterOnShutdown(f func()) {
	s.public.RegisterOnShutdown(f)
}

// SetConsolePage installs the embedded console frontend. It owns /console/ and
// is served ONLY on the Control Host, for the same reason the API is (CN-003):
// a page served from a tunnel domain would be a management console on a
// hostname its own user chose.
func (s *Server) SetConsolePage(handler http.Handler) {
	s.consolePage = handler
	s.public.Handler = s.publicMux()
}

// SetTrustResolver installs the S3 trusted-proxy resolver for HM-001
// trusted-hop branch (forwarded host from trusted peers). When not set, the
// server uses the Host header directly (S2 behaviour).
func (s *Server) SetTrustResolver(r *trust.Resolver) {
	s.trustResolver = r
	s.public.Handler = s.publicMux()
}

// SetMetrics installs the S4 metrics registry and mounts /metrics on the
// admin listener (OBS-002).
func (s *Server) SetMetrics(m *metrics.Metrics) {
	s.metrics = m
	s.admin.Handler = s.adminMux()
}

// Drain implements SC-005 graceful drain: sets not-ready, stops accepting new
// Control Channels, allows in-flight requests the drain period, then closes.
// Callers should call this from a signal handler and then Close() after the
// drain period elapses.
func (s *Server) Drain(drainTimeout time.Duration) {
	s.logger.Info("graceful drain starting", "timeout", drainTimeout)
	globalHealth.Set(false) // /readyz → 503
	s.draining.Store(true)  // in-flight requests get 503 draining

	// Stop accepting new connections by closing the listeners.
	if s.public != nil {
		_ = s.public.Close()
	}
	if s.admin != nil {
		_ = s.admin.Close()
	}
	if s.debug != nil {
		_ = s.debug.Close()
	}
	s.logger.Info("graceful drain complete")
}

// authPathPrefix is the path space the authentication handler owns. Served
// ONLY on the Control Host (ID-070): the routing layer guarantees a tunnel
// domain never reaches that branch.
const authPathPrefix = "/v1/auth/"

// consolePathPrefix is the path space the v0.2 management API owns. Served
// ONLY on the Control Host (CN-003), exactly as authPathPrefix is.
const consolePathPrefix = "/v1/console/"

// consolePagePrefix is where the console page lives.
const consolePagePrefix = "/console/"

// isConsolePagePath matches the page space, including the bare /console so the
// link an operator types without a trailing slash reaches the app rather than
// the 404 catch-all.
func isConsolePagePath(p string) bool {
	return p == "/console" || strings.HasPrefix(p, consolePagePrefix)
}

// writeNotFound is the shared 404 response body.
func writeNotFound(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"error":"not_found","code":404}` + "\n"))
}

// publicMux is the data-plane entry. It mounts /connect (S1) and a 404
// catch-all (HM-007 groundwork). S2 adds routing and app forwarding.
func (s *Server) publicMux() http.Handler {
	mux := http.NewServeMux()
	if s.controlOpts != nil {
		mux.Handle("/connect", newControlChannelHandler(*s.controlOpts))
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// OBS-004: propagate a traceparent from a trusted peer, so the tunnel
		// is a hop in the caller's trace rather than a gap in it. An untrusted
		// peer's traceparent is ignored -- it would otherwise let anyone
		// choose the id the operator's logs are keyed by.
		ctx := logging.WithCorrelation(r.Context(), s.correlationID(r))
		r = r.WithContext(ctx)
		w.Header().Set("X-Qalum-Request-Id", logging.CorrelationFrom(ctx))

		// ERR-001, "Server shutting down, draining": 503 with Retry-After and
		// Connection: close, so an in-flight caller gets a documented status
		// instead of a connection reset.
		if s.draining.Load() {
			srverrors.WriteDraining(w, r)
			return
		}

		// S2/S3: route by effective authority (HM-001..HM-008). The trusted-hop
		// branch of HM-001 (S3): when a trusted proxy is configured and the
		// transport peer is a trusted hop, the forwarded host takes precedence
		// over the observed Host header.
		effectiveHost := r.Host
		if s.trustResolver != nil {
			fwd := s.trustResolver.Resolve(r)
			if fwd.Host != "" {
				effectiveHost = fwd.Host
			}
		}

		// OBS-005: per-request logging including trust determination.
		start := time.Now()
		// Wrap the ResponseWriter to capture status + body size.
		lrw := &loggingResponseWriter{ResponseWriter: w, status: 200}
		// What the authority resolved to (OBS-005). handlePublicRequest
		// fills it in before it hands the request on, so a request that
		// ends in the abort below is logged with its route too.
		var dest publicRoute
		// Deferred, because a tunnelled response that breaks off after its
		// headers ends with panic(http.ErrAbortHandler) (ERR-006), and a line
		// written after the handler returns never appeared for it -- the one
		// request an operator most needs to find. The panic is handed on to
		// net/http, which is what actually breaks the connection.
		defer func() {
			aborted := recover()

			// Log the access entry (OBS-005).
			// Determine trust + client IP.
			clientIP, trusted := r.RemoteAddr, false
			if s.trustResolver != nil {
				fwd := s.trustResolver.Resolve(r)
				clientIP, trusted = fwd.ClientIP, fwd.ClientIPTrusted
			}
			attrs := []slog.Attr{
				slog.String("request_id", logging.CorrelationFrom(ctx)),
				slog.String("authority", effectiveHost),
				slog.String("route", dest.route),
				slog.String("tunnel", dest.tunnel),
				slog.String("client_ip", clientIP),
				slog.Bool("client_ip_trusted", trusted),
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", lrw.status),
				slog.Int("bytes", lrw.bytes),
				slog.Duration("duration", time.Since(start)),
			}
			if aborted != nil {
				attrs = append(attrs, slog.Bool("aborted", true))
			}
			s.logger.LogAttrs(ctx, slog.LevelInfo, "http_request", attrs...)
			// Record in metrics (OBS-002).
			if s.metrics != nil {
				s.metrics.RecordRequest(lrw.status, time.Since(start))
			}
			if aborted != nil {
				panic(aborted)
			}
		}()
		s.handlePublicRequest(lrw, r, ctx, effectiveHost, &dest)
	})
	return mux
}

// publicRoute is what a public request's authority resolved to, which OBS-005
// requires in the access log: route "control", "tunnel" with the tunnel's
// prefix, or "none".
type publicRoute struct {
	route, tunnel string
}

// handlePublicRequest dispatches the request through the data plane, control
// channel, or returns 404 (the routing + forward logic extracted from the
// catch-all for OBS-005 logging). It records the route in dest before handing
// the request on, because a tunnelled response that breaks off ends this call
// with a panic (ERR-006) and a return value would never reach the log.
func (s *Server) handlePublicRequest(w http.ResponseWriter, r *http.Request, ctx context.Context, effectiveHost string, dest *publicRoute) {
	dest.route = "none"
	if s.dataPlane != nil {
		m := s.dataPlane.Resolver.Resolve(effectiveHost)
		switch m.Kind {
		case routing.MatchControl:
			dest.route = "control"
			// I2: the /v1/auth/ endpoints, served ONLY on the Control Host
			// (ID-070: never reachable via a tunnel domain). The
			// routing layer guarantees tunnel domains never reach this branch.
			if s.authHandler != nil && strings.HasPrefix(r.URL.Path, authPathPrefix) {
				s.authHandler.ServeHTTP(w, r)
				return
			}
			// v0.2 management API (CN-003). Same branch as the auth handler
			// for the same reason: this is the Control Host, and only the
			// Control Host.
			if s.consoleAPI != nil && strings.HasPrefix(r.URL.Path, consolePathPrefix) {
				s.consoleAPI.ServeHTTP(w, r)
				return
			}
			// RM-020: a paired device's Remote channel, on the Control Host
			// for the reason the two branches above are.
			if s.remote != nil && strings.HasPrefix(r.URL.Path, remotePathPrefix) {
				s.remote.ServeHTTP(w, r)
				return
			}
			if s.consolePage != nil && isConsolePagePath(r.URL.Path) {
				s.consolePage.ServeHTTP(w, r)
				return
			}
			// The bare root is where an operator lands when they type the
			// Control Host into a browser. 302, not 301: this is a
			// convenience, not a move, and a cached permanent redirect would
			// outlive any change to where the page lives. Only a read is
			// redirected, so a stray POST is not silently re-aimed, and the
			// query is dropped on purpose.
			if r.URL.Path == "/" && s.consolePage != nil &&
				(r.Method == http.MethodGet || r.Method == http.MethodHead) {
				http.Redirect(w, r, consolePagePrefix, http.StatusFound)
				return
			}
			writeNotFound(w)
			return
		case routing.MatchTunnel:
			dest.route, dest.tunnel = "tunnel", m.Prefix
			s.dataPlane.ServeTunnel(m.Prefix).ServeHTTP(w, r)
			return
		}
	}
	writeNotFound(w)
}

// adminMux serves /healthz, /readyz, and /metrics on the separate admin
// listener (OBS-002, OBS-003).
func (s *Server) adminMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/readyz", s.handleReadyz)
	if s.metrics != nil {
		mux.Handle("/metrics", s.metrics.Handler())
	}
	return mux
}

// health is the liveness/readiness state. ready becomes false during startup
// before the listener accepts public traffic and during graceful shutdown
// (OBS-001).
type health struct {
	ready atomicBool
}

func (h *health) Set(v bool) { h.ready.Set(v) }
func (h *health) Get() bool  { return h.ready.Get() }

type atomicBool struct{ v int32 }

func (a *atomicBool) Set(v bool) {
	if v {
		a.v = 1
	} else {
		a.v = 0
	}
}
func (a *atomicBool) Get() bool { return a.v == 1 }

var globalHealth health

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !globalHealth.Get() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"status":"not_ready"}` + "\n"))
		return
	}
	_, _ = w.Write([]byte(`{"status":"ready"}` + "\n"))
}

// Run starts both listeners and blocks until ctx is done. It sets ready=true
// only after the public listener has begun accepting connections (OBS-001).
// TCP keepalive is enabled on the public listener (WS-005) so silently dropped
// Control Channel paths are bounded.
func (s *Server) Run(ctx context.Context) error {
	globalHealth.Set(false)

	lc := net.ListenConfig{
		KeepAlive: 30 * time.Second, // WS-005
	}
	pubLn, err := lc.Listen(ctx, "tcp", s.public.Addr)
	if err != nil {
		return fmt.Errorf("public listen %s: %w", s.public.Addr, err)
	}
	// TP-011..TP-013: behind an L4 balancer there is no request to put
	// X-Forwarded-For into, so the client address arrives on the byte stream
	// ahead of the first request.
	//
	// Per listener and never inferred (TP-012). The setting used to be
	// accepted and do nothing at all, so every connection through such a
	// balancer was attributed to the balancer -- worse than not offering it,
	// because an operator who set it believed their audit addresses were real.
	if s.cfg.Proxy.ProxyProtocol {
		pubLn = proxyproto.NewListener(pubLn)
		// Carry "the address came from the header" into the request, so the
		// trust decision can ask the right question about it.
		s.public.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
			if pc, ok := c.(*proxyproto.Conn); ok && pc.FromHeader() {
				return proxyproto.WithHeaderAddress(ctx)
			}
			return ctx
		}
		s.logger.Info("PROXY protocol enabled on the public listener",
			"note", "connections without a valid header are refused (TP-012)")
	}
	admLn, err := lc.Listen(ctx, "tcp", s.admin.Addr)
	if err != nil {
		_ = pubLn.Close()
		return fmt.Errorf("admin listen %s: %w", s.admin.Addr, err)
	}

	// OBS-008: the debug listener is a diagnostic aid. It is on by default, so
	// an address already taken on the host -- by another server on the same
	// machine, or by anything at all after an upgrade -- must not stop a server
	// that would otherwise run.
	var dbgLn net.Listener
	if s.debug != nil {
		dbgLn, err = lc.Listen(ctx, "tcp", s.debug.Addr)
		if err != nil {
			s.logger.Warn("debug listener not started; the server runs without it",
				"debug", s.debug.Addr, "error", err.Error(),
				"note", "set server.debugListen to a free address, or to \"\" to turn it off (OBS-008)")
			dbgLn = nil
		}
	}

	serving := 2
	errCh := make(chan error, 3)
	go func() { errCh <- s.public.Serve(pubLn) }()
	go func() { errCh <- s.admin.Serve(admLn) }()
	if dbgLn != nil {
		serving++
		go func() { errCh <- s.debug.Serve(dbgLn) }()
	}

	// Mark ready once the public listener is bound (it is, by construction
	// above). Per OBS-001 ready is false during startup before the listener
	// accepts traffic; we flip here because binding succeeded.
	globalHealth.Set(true)
	listening := []any{"public", s.public.Addr, "admin", s.admin.Addr}
	if dbgLn != nil {
		listening = append(listening, "debug", dbgLn.Addr().String())
	}
	s.logger.Info("server listening", listening...)

	<-ctx.Done()
	// SC-005: stop reporting ready and start refusing new work with the
	// documented draining response, then give what is already in flight the
	// configured window before the listeners close.
	globalHealth.Set(false)
	s.draining.Store(true)
	drain := s.cfg.Server.DrainTimeout
	if drain <= 0 {
		drain = config.DefaultDrainTimeout
	}
	s.logger.Info("shutting down", "ctx_err", ctx.Err(), "drain_timeout", drain)

	shutCtx, cancel := context.WithTimeout(context.Background(), drain)
	defer cancel()
	var shutErr error
	if err := s.public.Shutdown(shutCtx); err != nil {
		shutErr = errors.Join(shutErr, fmt.Errorf("public shutdown: %w", err))
	}
	if err := s.admin.Shutdown(shutCtx); err != nil {
		shutErr = errors.Join(shutErr, fmt.Errorf("admin shutdown: %w", err))
	}
	// Closed rather than shut down: a CPU profile or trace in progress may
	// run for as long as its caller asked, and it is not work the drain window
	// is for.
	if dbgLn != nil {
		_ = s.debug.Close()
	}
	// Drain any serve errors that returned from the closed listeners.
	for i := 0; i < serving; i++ {
		if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
			shutErr = errors.Join(shutErr, err)
		}
	}
	return shutErr
}

// helper to keep imports tidy; json is used by future structured errors.
var _ = json.Marshal

// loggingResponseWriter wraps http.ResponseWriter to capture status + bytes
// for OBS-005 per-request logging and OBS-002 metrics.
type loggingResponseWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (l *loggingResponseWriter) WriteHeader(status int) {
	l.status = status
	l.ResponseWriter.WriteHeader(status)
}

func (l *loggingResponseWriter) Write(b []byte) (int, error) {
	n, err := l.ResponseWriter.Write(b)
	l.bytes += n
	return n, err
}

// Unwrap exposes the wrapped writer to http.ResponseController, so the
// optional interfaces the real writer implements survive this wrapper.
//
// Without it the data plane's flush after each body chunk silently did
// nothing: net/http held small writes in its buffer until the handler
// returned, and a tunnelled event stream arrived in one batch at the end.
// The flush itself was correct -- it was this wrapper that hid the Flusher,
// which is why it looked right everywhere except in the running server.
func (l *loggingResponseWriter) Unwrap() http.ResponseWriter { return l.ResponseWriter }

// correlationID returns the id this request is logged and reported under
// (OBS-004). A traceparent from a trusted hop wins, so the request is
// traceable end to end; otherwise a fresh id is minted.
//
// The resolver decides what a trusted hop is. Asking IsTrustedHop of the peer
// here knew only the trustedProxies ranges, so behind a trustedHopCount proxy
// no traceparent was ever propagated.
func (s *Server) correlationID(r *http.Request) string {
	if s.trustResolver != nil && s.trustResolver.Resolve(r).FromTrustedHop {
		if traceID := logging.TraceIDFromTraceparent(r.Header.Get("traceparent")); traceID != "" {
			return traceID
		}
	}
	return logging.NewCorrelationID()
}
