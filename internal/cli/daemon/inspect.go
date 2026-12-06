package daemon

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/inspect"
)

// inspect.go is the daemon's half of request inspection (CD-100..CD-109).
//
// A tunnel's record is kept by name, not with the tunnel: an attached tunnel
// ends with the terminal that opened it, and the request a developer wants to
// look at is very often the one that came in just before they closed it
// (CD-103). The record lives until the daemon does, and a tunnel opened again
// under the same name carries on with it.

// replayTimeout bounds a replay. The forwarder has the server's own limits
// behind it; a replay has nobody else to give up on its behalf.
const replayTimeout = 2 * time.Minute

// inspectHolder is one name's record and where its requests go.
type inspectHolder struct {
	store *inspect.Store
	// spec is the last tunnel opened under this name: its upstream and TLS
	// settings are where a replay goes once the tunnel itself is closed.
	spec TunnelSpec
	// moving is that tunnel's automatic port, if it had one (CD-098).
	moving *client.MovingUpstream
}

// target is where a replay goes now: an automatic port's current server, or
// the fixed upstream.
func (h *inspectHolder) target() (string, bool) {
	if h.moving != nil {
		return h.moving.Current()
	}
	return client.UpstreamBase(client.Upstream{
		Host: h.spec.ServiceHost, Port: h.spec.ServicePort,
		Protocol: orDefault(h.spec.ServiceProtocol, "http"),
	}), true
}

func limitsOf(s *InspectSpec) inspect.Limits {
	if s == nil {
		return inspect.DefaultLimits
	}
	return inspect.Limits{MaxEntries: s.MaxEntries, MaxBytes: s.MaxBytes,
		BodyLimit: inspect.DefaultLimits.BodyLimit}
}

// attachInspect gives t the record kept under its name, creating it the first
// time, and applies the tunnel's settings to it.
func (d *Daemon) attachInspect(t *tunnel) {
	d.mu.Lock()
	defer d.mu.Unlock()
	h, ok := d.inspects[t.spec.Name]
	if !ok {
		h = &inspectHolder{store: inspect.NewStore(limitsOf(t.spec.Inspect))}
		d.inspects[t.spec.Name] = h
	} else {
		h.store.SetLimits(limitsOf(t.spec.Inspect))
	}
	h.spec, h.moving = t.spec, t.moving
	h.store.SetEnabled(t.spec.Inspect != nil && t.spec.Inspect.Enabled)
	t.store = h.store
}

// releaseInspect forgets a record that never held anything, once its tunnel
// is gone: a tunnel that never had inspection on leaves nothing behind.
func (d *Daemon) releaseInspect(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	h, ok := d.inspects[name]
	if !ok {
		return
	}
	if _, live := d.tunnels[name]; live {
		return
	}
	if st := h.store.Stats(); st.Entries == 0 {
		delete(d.inspects, name)
		return
	}
	// The tunnel is gone; nothing more is recorded under its name until it is
	// opened again.
	h.store.SetEnabled(false)
}

func (d *Daemon) inspectHolderFor(name string) (*inspectHolder, *APIError) {
	d.mu.Lock()
	h, ok := d.inspects[name]
	d.mu.Unlock()
	if !ok {
		return nil, noSuchTunnel(fmt.Sprintf("no tunnel named %q", name))
	}
	return h, nil
}

// inspectNames lists every name with a record, for the inspector page.
func (d *Daemon) inspectNames() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, 0, len(d.inspects))
	for n := range d.inspects {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (d *Daemon) inspectStore(name string) (*inspect.Store, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	h, ok := d.inspects[name]
	if !ok {
		return nil, false
	}
	return h.store, true
}

func noSuchExchange(id int64) *APIError {
	return &APIError{StatusCode: http.StatusNotFound, Message: fmt.Sprintf("no exchange #%d", id),
		Code: ErrorNoSuchExchange, ExitCode: exitcode.UsageConfigError}
}

func exchangeIDParam(r *http.Request) (int64, *APIError) {
	v := r.PathValue("id")
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return 0, badRequest(fmt.Sprintf("an exchange id is a positive number, not %q", v))
	}
	return id, nil
}

