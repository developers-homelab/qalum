package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// server.go is the daemon's side of the API: the routes, the checks every
// request passes, and the handlers for tunnels and the daemon itself. The
// inspection routes are in inspect.go and the inspector page's in web.go,
// next to what they serve.

// route is one entry of the API. The table is the single list of what the
// daemon serves: the mux is built from it, and the contract test compares it
// with docs/api/qalum-daemon.yaml, so a route cannot exist in one and not
// the other.
type route struct {
	method  string
	pattern string
	handle  http.HandlerFunc
}

func (d *Daemon) routes() []route {
	return []route{
		{http.MethodGet, "/_ping", d.handlePing},
		{http.MethodGet, "/version", d.handleVersion},
		{http.MethodGet, "/info", d.handleInfo},
		{http.MethodGet, "/events", d.handleEvents},
		{http.MethodPost, "/shutdown", d.handleShutdown},

		{http.MethodGet, "/tunnels", d.handleListTunnels},
		{http.MethodPost, "/tunnels", d.handleCreateTunnel},
		{http.MethodDelete, "/tunnels", d.handleDeleteAllTunnels},
		{http.MethodGet, "/tunnels/{name}", d.handleGetTunnel},
		{http.MethodDelete, "/tunnels/{name}", d.handleDeleteTunnel},
		{http.MethodGet, "/tunnels/{name}/logs", d.handleLogs},

		{http.MethodPost, "/logins", d.handleLogin},
		{http.MethodPost, "/logins/{id}/answer", d.handleLoginAnswer},
		{http.MethodDelete, "/logins/{id}", d.handleLoginCancel},

		{http.MethodGet, "/servers", d.handleServers},
		{http.MethodPost, "/servers", d.handleAddServer},
		{http.MethodGet, "/servers/{name}", d.handleGetServer},
		{http.MethodPatch, "/servers/{name}", d.handleModifyServer},
		{http.MethodDelete, "/servers/{name}", d.handleRemoveServer},
		{http.MethodPut, "/current-server", d.handleUseServer},
		{http.MethodGet, "/credentials", d.handleCredentials},
		{http.MethodDelete, "/credentials/{server}", d.handleCredentialLogout},
		{http.MethodGet, "/connections", d.handleConnections},
		{http.MethodPost, "/connections", d.handleAddConnection},
		{http.MethodGet, "/connections/{name}", d.handleGetConnection},
		{http.MethodPut, "/connections/{name}", d.handleReplaceConnection},
		{http.MethodDelete, "/connections/{name}", d.handleRemoveConnection},
		{http.MethodPost, "/connections/{name}/connect", d.handleConnectConnection},
		{http.MethodPost, "/connections/{name}/rename", d.handleRenameConnection},
		{http.MethodGet, "/diagnostics", d.handleDiagnostics},
		{http.MethodGet, "/local-config", d.handleFindLocalConfig},
		{http.MethodPost, "/local-config", d.handleInitLocalConfig},

		{http.MethodGet, "/stacks", d.handleListStacks},
		{http.MethodPost, "/stacks", d.handleAddStack},
		{http.MethodGet, "/stacks/{stack}", d.handleGetStack},
		{http.MethodDelete, "/stacks/{stack}", d.handleRemoveStack},
		{http.MethodPost, "/stacks/{stack}/up", d.handleStackUp},
		{http.MethodPost, "/stacks/{stack}/down", d.handleStackDown},

		{http.MethodGet, "/tunnels/{name}/exchanges", d.handleListExchanges},
		{http.MethodDelete, "/tunnels/{name}/exchanges", d.handleClearExchanges},
		{http.MethodGet, "/tunnels/{name}/exchanges/{id}", d.handleGetExchange},
		{http.MethodPost, "/tunnels/{name}/exchanges/{id}/replay", d.handleReplay},
		{http.MethodPut, "/tunnels/{name}/recording", d.handleRecording},

		{http.MethodPost, "/inspector/sessions", d.handleInspectorSession},
		{http.MethodDelete, "/inspector/sessions", d.handleRevokeInspectorSessions},

		{http.MethodGet, "/remote", d.handleRemoteList},
		{http.MethodPut, "/remote/{server}", d.handleRemoteSet},
		{http.MethodPost, "/remote/{server}/pairings", d.handleRemotePair},
		{http.MethodGet, "/remote/{server}/connections", d.handleRemoteConnections},
		{http.MethodPut, "/remote/{server}/connections/{name}", d.handleRemoteConnectionSet},
	}
}

