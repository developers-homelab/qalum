package edge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/platform/ratelimit"

	"github.com/developers-homelab/qalum/internal/logging"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	exposurecontracts "github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
	"github.com/developers-homelab/qalum/internal/server/routing/wire"
	"github.com/developers-homelab/qalum/internal/server/trust"
)

// UnknownPrefixRateLimitEndpoint is the panGOlin rate-limit endpoint key for SEC-004.
const UnknownPrefixRateLimitEndpoint = "edge.unknown_prefix"

// Limits are the data plane's LIM-001/LIM-004 runtime bounds.
type Limits struct {
	MaxRequestBody    uint64
	MaxResponseBody   uint64
	RespHeaderTO      time.Duration
	RequestBodyIdleTO time.Duration
}

// DataPlane forwards public HTTP and WebSocket traffic addressed to a tunnel
// host through the active Control Channel wire.Mux. It holds zero business
// rules and zero SQL, querying modules/exposure exclusively through
// LiveTunnelQueryPort.
type DataPlane struct {
	Live              exposurecontracts.LiveTunnelQueryPort
	Channels          *ChannelMux
	RateLimit         *ratelimit.Engine
	ClientKey         func(*http.Request) string
	Limits            func() Limits
	MaxRequestBody    uint64
	MaxResponseBody   uint64
	RespHeaderTO      time.Duration
	RequestBodyIdleTO time.Duration
	Logger            *slog.Logger
}

// ServeTunnel returns an http.Handler forwarding requests for allocated prefix.
func (d *DataPlane) ServeTunnel(prefix string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.forward(w, r, prefix)
	})
}

func (d *DataPlane) forward(w http.ResponseWriter, r *http.Request, prefix string) {
	ctx := r.Context()

	if d.Live == nil || d.Channels == nil {
		srverrors.Write(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable,
			"tunnel data plane is not ready")
		return
	}

	live, exists := d.Live.Serveable(prefix)
	if !exists {
		if d.RateLimit != nil {
			key := r.RemoteAddr
			if d.ClientKey != nil {
				if k := d.ClientKey(r); k != "" {
					key = k
				}
			}
			if dec, err := d.RateLimit.Allow(ctx, ratelimit.Subject{
				Endpoint: UnknownPrefixRateLimitEndpoint,
				ClientIP: key,
			}); err == nil && !dec.Allowed {
				secs := int((dec.RetryAfter + time.Second - 1) / time.Second)
				if secs < 1 {
					secs = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(secs))
				srverrors.Write(w, r, http.StatusTooManyRequests, srverrors.CodeRateLimited,
					"too many requests for unknown tunnels")
				return
			}
		}
		srverrors.Write(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"no tunnel is registered under this hostname")
		return
	}
	if !live {
		w.Header().Set("Retry-After", d.retryAfter())
		srverrors.Write(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable,
			"tunnel is reconnecting")
		return
	}

	if max := d.limits().MaxRequestBody; max > 0 && r.ContentLength > 0 && uint64(r.ContentLength) > max {
		d.refuseTooLarge(w, r)
		return
	}

	mux, ok := d.Channels.MuxFor(prefix)
	if !ok {
		srverrors.Write(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable,
			"tunnel channel not attached")
		return
	}

	sid := newSID()
	stream, err := mux.OpenStream(ctx, sid)
	if err != nil {
		if errors.Is(err, ErrTooManyStreams) {
			w.Header().Set("Retry-After", "1")
			srverrors.Write(w, r, http.StatusTooManyRequests, srverrors.CodeRateLimited,
				"tunnel is at its concurrent request limit")
			return
		}
		d.logf(ctx, "open stream failed", err)
		srverrors.Write(w, r, http.StatusBadGateway, srverrors.CodeBadGateway,
			"could not reach upstream tunnel")
		return
	}
	completed := false
	defer func() {
		if !completed {
			_ = mux.Send(wire.Frame{T: wire.TypeErr, SID: sid, Reason: wire.ReasonCancel})
		}
		releaseStream(mux, sid)
	}()

	upgrading := isUpgrade(r)
	hdrs := filterForwardHeaders(r)
	if upgrading {
		upgradeHeaders(r, hdrs)
	}
	reqFrame := wire.Frame{
		T:      wire.TypeReq,
		SID:    sid,
		Method: r.Method,
		Path:   r.URL.Path,
		Query:  r.URL.RawQuery,
		H:      wire.HeaderFields(hdrs),
	}
	if err := mux.Send(reqFrame); err != nil {
		d.logf(ctx, "send request frame failed", err)
		srverrors.Write(w, r, http.StatusBadGateway, srverrors.CodeBadGateway,
			"could not deliver request to tunnel")
		return
	}

	bodySent := make(chan error, 1)
	if !upgrading && r.Body != nil {
		readUntil := bodyDeadline(w, d.bodyIdle())
		defer readUntil.handlerDone()
		go func() {
			var stopped error
			defer func() { bodySent <- stopped }()
			buf := make([]byte, wire.MaxBodyChunk)
			var sent uint64
			for {
				readUntil.extend()
				n, err := r.Body.Read(buf)
				if err != nil {
					readUntil.clear()
				}
				if n > 0 {
					if max := d.limits().MaxRequestBody; max > 0 && sent+uint64(n) > max {
						d.logf(ctx, "request body exceeded the configured limit", nil)
						_ = mux.Send(wire.Frame{T: wire.TypeErr, SID: sid})
						stopped = errBodyTooLarge
						return
					}
					sent += uint64(n)
					if stream.Acquire(ctx, n) != nil {
						return
					}
					_ = mux.Send(wire.Frame{T: wire.TypeBody, SID: sid, Data: buf[:n]})
				}
				if err == io.EOF {
					_ = mux.Send(wire.Frame{T: wire.TypeBody, SID: sid, End: true})
					return
				}
				if err != nil {
					if errors.Is(err, os.ErrDeadlineExceeded) {
						stopped = errBodyIdle
					}
					_ = mux.Send(wire.Frame{T: wire.TypeErr, SID: sid})
					return
				}
			}
		}()
	} else {
		bodySent <- nil
	}

	to := d.limits().RespHeaderTO
	if to == 0 {
		to = 30 * time.Second
	}
	resp, err := awaitResponse(stream, bodySent, to)
	if errors.Is(err, errBodyTooLarge) {
		d.refuseTooLarge(w, r)
		return
	}
	if errors.Is(err, errBodyIdle) {
		w.Header().Set("Connection", "close")
		srverrors.Write(w, r, http.StatusRequestTimeout, srverrors.CodeRequestTimeout,
			"request body not received in time")
		return
	}
	if err != nil {
		srverrors.Write(w, r, http.StatusGatewayTimeout, srverrors.CodeGatewayTimeout,
			"upstream did not send headers in time")
		return
	}

	if upgrading && d.serveUpgrade(ctx, w, r, mux, stream, sid, resp) {
		completed = true
		return
	}

	for k, vs := range callerHeader(resp, r.Host) {
		w.Header()[k] = vs
	}
	w.WriteHeader(resp.Status)

	_, err = copyFlushing(w, stream.Body(), d.limits().MaxResponseBody, d.bodyIdle())
	completed = err == nil
	if errors.Is(err, errResponseTooLarge) {
		d.logf(ctx, "response body exceeded the configured limit", nil)
		panic(http.ErrAbortHandler)
	}
	if errors.Is(err, errCallerStalled) {
		d.logf(ctx, "the caller stopped reading the response", nil)
		panic(http.ErrAbortHandler)
	}
	if errors.Is(err, errResponseBroken) {
		panic(http.ErrAbortHandler)
	}
}

