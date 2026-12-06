package routing

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

// stream_cancel_test.go: when the server stops serving an exchange before its
// response is complete, it tells the client to stop too.
//
// It never did. A response cut off at maxResponseBody, a request given up on
// with a 504, a caller that left mid-download: the client kept pulling the
// application's whole answer and pushing it through the tunnel, where the
// server dropped it. Measured through Traefik: a 4 MiB answer against a 1 MiB
// limit -- the application wrote all 4194304 bytes.

func cancelFrames(m *fakeMux) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, fr := range m.sent {
		if fr.T == wire.TypeErr && fr.Reason == wire.ReasonCancel {
			n++
		}
	}
	return n
}

func TestAnExchangeGivenUpOnIsCancelled(t *testing.T) {
	dp, m := idleTunnel(t) // the application never answers
	dp.RespHeaderTO = 50 * time.Millisecond
	if rec := serve(dp, "demo", tunnelRequest()); rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504", rec.Code)
	}
	if cancelFrames(m) != 1 {
		t.Fatal("the client was not told to stop a request the server gave up on")
	}
}

func TestAResponseCutOffAtTheLimitIsCancelled(t *testing.T) {
	dp, m := idleTunnel(t)
	dp.MaxResponseBody = 8
	m.respond = replyOK(http.StatusOK, map[string]string{}, strings.Repeat("x", 1024))
	if _, aborted := serveAborting(dp, "demo", tunnelRequest()); !aborted {
		t.Fatal("the response was not aborted at the limit")
	}
	if cancelFrames(m) != 1 {
		t.Fatal("the client was not told to stop sending a response the server had cut off")
	}
}

// failingWriter is a caller that goes away once the headers are sent.
type failingWriter struct{ *httptest.ResponseRecorder }

func (f failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestACallerGoneMidResponseIsCancelled(t *testing.T) {
	dp, m := idleTunnel(t)
	m.respond = replyOK(http.StatusOK, map[string]string{}, "a body nobody will read")
	dp.ServeTunnel("demo").ServeHTTP(failingWriter{httptest.NewRecorder()}, tunnelRequest())
	if cancelFrames(m) != 1 {
		t.Fatal("the client was not told to stop a response whose caller had gone")
	}
}

func TestACompletedExchangeIsNotCancelled(t *testing.T) {
	// The other half in flight: an application that answered early while the
	// caller is still uploading must keep its whole answer (eab9868), so a
	// finished response sends nothing.
	dp, m := idleTunnel(t)
	m.respond = replyOK(http.StatusOK, map[string]string{}, "ok")
	if rec := serve(dp, "demo", tunnelRequest()); rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if n := cancelFrames(m); n != 0 {
		t.Fatalf("%d cancel frames for an exchange that completed", n)
	}
}