// handler is everything a request passes through: activity for the idle
// countdown, the Host and Origin checks, the version prefix, then the route.
//
// Methods are dispatched here rather than by ServeMux method patterns so that
// a wrong method gets the same JSON error body as everything else, not the
// mux's plain-text 405.
func (d *Daemon) handler() http.Handler {
	mux := http.NewServeMux()
	byPattern := map[string]map[string]http.HandlerFunc{}
	var order []string
	for _, rt := range d.routes() {
		m, ok := byPattern[rt.pattern]
		if !ok {
			m = map[string]http.HandlerFunc{}
			byPattern[rt.pattern] = m
			order = append(order, rt.pattern)
		}
		m[rt.method] = rt.handle
	}
	for _, p := range order {
		methods := byPattern[p]
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			h, ok := methods[r.Method]
			if !ok && r.Method == http.MethodHead {
				h, ok = methods[http.MethodGet]
			}
			if !ok {
				allow := make([]string, 0, len(methods))
				for m := range methods {
					allow = append(allow, m)
				}
				sort.Strings(allow)
				w.Header().Set("Allow", strings.Join(allow, ", "))
				writeError(w, &APIError{StatusCode: http.StatusMethodNotAllowed,
					Message: fmt.Sprintf("%s is not allowed on %s", r.Method, r.URL.Path),
					Code:    ErrorNotFound, ExitCode: exitcode.UsageConfigError})
				return
			}
			h(w, r)
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, &APIError{StatusCode: http.StatusNotFound,
			Message: "no such endpoint: " + r.URL.Path,
			Code:    ErrorNotFound, ExitCode: exitcode.UsageConfigError})
	})
	return d.activity(checkOrigin(versioned(mux)))
}

// activity keeps the CD-013 countdown honest: any request is activity, so one
// arriving during the countdown postpones the shutdown rather than letting it
// fire mid-answer, and the countdown restarts from the end of the answer.
func (d *Daemon) activity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.armIdle()
		defer d.armIdle()
		next.ServeHTTP(w, r)
	})
}

// checkOrigin refuses a request that does not name APIHost, or that carries an
// Origin or Referer. A browser cannot reach a pipe or a socket, so neither
// should happen; both are defence in depth against a socket forwarded
// somewhere a web page can reach it -- the same checks Tailscale's LocalAPI
// makes.
func checkOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host != APIHost {
			writeError(w, &APIError{StatusCode: http.StatusForbidden,
				Message: fmt.Sprintf("refused: requests to the qalum daemon must name Host %q", APIHost),
				Code:    ErrorForbidden, ExitCode: exitcode.UsageConfigError})
			return
		}
		if r.Header.Get("Origin") != "" || r.Header.Get("Referer") != "" {
			writeError(w, &APIError{StatusCode: http.StatusForbidden,
				Message: "refused: the qalum daemon does not serve requests from web pages",
				Code:    ErrorForbidden, ExitCode: exitcode.UsageConfigError})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// versioned strips a /vMAJOR.MINOR prefix and refuses a version outside what
// this daemon speaks. A path without one is served as the current version,
// as Docker does: handy with curl, and never what a client should rely on.
func versioned(next http.Handler) http.Handler {
	min, max := mustAPIVersion(MinAPIVersion), mustAPIVersion(APIVersion)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/v") {
			seg, rest, _ := strings.Cut(p[2:], "/")
			if v, ok := parseAPIVersion(seg); ok {
				if v.less(min) || max.less(v) {
					writeError(w, &APIError{StatusCode: http.StatusBadRequest,
						Message: fmt.Sprintf("this daemon speaks API v%s to v%s, and the request asked for v%s; "+
							"run 'qalum daemon restart' to replace it with the daemon of the qalum you are running",
							min, max, v),
						Code: ErrorAPIVersion, ExitCode: exitcode.Unspecified})
					return
				}
				prefix := "/v" + seg
				r.URL.Path = "/" + rest
				if r.URL.RawPath != "" {
					r.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, prefix)
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// --- writing ------------------------------------------------------------------

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func writeError(w http.ResponseWriter, e *APIError) {
	status := e.StatusCode
	if status == 0 {
		status = http.StatusInternalServerError
	}
	respond(w, status, e)
}

// stream writes chunked NDJSON, flushing each line so a client sees it as it
// happens rather than when a buffer fills.
type stream struct {
	enc *json.Encoder
	rc  *http.ResponseController
}

func startStream(w http.ResponseWriter, status int) *stream {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(status)
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	return &stream{enc: json.NewEncoder(w), rc: rc}
}

func (s *stream) send(v any) error {
	if err := s.enc.Encode(v); err != nil {
		return err
	}
	return s.rc.Flush()
}

// readBody decodes an optional JSON body. Unknown fields are accepted: adding
// a field does not change the API version, so a newer client may send one an
// older daemon of the same version has never heard of.
func readBody(r *http.Request, v any) *APIError {
	dec := json.NewDecoder(io.LimitReader(r.Body, 8<<20))
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return badRequest("the request body is not valid JSON: " + err.Error())
	}
	return nil
}

func badRequest(msg string) *APIError {
	return &APIError{StatusCode: http.StatusBadRequest, Message: msg,
		Code: ErrorBadRequest, ExitCode: exitcode.UsageConfigError}
}

func boolParam(r *http.Request, name string) (bool, *APIError) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, badRequest(fmt.Sprintf("%s must be true or false, not %q", name, v))
	}
	return b, nil
}

