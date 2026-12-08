// Package edge implements Qalum's pure-I/O network edge: public, admin, and
// debug listeners, PROXY protocol support, trusted-proxy authority resolution,
// wildcard tunnel reverse proxy (HTTP + WebSocket), Control Channel (/connect),
// and Remote Channel (/v1/remote/*).
package edge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"strings"
	"sync/atomic"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/logging"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/internal/server/metrics"
	exposurecontracts "github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
	"github.com/developers-homelab/qalum/internal/server/proxyproto"
	"github.com/developers-homelab/qalum/internal/server/trust"
)

const (
	authPathPrefix    = "/v1/auth/"
	consolePathPrefix = "/v1/console/"
	consolePagePrefix = "/console/"
)

// Server owns the public, admin, and optional debug HTTP listeners.
type Server struct {
	cfg    *config.Config
	logger *slog.Logger
	public *http.Server
	admin  *http.Server
	debug  *http.Server

	controlOpts    *ControlChannelOptions
	controlHandler http.Handler
	dataPlane      *DataPlane
	authHandler    http.Handler
	consoleAPI     http.Handler
	consolePage    http.Handler
	remoteHandler  http.Handler
	trustResolver  *trust.Resolver
	metrics        *metrics.Metrics
	draining       atomic.Bool
	ready          atomic.Bool
}

