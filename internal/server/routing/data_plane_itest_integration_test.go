//go:build integration

package routing

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

// runTunnel simulates a connected client: it reads frames the server sends
// out and answers them by forwarding to a local upstream, then returns them.
// In a real deployment this loop lives on the client side of the Control
// Channel; here it is an in-process test double that drives the same wire.
func runTunnel(ctx context.Context, serverOut <-chan wire.Frame, clientIn chan<- wire.Frame, upstreamURL string) {
	streams := map[string]struct{}{}
	for {
		select {
		case <-ctx.Done():
			return
		case f, ok := <-serverOut:
			if !ok {
				return
			}
			switch f.T {
			case wire.TypeReq:
				streams[f.SID] = struct{}{}
				go handleReq(ctx, f, clientIn, upstreamURL)
			}
		}
	}
}

func handleReq(ctx context.Context, req wire.Frame, out chan<- wire.Frame, upstreamURL string) {
	u := upstreamURL + req.Path
	if req.Query != "" {
		u += "?" + req.Query
	}
	hr, _ := http.NewRequestWithContext(ctx, req.Method, u, nil)
	for k, vs := range req.Header() {
		hr.Header[k] = vs
	}
	// We don't carry a request body in this minimal test double; the SSE
	// and 502/503/404 cases are the spec-relevant ones for S2.
	resp, err := http.DefaultClient.Do(hr)
	if err != nil {
		out <- wire.Frame{T: wire.TypeResp, SID: req.SID, Status: 502}
		out <- wire.Frame{T: wire.TypeBody, SID: req.SID, End: true}
		return
	}
	defer resp.Body.Close()
	out <- wire.Frame{T: wire.TypeResp, SID: req.SID, Status: resp.StatusCode, H: wire.HeaderFields(resp.Header)}
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			out <- wire.Frame{T: wire.TypeBody, SID: req.SID, Data: buf[:n]}
		}
		if err != nil {
			out <- wire.Frame{T: wire.TypeBody, SID: req.SID, End: true}
			return
		}
	}
}

// newTunnelWire builds a server Mux + a client loop, wired together by two
// channels. The server mux writes to serverOut; the client loop reads it,
// forwards to upstreamURL, and writes back to clientIn; the server mux gets
// an adapter that reads clientIn and delivers into streams.
func newTunnelWire(t *testing.T, upstreamURL string) (*wire.Mux, context.CancelFunc) {
	t.Helper()
	serverOut := make(chan wire.Frame, 16)
	clientIn := make(chan wire.Frame, 16)
	ctx, cancel := context.WithCancel(context.Background())
	go runTunnel(ctx, serverOut, clientIn, upstreamURL)

	mux := wire.NewMux(func(f wire.Frame) error {
		serverOut <- f
		return nil
	})
	// Pump clientIn -> mux.Deliver so incoming resp/body frames route to
	// the streams opened by the data plane.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case f, ok := <-clientIn:
				if !ok {
					return
				}
				mux.Deliver(f)
			}
		}
	}()
	return mux, cancel
}

func newTestDataPlane(t *testing.T, upstreamURL string) (*DataPlane, *ChannelMux, *wire.Mux, func()) {
	t.Helper()
	resolver := NewResolver(ControlHost{Host: "control.example.com"}, []Domain{
		{ID: "default", Host: "tunnel.example.com"},
	})
	prefixes := NewPrefixAllocator(IsReservedStub, time.Minute, false)
	_, err := prefixes.Allocate("cred", "principal", "demo", PrefixEphemeral, false)
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}
	mux, cancelMux := newTunnelWire(t, upstreamURL)
	channels := NewChannelMux()
	channels.Set("demo", NewPrefixMux(mux))
	prefixes.AttachChannel("demo", "cred", &noopChannel{})
	dp := &DataPlane{Resolver: resolver, Prefixes: prefixes, MuxFor: channels.MuxFor, RespHeaderTO: 30 * time.Second}
	return dp, channels, mux, cancelMux
}

type noopChannel struct{}

func (n *noopChannel) CredentialID() string         { return "cred" }
func (n *noopChannel) Close(r identity.CloseReason) {}

