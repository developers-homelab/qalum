//go:build integration

package routing

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

func TestAChunkedBodyOverTheLimitIsCutOff(t *testing.T) {
	// No Content-Length to check up front, so the ceiling is enforced as the
	// body streams. The response may already be on its way, so the contract is
	// that the forwarding stops -- not that the status changes.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	dp.MaxRequestBody = 4 << 10
	fm := liveTunnel(t, dp, alloc, muxes)

	r := httptest.NewRequest(http.MethodPost, "http://demo.tunnel.example.com/upload",
		bytes.NewReader(bytes.Repeat([]byte("x"), 64<<10)))
	r.ContentLength = -1 // chunked: length unknown
	serve(dp, "demo", r)

	// Wait for the body pump to finish, then count what actually went out.
	deadline := time.Now().Add(2 * time.Second)
	var forwarded int
	for time.Now().Before(deadline) {
		forwarded = 0
		fm.mu.Lock()
		for _, f := range fm.sent {
			if f.T == wire.TypeBody {
				forwarded += len(f.Data)
			}
		}
		done := false
		for _, f := range fm.sent {
			if f.T == wire.TypeErr || (f.T == wire.TypeBody && f.End) {
				done = true
			}
		}
		fm.mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if forwarded > 4<<10 {
		t.Errorf("forwarded %d bytes of an unbounded chunked body against a 4KB limit", forwarded)
	}
}