// handleListExchanges answers `inspect`: the listing, every exchange with
// full=true, or with follow=true the listing and then what changes.
func (d *Daemon) handleListExchanges(w http.ResponseWriter, r *http.Request) {
	full, e := boolParam(r, "full")
	if e == nil {
		var follow bool
		follow, e = boolParam(r, "follow")
		if e == nil && follow {
			d.followExchanges(w, r)
			return
		}
	}
	if e != nil {
		writeError(w, e)
		return
	}
	h, e := d.inspectHolderFor(r.PathValue("name"))
	if e != nil {
		writeError(w, e)
		return
	}
	out := ExchangeList{Stats: h.store.Stats()}
	if full {
		out.Exchanges = h.store.List()
	} else {
		out.Summaries = h.store.Summaries()
	}
	respond(w, http.StatusOK, out)
}

// followExchanges streams the listing, a stats line that marks where the
// history ends, then every change until the client hangs up.
func (d *Daemon) followExchanges(w http.ResponseWriter, r *http.Request) {
	h, e := d.inspectHolderFor(r.PathValue("name"))
	if e != nil {
		writeError(w, e)
		return
	}
	events, cancel := h.store.Subscribe()
	defer cancel()
	st := h.store.Stats()
	s := startStream(w, http.StatusOK)
	for _, sum := range h.store.Summaries() {
		x := sum
		if err := s.send(ExchangeMessage{Summary: &x}); err != nil {
			return
		}
	}
	if err := s.send(ExchangeMessage{Stats: &st}); err != nil {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-d.stopped:
			return
		case ev := <-events:
			e := ev
			if err := s.send(ExchangeMessage{Event: &e}); err != nil {
				return
			}
		}
	}
}

func (d *Daemon) handleGetExchange(w http.ResponseWriter, r *http.Request) {
	h, e := d.inspectHolderFor(r.PathValue("name"))
	if e == nil {
		var id int64
		if id, e = exchangeIDParam(r); e == nil {
			ex, err := h.store.Get(id)
			if err != nil {
				e = noSuchExchange(id)
			} else {
				respond(w, http.StatusOK, ExchangeDetail{Exchange: ex, Stats: h.store.Stats()})
				return
			}
		}
	}
	writeError(w, e)
}

// handleRecording turns recording on or off (CD-100). Turning it on needs a
// running tunnel: a closed one records nothing, and saying it is recording
// would be false.
func (d *Daemon) handleRecording(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	h, e := d.inspectHolderFor(name)
	if e != nil {
		writeError(w, e)
		return
	}
	var req RecordingRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	if req.Enabled {
		d.mu.Lock()
		_, live := d.tunnels[name]
		d.mu.Unlock()
		if !live {
			writeError(w, noSuchTunnel(fmt.Sprintf("no running tunnel named %q", name)))
			return
		}
	}
	h.store.SetEnabled(req.Enabled)
	respond(w, http.StatusOK, h.store.Stats())
}

func (d *Daemon) handleClearExchanges(w http.ResponseWriter, r *http.Request) {
	h, e := d.inspectHolderFor(r.PathValue("name"))
	if e != nil {
		writeError(w, e)
		return
	}
	h.store.Clear()
	respond(w, http.StatusOK, h.store.Stats())
}

// handleReplay sends a recorded request to the application again (CD-106).
func (d *Daemon) handleReplay(w http.ResponseWriter, r *http.Request) {
	h, e := d.inspectHolderFor(r.PathValue("name"))
	if e != nil {
		writeError(w, e)
		return
	}
	id, e := exchangeIDParam(r)
	if e != nil {
		writeError(w, e)
		return
	}
	var mod ReplaySpec
	if e := readBody(r, &mod); e != nil {
		writeError(w, e)
		return
	}
	ex, code, err := d.replay(h, id, &mod)
	if err != nil {
		resp := &APIError{StatusCode: http.StatusConflict, Message: err.Error(), Code: code,
			ExitCode: exitcode.UsageConfigError}
		switch code {
		case ErrorNoSuchExchange:
			resp.StatusCode = http.StatusNotFound
		case ErrorReplayFailed:
			resp.StatusCode = http.StatusBadGateway
			resp.ExitCode = exitcode.LocalPortNotListen
			if ex.ID != 0 {
				resp.Exchange = &ex
			}
		}
		writeError(w, resp)
		return
	}
	respond(w, http.StatusCreated, ex)
}

