//go:build integration

package routing

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

// slowBody is a caller's upload arriving one byte every gap, so the whole body
// takes chunks*gap to come in.
type slowBody struct {
	chunks int
	gap    time.Duration
}

func (b *slowBody) Read(p []byte) (int, error) {
	if b.chunks == 0 {
		return 0, io.EOF
	}
	time.Sleep(b.gap)
	b.chunks--
	p[0] = 'x'
	return 1, nil
}

// slowUpload is a POST whose body takes 300ms to arrive.
func slowUpload() *http.Request {
	return httptest.NewRequest(http.MethodPost, "http://demo.tunnel.example.com/upload",
		&slowBody{chunks: 5, gap: 60 * time.Millisecond})
}

func TestAnUploadSlowerThanTheHeaderTimeoutIsNotCutOff(t *testing.T) {
	// LIM-004 times the tunnelled application, and an application that reads
	// the whole body before answering cannot answer any sooner than the caller
	// can upload it. Counting the upload against the timeout turned every
	// upload longer than 30s into a 504 -- measured at 32s for 2 MiB at
	// 20 KiB/s -- while the application was waiting on the caller.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respondOnEnd = replyOK(http.StatusCreated, map[string]string{}, "stored")
	muxes["demo"] = m
	dp.RespHeaderTO = 100 * time.Millisecond

	rec := serve(dp, "demo", slowUpload())
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d for an upload the application answered as soon as it arrived, want 201", rec.Code)
	}
	if got := rec.Body.String(); got != "stored" {
		t.Fatalf("body = %q", got)
	}
}

func TestTheHeaderTimeoutStartsWhenTheBodyHasBeenSent(t *testing.T) {
	// ERR-001 still holds once the application has the whole request: one that
	// never answers gets the 504, a full timeout after the last body byte went
	// into the tunnel -- not while the caller is still uploading.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	sent := make(chan time.Time, 1)
	m.respondOnEnd = func(*fakeMux, wire.Frame) { sent <- time.Now() } // and never answers
	muxes["demo"] = m
	to := 100 * time.Millisecond
	dp.RespHeaderTO = to

	rec := serve(dp, "demo", slowUpload())
	answered := time.Now()
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504", rec.Code)
	}
	select {
	case at := <-sent:
		// Half the timeout, not all of it: the end of the body is stamped by
		// a goroutine a moment after it was sent, and the Windows clock moves
		// in steps of up to 15.6ms.
		if gap := answered.Sub(at); gap < to/2 {
			t.Fatalf("504 came %s after the body was sent, want about %s", gap, to)
		}
	default:
		t.Fatal("504 was answered while the caller was still uploading the body")
	}
}

func TestAnAnswerBeforeTheUploadEndsIsNotHeldBack(t *testing.T) {
	// An application may answer without reading the body -- a 401, a
	// redirect, its own 413. Waiting for the upload to finish before looking
	// for the response would hold that answer back for the whole upload.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = replyOK(http.StatusUnauthorized, map[string]string{}, "sign in first")
	muxes["demo"] = m
	dp.RespHeaderTO = 100 * time.Millisecond

	start := time.Now()
	rec := serve(dp, "demo", slowUpload())
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want the application's 401", rec.Code)
	}
	if took := time.Since(start); took >= 300*time.Millisecond {
		t.Fatalf("the application's early answer took %s, as long as the whole upload", took)
	}
}

// --- LIM-002: streaming ---

func TestRequestBodyIsStreamedToTheClient(t *testing.T) {
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = replyOK(200, map[string]string{}, "ok")
	muxes["demo"] = m

	body := strings.Repeat("x", 96*1024) // larger than one 32 KiB chunk
	req := httptest.NewRequest(http.MethodPost, "http://demo.tunnel.example.com/upload", strings.NewReader(body))
	serve(dp, "demo", req)

	// Give the body-pump goroutine a moment to drain.
	deadline := time.Now().Add(2 * time.Second)
	var total int
	for time.Now().Before(deadline) {
		total = 0
		m.mu.Lock()
		chunks := 0
		for _, fr := range m.sent {
			if fr.T == wire.TypeBody && len(fr.Data) > 0 {
				total += len(fr.Data)
				chunks++
			}
		}
		m.mu.Unlock()
		if total >= len(body) {
			if chunks < 2 {
				t.Fatalf("body sent in %d frame(s); LIM-002 requires chunked streaming", chunks)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("streamed %d of %d body bytes", total, len(body))
}