func noSuchTunnel(msg string) *APIError {
	return &APIError{StatusCode: http.StatusNotFound, Message: msg,
		Code: ErrorNoSuchTunnel, ExitCode: exitcode.UsageConfigError}
}

// --- the daemon ----------------------------------------------------------------

func (d *Daemon) handlePing(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set(HeaderAPIVersion, APIVersion)
	w.Header().Set(HeaderMinAPIVersion, MinAPIVersion)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "OK")
}

func (d *Daemon) handleVersion(w http.ResponseWriter, _ *http.Request) {
	respond(w, http.StatusOK, VersionInfo{
		APIVersion: APIVersion, MinAPIVersion: MinAPIVersion,
		Version: Version, OS: runtime.GOOS, Arch: runtime.GOARCH,
	})
}

func (d *Daemon) handleInfo(w http.ResponseWriter, _ *http.Request) {
	respond(w, http.StatusOK, d.status())
}

func (d *Daemon) status() Status {
	home, _ := ConfigHomePath()
	st := Status{
		Pid:         os.Getpid(),
		Socket:      d.socketPath,
		ConfigHome:  home,
		Tunnels:     len(d.snapshot()),
		IdleInMs:    -1,
		IdlePaused:  d.idlePausedBy(),
		Subscribers: d.events.count(),
		Version:     Version,
		Since:       d.started.UTC().Format(time.RFC3339),
	}
	if rem := d.IdleCountdown(); rem >= 0 {
		st.IdleInMs = int(rem / time.Millisecond)
	}
	// Personal settings, from the user config only (CD-091). One that cannot
	// be read leaves them out: the status is still worth answering.
	if user, err := config.Load(); err == nil {
		st.Language = user.Language
		if user.Interactive != nil {
			st.Interactive = strconv.FormatBool(*user.Interactive)
		}
	}
	return st
}

// handleShutdown closes every tunnel and ends the process. The answer goes out
// first, because a client that gets a closed connection instead cannot tell a
// stop from a daemon that crashed while it asked.
func (d *Daemon) handleShutdown(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
	go func() {
		time.Sleep(50 * time.Millisecond)
		d.Stop()
	}()
}

// --- tunnels ---------------------------------------------------------------------

func (d *Daemon) handleListTunnels(w http.ResponseWriter, _ *http.Request) {
	respond(w, http.StatusOK, d.snapshot())
}

func (d *Daemon) handleGetTunnel(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	d.mu.Lock()
	t, ok := d.tunnels[name]
	d.mu.Unlock()
	if !ok {
		writeError(w, noSuchTunnel(fmt.Sprintf("no tunnel named %q", name)))
		return
	}
	respond(w, http.StatusOK, t.info())
}