// New constructs a Server from cfg without binding listeners yet.
func New(cfg *config.Config, logger *slog.Logger) (*Server, error) {
	if cfg == nil {
		return nil, errors.New("edge: config is nil")
	}
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		cfg:    cfg,
		logger: logger,
	}
	s.public = &http.Server{
		Addr:              cfg.Server.Listen,
		Handler:           s.publicMux(),
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    headerLimit(cfg.Limits.MaxHeaderBytes),
	}
	s.admin = &http.Server{
		Addr:              cfg.Server.AdminListen,
		Handler:           s.adminMux(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if cfg.Server.DebugListen != "" {
		s.debug = &http.Server{
			Addr:              cfg.Server.DebugListen,
			Handler:           debugMux(),
			ReadHeaderTimeout: 10 * time.Second,
		}
	}
	return s, nil
}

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

// SetControlChannel installs the /connect WebSocket Control Channel handler.
func (s *Server) SetControlChannel(opts ControlChannelOptions) {
	if opts.Logger == nil {
		opts.Logger = s.logger
	}
	s.controlOpts = &opts
	s.controlHandler = newControlChannelHandler(opts)
	s.public.Handler = s.publicMux()
}

// SetDataPlane installs the wildcard tunnel forwarding plane.
func (s *Server) SetDataPlane(dp *DataPlane) {
	if dp != nil && dp.Logger == nil {
		dp.Logger = s.logger
	}
	s.dataPlane = dp
	s.public.Handler = s.publicMux()
}

// SetAuthHandler mounts /v1/auth/* strictly on the Control Host.
func (s *Server) SetAuthHandler(handler http.Handler) {
	s.authHandler = handler
	s.public.Handler = s.publicMux()
}

// SetConsoleAPI mounts /v1/console/* strictly on the Control Host (CN-003).
func (s *Server) SetConsoleAPI(handler http.Handler) {
	s.consoleAPI = handler
	s.public.Handler = s.publicMux()
}

// SetConsolePage mounts /console/* strictly on the Control Host (CN-003).
func (s *Server) SetConsolePage(handler http.Handler) {
	s.consolePage = handler
	s.public.Handler = s.publicMux()
}

// SetRemoteHandler mounts /v1/remote/* strictly on the Control Host (RM-020).
func (s *Server) SetRemoteHandler(handler http.Handler) {
	s.remoteHandler = handler
	s.public.Handler = s.publicMux()
}

// SetTrustResolver installs trusted-proxy resolution (TP-001..TP-016).
func (s *Server) SetTrustResolver(r *trust.Resolver) {
	s.trustResolver = r
	s.public.Handler = s.publicMux()
}

// SetMetrics mounts /metrics on the admin listener (OBS-002).
func (s *Server) SetMetrics(m *metrics.Metrics) {
	s.metrics = m
	s.admin.Handler = s.adminMux()
}

// RegisterOnShutdown registers a callback invoked when graceful shutdown begins.
func (s *Server) RegisterOnShutdown(f func()) {
	if s.public != nil && f != nil {
		s.public.RegisterOnShutdown(f)
	}
}

// PublicHandler returns the configured public HTTP handler (used by tests).
func (s *Server) PublicHandler() http.Handler {
	if s.public == nil {
		return nil
	}
	return s.public.Handler
}

// Drain stops reporting ready and immediately closes listeners (SC-005).
func (s *Server) Drain(drainTimeout time.Duration) {
	s.logger.Info("graceful drain starting", "timeout", drainTimeout)
	s.ready.Store(false)
	s.draining.Store(true)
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

func isConsolePagePath(p string) bool {
	return p == "/console" || strings.HasPrefix(p, consolePagePrefix)
}

func writeNotFound(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"error":"not_found","code":404}` + "\n"))
}

func (s *Server) publicMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		ctx := logging.WithCorrelation(r.Context(), s.correlationID(r))
		r = r.WithContext(ctx)
		w.Header().Set("X-Qalum-Request-Id", logging.CorrelationFrom(ctx))

		if s.draining.Load() {
			srverrors.WriteDraining(w, r)
			return
		}

		effectiveHost := r.Host
		if s.trustResolver != nil {
			fwd := s.trustResolver.Resolve(r)
			if fwd.Host != "" {
				effectiveHost = fwd.Host
			}
		}

		start := time.Now()
		lrw := &loggingResponseWriter{ResponseWriter: w, status: http.StatusOK}
		var dest publicRoute
		defer func() {
			aborted := recover()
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
			if s.metrics != nil {
				s.metrics.RecordRequest(lrw.status, time.Since(start))
			}
			if aborted != nil {
				panic(aborted)
			}
		}()

		s.handlePublicRequest(lrw, r, effectiveHost, &dest)
	})
	return mux
}

type publicRoute struct {
	route, tunnel string
}

func (s *Server) handlePublicRequest(w http.ResponseWriter, r *http.Request, effectiveHost string, dest *publicRoute) {
	dest.route = "none"
	if s.dataPlane == nil || s.dataPlane.Live == nil {
		writeNotFound(w)
		return
	}
	m := s.dataPlane.Live.ResolveHost(effectiveHost)
	switch m.Kind {
	case exposurecontracts.MatchControl:
		dest.route = "control"
		if s.controlHandler != nil && r.URL.Path == "/connect" {
			s.controlHandler.ServeHTTP(w, r)
			return
		}
		if s.authHandler != nil && strings.HasPrefix(r.URL.Path, authPathPrefix) {
			s.authHandler.ServeHTTP(w, r)
			return
		}
		if s.consoleAPI != nil && strings.HasPrefix(r.URL.Path, consolePathPrefix) {
			s.consoleAPI.ServeHTTP(w, r)
			return
		}
		if s.remoteHandler != nil && strings.HasPrefix(r.URL.Path, remotePathPrefix) {
			s.remoteHandler.ServeHTTP(w, r)
			return
		}
		if s.consolePage != nil && isConsolePagePath(r.URL.Path) {
			s.consolePage.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/" && s.consolePage != nil &&
			(r.Method == http.MethodGet || r.Method == http.MethodHead) {
			http.Redirect(w, r, consolePagePrefix, http.StatusFound)
			return
		}
		writeNotFound(w)
	case exposurecontracts.MatchTunnel:
		dest.route, dest.tunnel = "tunnel", m.Prefix
		s.dataPlane.ServeTunnel(m.Prefix).ServeHTTP(w, r)
	default:
		writeNotFound(w)
	}
}

func (s *Server) adminMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/readyz", s.handleReadyz)
	if s.metrics != nil {
		mux.Handle("/metrics", s.metrics.Handler())
	}
	return mux
}

func debugMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	// OBS-008: never expose process argv (which may contain --seed.password, --database.url, etc.).
	mux.HandleFunc("/debug/pprof/cmdline", http.NotFound)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return mux
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}

func (s *Server) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !s.ready.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"status":"not_ready"}` + "\n"))
		return
	}
	_, _ = w.Write([]byte(`{"status":"ready"}` + "\n"))
}