// replay re-sends exchange id with mod applied and records the result as a
// new exchange. On failure it returns the ErrorCode to report.
func (d *Daemon) replay(h *inspectHolder, id int64, mod *ReplaySpec) (inspect.Exchange, string, error) {
	orig, err := h.store.Get(id)
	if err != nil {
		return inspect.Exchange{}, ErrorNoSuchExchange, fmt.Errorf("no exchange #%d", id)
	}
	if mod == nil {
		mod = &ReplaySpec{}
	}
	if orig.WebSocket != nil || orig.Outcome == inspect.OutcomeUpgraded {
		return inspect.Exchange{}, ErrorNotReplayable, fmt.Errorf("upgrade")
	}
	if orig.RequestBody.Truncated && !mod.BodySet {
		return inspect.Exchange{}, ErrorNotReplayable, fmt.Errorf("body_truncated")
	}

	method, path, query := orig.Method, orig.Path, orig.Query
	if mod.Method != "" {
		method = strings.ToUpper(mod.Method)
	}
	if mod.Path != "" {
		path, query = mod.Path, ""
		if i := strings.IndexByte(path, '?'); i >= 0 {
			path, query = path[:i], path[i+1:]
		}
	}
	header := http.Header{}
	for k, vs := range orig.RequestHeader {
		header[k] = append([]string(nil), vs...)
	}
	for _, k := range mod.RemoveHeader {
		header.Del(k)
	}
	for k, vs := range mod.Header {
		header.Del(k)
		for _, v := range vs {
			header.Add(k, v)
		}
	}
	body := orig.RequestBody.Data
	if mod.BodySet {
		body = mod.Body
	}
	// The body is sent whole and its length known; a recorded chunked
	// encoding or length no longer describes it.
	header.Del("Content-Length")
	header.Del("Transfer-Encoding")

	base, ok := h.target()
	capture := h.store.Begin(inspect.Request{
		Method: method, Path: path, Query: query, Target: base,
		Header: header, ReplayOf: orig.ID,
	})
	capture.SetRequestBody(body)
	if !ok {
		capture.Finish(inspect.OutcomeUnavailable, "the local service is not running")
		ex, _ := h.store.Get(capture.ID())
		return ex, ErrorReplayFailed, fmt.Errorf("the local service is not running")
	}

	ctx, cancel := context.WithTimeout(context.Background(), replayTimeout)
	defer cancel()
	var rd io.Reader
	if len(body) > 0 {
		rd = bytes.NewReader(body)
	}
	hr, err := client.NewUpstreamRequest(ctx, base, method, path, query, header, rd)
	if err != nil {
		capture.Finish(inspect.OutcomeUpstreamError, err.Error())
		ex, _ := h.store.Get(capture.ID())
		return ex, ErrorReplayFailed, err
	}
	resp, err := client.UpstreamClient(base, h.spec.ServiceTLSVerify, orDefault(h.spec.ServiceSNI, "localhost"), h.spec.Addresses).Do(hr)
	if err != nil {
		capture.Finish(inspect.OutcomeUpstreamError, err.Error())
		ex, _ := h.store.Get(capture.ID())
		return ex, ErrorReplayFailed, err
	}
	defer resp.Body.Close()
	capture.Response(resp.StatusCode, resp.Header, nil)
	buf := make([]byte, 32<<10)
	outcome, errText := inspect.OutcomeOK, ""
	for {
		n, rerr := resp.Body.Read(buf)
		capture.ResponseData(buf[:n])
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			outcome, errText = inspect.OutcomeAborted, "response body: "+rerr.Error()
			break
		}
	}
	capture.Finish(outcome, errText)
	ex, err := h.store.Get(capture.ID())
	if err != nil {
		// Dropped already to make room, which only a store far too small for
		// one exchange can do. Say what happened rather than nothing.
		return inspect.Exchange{}, ErrorNoSuchExchange, fmt.Errorf("the replay was recorded and dropped at once; raise the connection's inspect limits")
	}
	return ex, "", nil
}