// handleCreateTunnel starts a tunnel and answers once it has reached its first
// outcome (§5.1). The tunnel belongs to the daemon from then on: a detached
// one outlives every client, and an attached one lives exactly as long as this
// request does.
func (d *Daemon) handleCreateTunnel(w http.ResponseWriter, r *http.Request) {
	var spec TunnelSpec
	if e := readBody(r, &spec); e != nil {
		writeError(w, e)
		return
	}
	d.createTunnel(w, r, spec)
}

// register resolves a tunnel's credential and starts it, without waiting for
// it to come up. `POST /tunnels`, opening a saved connection by name, and the
// restart policies (CD-121) all start tunnels here.
func (d *Daemon) register(spec TunnelSpec) (*tunnel, *APIError) {
	if spec.Name == "" {
		return nil, badRequest("a tunnel needs a name")
	}
	if e := d.resolveCredential(&spec); e != nil {
		return nil, e
	}

	d.mu.Lock()
	if existing, ok := d.tunnels[spec.Name]; ok && existing.live() {
		d.mu.Unlock()
		// Q-1: the same connection connected twice is rejected. Allowing it
		// would need server-side support for several tunnels on one prefix,
		// and `ps` rows that can render duplicate names.
		return nil, &APIError{StatusCode: http.StatusConflict,
			Message:  fmt.Sprintf("%q is already connected; run qalum disconnect %s first", spec.Name, spec.Name),
			Code:     ErrorAlreadyRunning,
			ExitCode: exitcode.UsageConfigError, Tunnel: ptr(existing.info())}
	}
	t := newTunnel(spec)
	t.notify = d.tunnelChanged
	tctx, cancel := context.WithCancel(d.tunnelCtx)
	t.cancel = cancel
	d.tunnels[spec.Name] = t
	d.mu.Unlock()
	d.attachInspect(t)
	d.publishTunnel(EventCreated, t.info())
	// Opened again, so no longer stopped, and on this server now (CD-121).
	d.opened(spec)

	// No countdown while a tunnel is coming up (CD-013).
	d.armIdle()
	go t.supervise(tctx, d.dial)
	if spec.Auto != nil {
		go t.follow(tctx, d.local) // CD-098
	}
	return t, nil
}

// createTunnel is `POST /tunnels` once the body is read; opening a saved
// connection by name comes here too.
func (d *Daemon) createTunnel(w http.ResponseWriter, r *http.Request, spec TunnelSpec) {
	t, e := d.register(spec)
	if e != nil {
		writeError(w, e)
		return
	}
	spec = t.spec

	select {
	case <-t.settled:
	case <-d.stopped:
	case <-r.Context().Done():
		// The client left before there was anything to tell it. An attached
		// tunnel goes with it; a detached one is the daemon's now.
		if !spec.Detach {
			d.closeTunnel(spec.Name)
		}
		return
	}

	info := t.info()
	// An attached tunnel lives exactly as long as the request that opened
	// it, so the exchange is not over: the client stays on the line and the
	// daemon streams to it until one end goes away. `reconnecting` is
	// attached too -- the client is told, and its leaving is what closes the
	// tunnel. A tunnel that never came up has nothing to attach to.
	if !spec.Detach && (info.State == StateConnected || info.State == StateReconnecting) {
		d.streamAttached(w, r, t, info)
		return
	}
	if info.State != StateConnected {
		// `reconnecting` lands here too when detached, and deliberately: the
		// tunnel is registered and the daemon is retrying, but it is not
		// carrying traffic, so reporting success would be a lie to any script
		// that checked the exit code before sending a request.
		writeError(w, notConnected(info))
		return
	}
	respond(w, http.StatusCreated, info)
}

// notConnected is the refusal for a tunnel that settled on something other
// than connected.
func notConnected(info TunnelInfo) *APIError {
	code := info.ExitCode
	if code == 0 {
		code = exitcode.TunnelFailed
	}
	msg := info.Reason
	if msg == "" {
		msg = fmt.Sprintf("tunnel %q is %s", info.Name, info.State)
	}
	return &APIError{StatusCode: http.StatusBadGateway, Message: msg,
		Code: ErrorNotConnected, ExitCode: code, Tunnel: &info}
}