var (
	errNoResponseHeaders = errors.New("response headers not received before the timeout")
	errBodyTooLarge      = errors.New("request body exceeds the configured limit")
	errBodyIdle          = errors.New("request body not received in time")
	errCallerStalled     = errors.New("the caller took nothing of the response for the body idle timeout")
	errResponseTooLarge  = errors.New("response body exceeds the configured limit")
	errResponseBroken    = errors.New("response body broke off")
)

type readDeadline struct {
	rc   *http.ResponseController
	idle time.Duration
	mu   sync.Mutex
	done bool
}

func bodyDeadline(w http.ResponseWriter, idle time.Duration) *readDeadline {
	return &readDeadline{rc: http.NewResponseController(w), idle: idle}
}

func (d *readDeadline) set(t time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.done {
		_ = d.rc.SetReadDeadline(t)
	}
}

func (d *readDeadline) extend()      { d.set(time.Now().Add(d.idle)) }
func (d *readDeadline) clear()       { d.set(time.Time{}) }
func (d *readDeadline) handlerDone() { d.mu.Lock(); d.done = true; d.mu.Unlock() }

func (d *DataPlane) bodyIdle() time.Duration {
	if idle := d.limits().RequestBodyIdleTO; idle > 0 {
		return idle
	}
	return 60 * time.Second
}

func (d *DataPlane) limits() Limits {
	if d.Limits != nil {
		return d.Limits()
	}
	return Limits{
		MaxRequestBody:    d.MaxRequestBody,
		MaxResponseBody:   d.MaxResponseBody,
		RespHeaderTO:      d.RespHeaderTO,
		RequestBodyIdleTO: d.RequestBodyIdleTO,
	}
}

func awaitResponse(stream *wire.Stream, bodySent <-chan error, to time.Duration) (wire.Frame, error) {
	select {
	case resp := <-stream.Resp():
		return resp, nil
	case err := <-bodySent:
		if err != nil {
			return wire.Frame{}, err
		}
	}
	timer := time.NewTimer(to)
	defer timer.Stop()
	select {
	case resp := <-stream.Resp():
		return resp, nil
	case <-timer.C:
		return wire.Frame{}, errNoResponseHeaders
	}
}

const maxDrainOnReject = 256 << 10

