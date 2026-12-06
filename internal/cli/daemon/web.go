package daemon

import (
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/inspect"
)

// web.go is the inspector page (CD-107, CD-108): a page on this machine's
// loopback address that shows what `qalum inspect` shows, and replays.
//
// What it serves includes every recorded header in full, Authorization and
// Cookie among them, so it is guarded like a credential store:
//
//   - It listens on 127.0.0.1 only.
//   - A request whose Host is not this page's own address is refused, which
//     is what defeats DNS rebinding: a hostile page that points its own name
//     at 127.0.0.1 still sends its own name as Host.
//   - Nothing is served without a session. A session starts from a one-time
//     link only `qalum inspect --web` can get from the daemon (over the
//     owner-only IPC socket, CD-012); the link works once, for a minute, and
//     is traded for an HttpOnly, SameSite=Strict cookie. A session ends after
//     eight idle hours, when the daemon stops, or on `inspect --web --revoke`.
//   - A request that changes anything must be a POST carrying a custom header
//     (which a cross-site form cannot send) from this page's own origin.
//
// Cookies are not separated by port, so the cookie is named after the port:
// two daemons on one machine (two config homes) would otherwise sign each
// other out.

// DefaultInspectPort is where the page listens unless told otherwise: 4653
// spells HOLE on a phone keypad, and IANA lists 4647-4657 as unassigned.
const DefaultInspectPort = 4653

const (
	loginTTL    = 60 * time.Second
	sessionIdle = 8 * time.Hour
	// csrfHeader must be on every request that changes something.
	csrfHeader = "X-Qalum-Inspector"
)

//go:embed webassets
var webAssets embed.FS

type webServer struct {
	d    *Daemon
	port int
	ln   net.Listener
	srv  *http.Server

	mu       sync.Mutex
	codes    map[string]time.Time // one-time sign-in codes and when they expire
	sessions map[string]time.Time // session ids and when they were last used
	lang     string
}

func randomToken() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on a working system
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// handleInspectorSession starts the page if it is not running, and issues a
// sign-in link to it (CD-107).
func (d *Daemon) handleInspectorSession(w http.ResponseWriter, r *http.Request) {
	var req InspectorSessionRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	d.mu.Lock()
	ws := d.web
	d.mu.Unlock()

	started := false
	if ws == nil {
		port := req.Port
		if port == 0 {
			port = DefaultInspectPort
		}
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			writeError(w, &APIError{StatusCode: http.StatusConflict,
				Message:  fmt.Sprintf("port %d is in use: %v", port, err),
				Code:     ErrorPortInUse,
				ExitCode: exitcode.Unspecified,
				Web:      &WebInfo{Port: port, FreePort: freePortNear(port)}})
			return
		}
		ws = newWebServer(d, ln)
		d.mu.Lock()
		if d.web != nil {
			// Another request started it in the meantime; use that one.
			d.mu.Unlock()
			_ = ln.Close()
			ws = d.web
		} else {
			d.web = ws
			d.mu.Unlock()
			started = true
			go func() { _ = ws.srv.Serve(ln) }()
		}
	}
	if req.Lang != "" {
		ws.mu.Lock()
		ws.lang = req.Lang
		ws.mu.Unlock()
	}
	code := ws.issueCode()
	respond(w, http.StatusOK, WebInfo{
		Port: ws.port, URL: ws.baseURL(),
		Login:           ws.baseURL() + "login?c=" + code,
		LoginTTLSeconds: int(loginTTL / time.Second),
		Started:         started,
	})
}

// handleRevokeInspectorSessions ends every signed-in session of the page.
func (d *Daemon) handleRevokeInspectorSessions(w http.ResponseWriter, _ *http.Request) {
	d.mu.Lock()
	ws := d.web
	d.mu.Unlock()
	info := WebInfo{}
	if ws != nil {
		info.Revoked = ws.revoke()
		info.Port, info.URL = ws.port, ws.baseURL()
	}
	respond(w, http.StatusOK, info)
}