// streamAttached holds an attached tunnel open for as long as its client is
// there, and closes it when the client is not.
//
// Ctrl-C, a closed terminal window and `kill -9` all arrive here as the same
// event: the request's context ends because the connection did. Treating them
// as one rule is the point -- three separate teardown paths would differ in
// some case nobody tested, and the difference would be a tunnel left serving
// with nobody watching it.
func (d *Daemon) streamAttached(w http.ResponseWriter, r *http.Request, t *tunnel, first TunnelInfo) {
	sub := t.subscribeNew()
	defer t.unsubscribe(sub)

	s := startStream(w, http.StatusOK)
	if err := s.send(ConnectMessage{Tunnel: &first}); err != nil {
		d.closeTunnel(t.spec.Name)
		return
	}
	for {
		select {
		case <-r.Context().Done():
			// The user left an attached connect: stopped on purpose.
			d.closeTunnel(t.spec.Name)
			d.markStopped(t.spec.Name, StoppedByUser)
			return
		case <-t.done:
			if d.stopping.Load() {
				// The daemon is stopping and cancelled the tunnel first;
				// that is a shutdown, not the tunnel failing.
				_ = s.send(ConnectMessage{End: &ConnectEnd{Shutdown: true}})
				return
			}
			// The tunnel ended on its own -- a terminal failure. Tell the
			// client why rather than dropping it.
			info := t.info()
			_ = s.send(ConnectMessage{End: &ConnectEnd{Tunnel: &info, Error: info.Reason, ExitCode: info.ExitCode}})
			d.closeTunnel(t.spec.Name)
			return
		case <-d.stopped:
			_ = s.send(ConnectMessage{End: &ConnectEnd{Shutdown: true}})
			return
		case l := <-sub:
			line := l
			if err := s.send(ConnectMessage{Log: &line}); err != nil {
				d.closeTunnel(t.spec.Name)
				return
			}
		}
	}
}

func (d *Daemon) handleDeleteTunnel(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	info, ok := d.closeTunnel(name)
	if !ok {
		// Reporting success for a name with no tunnel behind it would be
		// indistinguishable from having closed one.
		writeError(w, noSuchTunnel(fmt.Sprintf("no running tunnel named %q", name)))
		return
	}
	d.markStopped(name, StoppedByUser)
	respond(w, http.StatusOK, info)
}

func (d *Daemon) handleDeleteAllTunnels(w http.ResponseWriter, _ *http.Request) {
	d.mu.Lock()
	names := make([]string, 0, len(d.tunnels))
	for name := range d.tunnels {
		names = append(names, name)
	}
	d.mu.Unlock()

	closed := make([]TunnelInfo, 0, len(names))
	for _, n := range names {
		if info, ok := d.closeTunnel(n); ok {
			closed = append(closed, info)
			d.markStopped(n, StoppedByUser)
		}
	}
	sort.Slice(closed, func(i, j int) bool { return closed[i].Name < closed[j].Name })
	respond(w, http.StatusOK, closed)
}

// handleLogs replays a tunnel's retained lines and, with follow=true, streams
// new ones until the client hangs up.
func (d *Daemon) handleLogs(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	follow, e := boolParam(r, "follow")
	if e != nil {
		writeError(w, e)
		return
	}
	d.mu.Lock()
	t, ok := d.tunnels[name]
	d.mu.Unlock()
	if !ok {
		writeError(w, noSuchTunnel(fmt.Sprintf("no tunnel named %q", name)))
		return
	}

	if !follow {
		s := startStream(w, http.StatusOK)
		for _, l := range t.history() {
			if err := s.send(l); err != nil {
				return
			}
		}
		return
	}

	// One lock covers both the snapshot and the subscription, so no line falls
	// into the gap between them and none arrives twice.
	history, sub := t.historyAndSubscribe()
	defer t.unsubscribe(sub)
	s := startStream(w, http.StatusOK)
	for _, l := range history {
		if err := s.send(l); err != nil {
			return
		}
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-d.stopped:
			return
		case l := <-sub:
			if err := s.send(l); err != nil {
				return
			}
		}
	}
}