// Run binds the public, admin, and optional debug listeners, flips /readyz to
// ready once bound, and serves until ctx is cancelled, then drains gracefully.
func (s *Server) Run(ctx context.Context) error {
	s.ready.Store(false)

	lc := net.ListenConfig{KeepAlive: 30 * time.Second}
	pubLn, err := lc.Listen(ctx, "tcp", s.public.Addr)
	if err != nil {
		return fmt.Errorf("public listen %s: %w", s.public.Addr, err)
	}
	if s.cfg.Proxy.ProxyProtocol {
		pubLn = proxyproto.NewListener(pubLn)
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

	type serveResult struct {
		name string
		err  error
	}
	serving := 2
	errCh := make(chan serveResult, 3)
	go func() { errCh <- serveResult{name: "public", err: s.public.Serve(pubLn)} }()
	go func() { errCh <- serveResult{name: "admin", err: s.admin.Serve(admLn)} }()
	if dbgLn != nil {
		serving++
		go func() { errCh <- serveResult{name: "debug", err: s.debug.Serve(dbgLn)} }()
	}

	s.ready.Store(true)
	listening := []any{"public", s.public.Addr, "admin", s.admin.Addr}
	if dbgLn != nil {
		listening = append(listening, "debug", dbgLn.Addr().String())
	}
	s.logger.Info("server listening", listening...)

	drain := s.cfg.Server.DrainTimeout
	if drain <= 0 {
		drain = config.DefaultDrainTimeout
	}

	var shutErr error
	remaining := serving
	select {
	case <-ctx.Done():
		s.logger.Info("shutting down", "ctx_err", ctx.Err(), "drain_timeout", drain)
	case res := <-errCh:
		remaining--
		if res.err != nil && !errors.Is(res.err, http.ErrServerClosed) {
			shutErr = errors.Join(shutErr, fmt.Errorf("%s serve: %w", res.name, res.err))
			s.logger.Error("listener failed fatally; shutting down",
				"listener", res.name, "error", res.err, "drain_timeout", drain)
		} else {
			s.logger.Info("listener closed; shutting down",
				"listener", res.name, "drain_timeout", drain)
		}
	}

	s.ready.Store(false)
	s.draining.Store(true)

	shutCtx, cancel := context.WithTimeout(context.Background(), drain)
	defer cancel()
	if err := s.public.Shutdown(shutCtx); err != nil {
		shutErr = errors.Join(shutErr, fmt.Errorf("public shutdown: %w", err))
	}
	if err := s.admin.Shutdown(shutCtx); err != nil {
		shutErr = errors.Join(shutErr, fmt.Errorf("admin shutdown: %w", err))
	}
	if dbgLn != nil {
		_ = s.debug.Close()
	}
	for i := 0; i < remaining; i++ {
		res := <-errCh
		if res.err != nil && !errors.Is(res.err, http.ErrServerClosed) {
			shutErr = errors.Join(shutErr, fmt.Errorf("%s serve: %w", res.name, res.err))
		}
	}
	return shutErr
}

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

func (l *loggingResponseWriter) Unwrap() http.ResponseWriter { return l.ResponseWriter }

func (s *Server) correlationID(r *http.Request) string {
	if s.trustResolver != nil && s.trustResolver.Resolve(r).FromTrustedHop {
		if traceID := logging.TraceIDFromTraceparent(r.Header.Get("traceparent")); traceID != "" {
			return traceID
		}
	}
	return logging.NewCorrelationID()
}