// freePortNear finds a free port just above port, or 0.
func freePortNear(port int) int {
	for p := port + 1; p <= port+50 && p < 65536; p++ {
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err == nil {
			_ = ln.Close()
			return p
		}
	}
	return 0
}

func newWebServer(d *Daemon, ln net.Listener) *webServer {
	w := &webServer{d: d, ln: ln, port: ln.Addr().(*net.TCPAddr).Port,
		codes: map[string]time.Time{}, sessions: map[string]time.Time{}}
	mux := http.NewServeMux()
	assets, _ := fs.Sub(webAssets, "webassets")
	static := http.FileServerFS(assets)
	mux.HandleFunc("GET /login", w.handleLogin)
	// The signed-out page's own style, which it needs before there is a
	// session to ask for anything else with.
	mux.Handle("GET /assets/signin.css", http.StripPrefix("/assets/", static))
	mux.Handle("GET /assets/", w.signedIn(http.StripPrefix("/assets/", static)))
	mux.Handle("GET /{$}", w.signedIn(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(rw, r, assets, "index.html")
	})))
	mux.Handle("GET /api/meta", w.signedIn(http.HandlerFunc(w.handleMeta)))
	mux.Handle("GET /api/tunnels", w.signedIn(http.HandlerFunc(w.handleTunnels)))
	mux.Handle("GET /api/tunnels/{name}/exchanges", w.signedIn(http.HandlerFunc(w.handleList)))
	mux.Handle("GET /api/tunnels/{name}/exchanges/{id}", w.signedIn(http.HandlerFunc(w.handleGet)))
	mux.Handle("GET /api/tunnels/{name}/events", w.signedIn(http.HandlerFunc(w.handleEvents)))
	mux.Handle("GET /api/tunnels/{name}/export", w.signedIn(http.HandlerFunc(w.handleExport)))
	mux.Handle("POST /api/tunnels/{name}/clear", w.signedIn(w.changing(http.HandlerFunc(w.handleClear))))
	mux.Handle("POST /api/tunnels/{name}/exchanges/{id}/replay",
		w.signedIn(w.changing(http.HandlerFunc(w.handleReplay))))
	w.srv = &http.Server{Handler: w.guard(mux), ReadHeaderTimeout: 10 * time.Second}
	return w
}

func (w *webServer) baseURL() string { return fmt.Sprintf("http://127.0.0.1:%d/", w.port) }

func (w *webServer) cookieName() string { return "qalum_" + strconv.Itoa(w.port) }

func (w *webServer) close() {
	if w != nil {
		_ = w.srv.Close()
	}
}

func (w *webServer) issueCode() string {
	code := randomToken()
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	for c, exp := range w.codes {
		if now.After(exp) {
			delete(w.codes, c)
		}
	}
	w.codes[code] = now.Add(loginTTL)
	return code
}

func (w *webServer) revoke() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(w.sessions)
	w.sessions = map[string]time.Time{}
	w.codes = map[string]time.Time{}
	return n
}

// ownHost reports whether host is this page's own address.
func (w *webServer) ownHost(host string) bool {
	p := strconv.Itoa(w.port)
	return host == "127.0.0.1:"+p || host == "localhost:"+p
}

// guard refuses anything addressed to another host, and sets the headers
// every response carries.
func (w *webServer) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		h := rw.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		if !w.ownHost(r.Host) {
			http.Error(rw, "qalum inspector: wrong host", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(rw, r)
	})
}

// changing lets through only a request this page itself made: the custom
// header a cross-site form cannot set, and an Origin that is ours if the
// browser sent one.
func (w *webServer) changing(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get(csrfHeader) != "1" {
			writeAPIError(rw, http.StatusForbidden, "csrf", "missing "+csrfHeader)
			return
		}
		if o := r.Header.Get("Origin"); o != "" {
			p := strconv.Itoa(w.port)
			if o != "http://127.0.0.1:"+p && o != "http://localhost:"+p {
				writeAPIError(rw, http.StatusForbidden, "csrf", "cross-origin request refused")
				return
			}
		}
		next.ServeHTTP(rw, r)
	})
}