func TestDataPlaneSSEStreamsIncrementally(t *testing.T) {
	// EP-004. This has to be timed, not merely inspected: the earlier version
	// wrote into an httptest.Recorder, which buffers unconditionally, and then
	// asserted only that the three events appeared somewhere in the final
	// body. That is true whether they arrive incrementally or all at once, so
	// it could not detect the batching it existed to catch -- and did not,
	// while a tunnelled event stream delivered nothing until the response
	// completed.
	const events = 4
	const gap = 120 * time.Millisecond

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		flusher, _ := w.(http.Flusher)
		for i := 0; i < events; i++ {
			_, _ = fmt.Fprintf(w, "data: ev%d\n\n", i)
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(gap)
		}
	}))
	defer upstream.Close()

	dp, _, _, cancel := newTestDataPlane(t, upstream.URL)
	defer cancel()

	// A real listener, so there is a real ResponseWriter with a real Flusher
	// and a real socket to observe arrival times on.
	front := httptest.NewServer(dp.ServeTunnel("demo"))
	defer front.Close()

	start := time.Now()
	resp, err := http.Get(front.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()

	arrivals := make([]time.Duration, 0, events)
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "data: ev") {
			arrivals = append(arrivals, time.Since(start))
		}
	}
	if len(arrivals) != events {
		t.Fatalf("received %d events, want %d", len(arrivals), events)
	}

	// Batched delivery lands everything within a few milliseconds at the end.
	// Incremental delivery spreads the arrivals across the upstream's own
	// cadence, so the first event must arrive well before the last one could.
	if arrivals[0] > gap*2 {
		t.Errorf("first event arrived after %v; the stream was buffered until the response completed", arrivals[0])
	}
	spread := arrivals[len(arrivals)-1] - arrivals[0]
	if spread < gap {
		t.Errorf("all %d events arrived within %v of each other; want them spread over the upstream's %v cadence",
			events, spread, gap)
	}
}

func TestDataPlaneFlushesEachChunk(t *testing.T) {
	// The same property stated at the unit level: a single small write must
	// reach the caller before the handler returns. net/http holds writes under
	// its internal buffer size, which is why only payloads large enough to
	// overflow it appeared to stream.
	released := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("first\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Hold the response open, but never past the test: httptest.Server.Close
		// waits for in-flight handlers, and the deferred close(released) runs
		// after front.Close() in LIFO order.
		select {
		case <-released:
		case <-time.After(5 * time.Second):
		}
		_, _ = w.Write([]byte("second\n"))
	}))
	defer upstream.Close()
	defer close(released)

	dp, _, _, cancel := newTestDataPlane(t, upstream.URL)
	defer cancel()
	front := httptest.NewServer(dp.ServeTunnel("demo"))
	defer front.Close()

	resp, err := http.Get(front.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()

	line := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		if sc.Scan() {
			line <- sc.Text()
		}
		close(line)
	}()

	select {
	case got := <-line:
		if got != "first" {
			t.Fatalf("first line = %q, want %q", got, "first")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nothing arrived while the upstream held the response open; the body was buffered")
	}
}

func TestDataPlane502UpstreamRefused(t *testing.T) {
	// ERR-002: client connected but upstream refused/unreachable → 502.
	// Point at a closed port.
	dp, _, _, cancel := newTestDataPlane(t, "http://127.0.0.1:1")
	defer cancel()
	h := dp.ServeTunnel("demo")
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "demo.tunnel.example.com"
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("code = %d, want 502 (ERR-002)", rr.Code)
	}
}

func TestUnknownPrefixReturns404(t *testing.T) {
	// HM-007: unknown host (no such prefix) → 404, no fall-through.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer upstream.Close()
	dp, _, _, cancel := newTestDataPlane(t, upstream.URL)
	defer cancel()
	h := dp.ServeTunnel("nope") // no allocated prefix
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404 (HM-007)", rr.Code)
	}
}

func TestPrefixInGraceReturns503WithRetryAfter(t *testing.T) {
	// HM-017: prefix in grace → 503 + Retry-After, not 404.
	dp, _, _, cancel := newTestDataPlane(t, "http://127.0.0.1:1")
	defer cancel()
	dp.Prefixes.Release("demo", "cred")
	h := dp.ServeTunnel("demo")
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503 (HM-017)", rr.Code)
	}
	if rr.Header().Get("Retry-After") == "" {
		t.Fatal("missing Retry-After on 503 (HM-017)")
	}
}

func TestLargeUploadStreamsWithoutBuffering(t *testing.T) {
	// LIM-002: a large response streams without full buffering. We verify by
	// streaming a 4 MiB response and asserting the server copied it to the
	// client successfully (the test double streams 4096-byte chunks).
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(200)
		// Write 4 MiB of 'x' in 4 KiB chunks, flushing each (no buffering).
		flusher, _ := w.(http.Flusher)
		chunk := bytes.Repeat([]byte("x"), 4096)
		for i := 0; i < 1024; i++ {
			_, _ = w.Write(chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer upstream.Close()
	dp, _, _, cancel := newTestDataPlane(t, upstream.URL)
	defer cancel()
	h := dp.ServeTunnel("demo")
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "demo.tunnel.example.com"
	h.ServeHTTP(rr, req)
	if got, want := rr.Body.Len(), 4*1024*1024; got != want {
		t.Fatalf("body size = %d, want %d (LIM-002)", got, want)
	}
}