func drainBeforeRefusing(r *http.Request) {
	if r.Body == nil {
		return
	}
	_, _ = io.CopyN(io.Discard, r.Body, maxDrainOnReject)
}

func (d *DataPlane) refuseTooLarge(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(d.bodyIdle()))
	drainBeforeRefusing(r)
	w.Header().Set("Connection", "close")
	srverrors.Write(w, r, http.StatusRequestEntityTooLarge, srverrors.CodeTooLarge,
		"request body exceeds the configured limit")
}

func copyFlushing(dst http.ResponseWriter, src io.Reader, limit uint64, idle time.Duration) (int64, error) {
	rc := http.NewResponseController(dst)
	if idle > 0 {
		defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	}
	buf := make([]byte, wire.MaxBodyChunk)
	var total int64
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if limit > 0 && uint64(total)+uint64(n) > limit {
				return total, errResponseTooLarge
			}
			if idle > 0 {
				_ = rc.SetWriteDeadline(time.Now().Add(idle))
			}
			written, werr := dst.Write(buf[:n])
			total += int64(written)
			if werr != nil {
				if errors.Is(werr, os.ErrDeadlineExceeded) {
					return total, errCallerStalled
				}
				return total, werr
			}
			_ = rc.Flush()
		}
		if rerr != nil {
			if rerr == io.EOF {
				return total, nil
			}
			return total, fmt.Errorf("%w: %v", errResponseBroken, rerr)
		}
	}
}

func (d *DataPlane) retryAfter() string {
	grace := 60 * time.Second
	if d.Live != nil {
		if g := d.Live.GracePeriod(); g > 0 {
			grace = g
		}
	}
	secs := int((grace + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	return strconv.Itoa(secs)
}

func (d *DataPlane) logf(ctx context.Context, what string, err error) {
	if d.Logger == nil {
		return
	}
	d.Logger.Error("data plane failure",
		"what", what,
		"error", err,
		"request_id", logging.CorrelationFrom(ctx),
	)
}

var hopByHop = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
}

func filterForwardHeaders(r *http.Request) http.Header {
	named := map[string]bool{}
	for _, v := range r.Header.Values("Connection") {
		for _, tok := range strings.Split(v, ",") {
			if tok = strings.TrimSpace(tok); tok != "" {
				named[http.CanonicalHeaderKey(tok)] = true
			}
		}
	}
	out := http.Header{}
	for k, vs := range r.Header {
		lk := http.CanonicalHeaderKey(k)
		if hopByHop[lk] || named[lk] {
			continue
		}
		if strings.HasPrefix(lk, "X-Qalum-") {
			continue
		}
		for _, v := range vs {
			out.Add(lk, v)
		}
	}
	if r.Host != "" {
		out.Set("Host", r.Host)
	}
	out.Set("X-Forwarded-Host", r.Host)
	out.Set("X-Forwarded-Proto", forwardedProto(r))
	if hop := clientHop(r); hop != "" {
		chain := hop
		if prior := out.Values("X-Forwarded-For"); len(prior) > 0 {
			chain = strings.Join(prior, ", ") + ", " + hop
		}
		out.Set("X-Forwarded-For", chain)
	}
	return out
}

func forwardedProto(r *http.Request) string {
	if p := r.Header.Get("X-Forwarded-Proto"); p != "" {
		if i := strings.IndexByte(p, ','); i >= 0 {
			p = p[:i]
		}
		return strings.TrimSpace(p)
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

func clientHop(r *http.Request) string {
	if r.RemoteAddr == "" {
		return ""
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func callerHeader(resp wire.Frame, requestHost string) http.Header {
	rh := resp.Header()
	trust.StripResponseReserved(rh)
	stripWideningCookieDomain(rh, requestHost)
	return rh
}

func stripWideningCookieDomain(h http.Header, requestHost string) {
	cookies := h.Values("Set-Cookie")
	if len(cookies) == 0 {
		return
	}
	out := make([]string, len(cookies))
	for i, val := range cookies {
		out[i] = stripDomainAttr(val, requestHost)
	}
	h["Set-Cookie"] = out
}

func stripDomainAttr(cookieVal, requestHost string) string {
	idx := strings.Index(strings.ToLower(cookieVal), "domain=")
	if idx < 0 {
		return cookieVal
	}
	start := idx + 7
	end := strings.IndexByte(cookieVal[start:], ';')
	if end < 0 {
		end = len(cookieVal) - start
	}
	domainVal := strings.TrimPrefix(strings.TrimSpace(cookieVal[start:start+end]), ".")
	if strings.EqualFold(domainVal, requestHost) {
		return cookieVal
	}
	before := strings.TrimRight(cookieVal[:idx], " \t;")
	after := ""
	if start+end < len(cookieVal) {
		after = strings.TrimLeft(cookieVal[start+end:], "; \t")
	}
	if before == "" {
		return strings.TrimSpace(after)
	}
	if after == "" {
		return strings.TrimSpace(before)
	}
	return before + "; " + after
}

func newSID() string {
	return logging.NewCorrelationID()[:12]
}