// signedIn lets through a request with a live session.
func (w *webServer) signedIn(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if w.session(r) {
			next.ServeHTTP(rw, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeAPIError(rw, http.StatusUnauthorized, "signed_out", "run qalum inspect --web to sign in")
			return
		}
		w.signedOutPage(rw, http.StatusUnauthorized)
	})
}

func (w *webServer) session(r *http.Request) bool {
	c, err := r.Cookie(w.cookieName())
	if err != nil || c.Value == "" {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, last := range w.sessions {
		if subtle.ConstantTimeCompare([]byte(id), []byte(c.Value)) != 1 {
			continue
		}
		if time.Since(last) > sessionIdle {
			delete(w.sessions, id)
			return false
		}
		w.sessions[id] = time.Now()
		return true
	}
	return false
}

func (w *webServer) handleLogin(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("c")
	w.mu.Lock()
	exp, ok := w.codes[code]
	if ok {
		delete(w.codes, code) // once, whatever happens next
	}
	valid := ok && code != "" && time.Now().Before(exp)
	var sid string
	if valid {
		sid = randomToken()
		w.sessions[sid] = time.Now()
	}
	w.mu.Unlock()
	if !valid {
		w.signedOutPage(rw, http.StatusForbidden)
		return
	}
	http.SetCookie(rw, &http.Cookie{
		Name: w.cookieName(), Value: sid, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(rw, r, "/", http.StatusSeeOther)
}

// signedOutPage tells a browser without a session how to get one, in the
// page's language.
func (w *webServer) signedOutPage(rw http.ResponseWriter, status int) {
	w.mu.Lock()
	lang := w.lang
	w.mu.Unlock()
	title, body := "Sign in to the qalum inspector",
		"This link has expired or was already used. Run <code>qalum inspect --web</code> for a new one."
	switch {
	case strings.HasPrefix(lang, "zh"):
		title, body = "登入 qalum 請求檢視",
			"這個連結已過期或已使用過。請執行 <code>qalum inspect --web</code> 取得新的連結。"
	case strings.HasPrefix(lang, "ja"):
		title, body = "qalum インスペクターにサインイン",
			"このリンクは期限切れか、すでに使用されています。<code>qalum inspect --web</code> を実行して新しいリンクを取得してください。"
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.WriteHeader(status)
	fmt.Fprintf(rw, `<!doctype html><html><head><meta charset="utf-8"><title>%s</title>`+
		`<link rel="stylesheet" href="/assets/signin.css"></head><body><main><h1>%s</h1><p>%s</p></main></body></html>`,
		title, title, body)
}

type apiError struct {
	Code  string `json:"code"`
	Error string `json:"error"`
}

func writeAPIError(rw http.ResponseWriter, status int, code, msg string) {
	writeJSON(rw, status, apiError{Code: code, Error: msg})
}

func writeJSON(rw http.ResponseWriter, status int, v any) {
	rw.Header().Set("Content-Type", "application/json; charset=utf-8")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(v)
}

func (w *webServer) handleMeta(rw http.ResponseWriter, _ *http.Request) {
	w.mu.Lock()
	lang := w.lang
	w.mu.Unlock()
	writeJSON(rw, http.StatusOK, map[string]any{"lang": lang, "version": Version, "port": w.port})
}

type webTunnel struct {
	Name    string        `json:"name"`
	Live    bool          `json:"live"`
	State   State         `json:"state,omitempty"`
	Public  string        `json:"public,omitempty"`
	Local   string        `json:"local,omitempty"`
	Inspect inspect.Stats `json:"inspect"`
}

func (w *webServer) handleTunnels(rw http.ResponseWriter, _ *http.Request) {
	rows := map[string]TunnelInfo{}
	for _, t := range w.d.snapshot() {
		rows[t.Name] = t
	}
	out := []webTunnel{}
	for _, name := range w.d.inspectNames() {
		st, ok := w.d.inspectStore(name)
		if !ok {
			continue
		}
		row := webTunnel{Name: name, Inspect: st.Stats()}
		if t, live := rows[name]; live {
			row.Live = t.State == StateConnected || t.State == StateReconnecting || t.State == StateConnecting
			row.State, row.Public = t.State, t.Public
			host := t.LocalHost
			if host == "" {
				host = "127.0.0.1"
			}
			if t.Local != 0 {
				row.Local = net.JoinHostPort(host, strconv.Itoa(t.Local))
			}
		}
		out = append(out, row)
	}
	writeJSON(rw, http.StatusOK, out)
}

func (w *webServer) store(rw http.ResponseWriter, r *http.Request) (*inspect.Store, bool) {
	st, ok := w.d.inspectStore(r.PathValue("name"))
	if !ok {
		writeAPIError(rw, http.StatusNotFound, ErrorNoSuchTunnel, "no such tunnel")
	}
	return st, ok
}

func exchangeID(rw http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeAPIError(rw, http.StatusNotFound, ErrorNoSuchExchange, "no such exchange")
		return 0, false
	}
	return id, true
}

// Page bounds of the exchange list (CD-112): the same as every list the
// console serves (CN-042).
const (
	exchangePageDefault = 50
	exchangePageMax     = 200
)

// handleList answers one page of a tunnel's exchanges, newest first, filtered
// by q (CD-112). The filter is applied here, before paging: filtering in the
// page would match only the rows already loaded and miss the rest.
func (w *webServer) handleList(rw http.ResponseWriter, r *http.Request) {
	st, ok := w.store(rw, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	for name := range q {
		if name != "limit" && name != "cursor" && name != "q" {
			writeAPIError(rw, http.StatusBadRequest, "bad_request",
				"query parameter "+name+": not a parameter of this endpoint (it has limit, cursor, q)")
			return
		}
	}
	limit := exchangePageDefault
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeAPIError(rw, http.StatusBadRequest, "bad_request", "query parameter limit: expected a positive integer")
			return
		}
		limit = min(n, exchangePageMax)
	}
	before := int64(0)
	if c := q.Get("cursor"); c != "" {
		id, err := decodeExchangeCursor(c)
		if err != nil {
			writeAPIError(rw, http.StatusBadRequest, "bad_request", "query parameter cursor: not a cursor this page issued")
			return
		}
		before = id
	}
	page, next := pageExchanges(st.Summaries(), q.Get("q"), before, limit)
	writeJSON(rw, http.StatusOK, map[string]any{"exchanges": page, "next_cursor": next})
}

// pageExchanges returns up to limit summaries matching filter with an id
// below before (0: from the newest), newest first, and the cursor of the page
// after it. Exchange ids only grow, so the id is a stable keyset: new
// requests arriving between two reads never shift a page.
func pageExchanges(all []inspect.Summary, filter string, before int64, limit int) ([]inspect.Summary, string) {
	page := []inspect.Summary{}
	for i := len(all) - 1; i >= 0; i-- {
		s := all[i]
		if before > 0 && s.ID >= before {
			continue
		}
		if !matchesExchange(s, filter) {
			continue
		}
		if len(page) == limit {
			return page, encodeExchangeCursor(page[len(page)-1].ID)
		}
		page = append(page, s)
	}
	return page, ""
}

// matchesExchange is the page's filter: the path with its query contains the
// text, or the method is the text, or the status starts with it ("5xx" and
// "404" both work).
func matchesExchange(s inspect.Summary, filter string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" {
		return true
	}
	target := s.Path
	if s.Query != "" {
		target += "?" + s.Query
	}
	if strings.Contains(strings.ToLower(target), f) || strings.ToLower(s.Method) == f {
		return true
	}
	status := ""
	if s.Status != 0 {
		status = strconv.Itoa(s.Status)
	}
	return strings.HasPrefix(status, strings.TrimRight(f, "x"))
}

func encodeExchangeCursor(id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte("before:" + strconv.FormatInt(id, 10)))
}

func decodeExchangeCursor(c string) (int64, error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return 0, err
	}
	n, ok := strings.CutPrefix(string(raw), "before:")
	if !ok {
		return 0, errors.New("not an exchange cursor")
	}
	id, err := strconv.ParseInt(n, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("not an exchange cursor")
	}
	return id, nil
}

func (w *webServer) handleGet(rw http.ResponseWriter, r *http.Request) {
	st, ok := w.store(rw, r)
	if !ok {
		return
	}
	id, ok := exchangeID(rw, r)
	if !ok {
		return
	}
	ex, err := st.Get(id)
	if err != nil {
		writeAPIError(rw, http.StatusNotFound, ErrorNoSuchExchange, "no such exchange")
		return
	}
	writeJSON(rw, http.StatusOK, ex)
}

// handleEvents streams a tunnel's changes as server-sent events.
func (w *webServer) handleEvents(rw http.ResponseWriter, r *http.Request) {
	st, ok := w.store(rw, r)
	if !ok {
		return
	}
	fl, ok := rw.(http.Flusher)
	if !ok {
		writeAPIError(rw, http.StatusInternalServerError, "no_stream", "streaming unsupported")
		return
	}
	events, cancel := st.Subscribe()
	defer cancel()
	rw.Header().Set("Content-Type", "text/event-stream")
	rw.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(rw, ": ready\n\n")
	fl.Flush()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-w.d.stopped:
			return
		case <-ping.C:
			_, _ = io.WriteString(rw, ": ping\n\n")
			fl.Flush()
		case e := <-events:
			b, _ := json.Marshal(e)
			if _, err := fmt.Fprintf(rw, "data: %s\n\n", b); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

func (w *webServer) handleClear(rw http.ResponseWriter, r *http.Request) {
	st, ok := w.store(rw, r)
	if !ok {
		return
	}
	st.Clear()
	writeJSON(rw, http.StatusOK, st.Stats())
}

// handleExport hands the whole record over as a file: qalum's own JSON
// (what `inspect --json` prints), or HAR for browser tools and API clients.
func (w *webServer) handleExport(rw http.ResponseWriter, r *http.Request) {
	st, ok := w.store(rw, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	stamp := time.Now().Format("20060102-150405")
	var b []byte
	var err error
	switch r.URL.Query().Get("format") {
	case "har":
		b, err = inspect.HAR(st.List(), Version)
		rw.Header().Set("Content-Type", "application/json; charset=utf-8")
		rw.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="qalum-%s-%s.har"`, safeName(name), stamp))
	default:
		b, err = json.MarshalIndent(st.List(), "", "  ")
		rw.Header().Set("Content-Type", "application/json; charset=utf-8")
		rw.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="qalum-%s-%s.json"`, safeName(name), stamp))
	}
	if err != nil {
		writeAPIError(rw, http.StatusInternalServerError, "export", err.Error())
		return
	}
	_, _ = rw.Write(b)
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return r
		}
		return '_'
	}, s)
}

func (w *webServer) handleReplay(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	w.d.mu.Lock()
	h, ok := w.d.inspects[name]
	w.d.mu.Unlock()
	if !ok {
		writeAPIError(rw, http.StatusNotFound, ErrorNoSuchTunnel, "no such tunnel")
		return
	}
	id, ok := exchangeID(rw, r)
	if !ok {
		return
	}
	var mod ReplaySpec
	if r.ContentLength != 0 {
		dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
		if err := dec.Decode(&mod); err != nil && !errors.Is(err, io.EOF) {
			writeAPIError(rw, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	ex, code, err := w.d.replay(h, id, &mod)
	if err != nil {
		status := http.StatusBadRequest
		switch code {
		case ErrorNoSuchExchange:
			status = http.StatusNotFound
		case ErrorReplayFailed:
			status = http.StatusBadGateway
		}
		writeJSON(rw, status, map[string]any{"code": code, "error": err.Error(), "exchange": ex})
		return
	}
	writeJSON(rw, http.StatusOK, ex)
}
