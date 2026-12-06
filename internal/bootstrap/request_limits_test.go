//go:build integration

package bootstrap

import (
	"fmt"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
)

// request_limits_test.go is the LIM-001 regression for the two limits the
// specification gives exact status codes for.
//
// Three of the five limits LIM-001 names were declared in the configuration
// schema and read by nothing: maxHeaderBytes, maxRequestBody and
// maxStreamsPerTunnel. A deployment could set any of them, the server would
// start, and nothing would happen. maxRequestBody is the one that matters
// most, because what it bounds is what reaches somebody's laptop: a 40MiB body
// against a 32MiB limit arrived at the local service whole.
//
// These drive the real listener. A unit test on the handler would not have
// caught maxHeaderBytes at all, because that limit lives on http.Server and is
// applied before any handler runs.

// rawRequest writes a request byte for byte and returns the status line, so a
// header block larger than the limit can be sent without net/http refusing to
// build it on the client side.
func rawRequest(t *testing.T, addr, req string) string {
	t.Helper()
	c := dialTimeout(t, addr)
	defer c.Close()
	if _, err := c.Write([]byte(req)); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 256)
	n, _ := c.Read(buf)
	line := string(buf[:n])
	if i := strings.Index(line, "\r\n"); i >= 0 {
		line = line[:i]
	}
	return line
}

func TestAHeaderBlockOverTheConfiguredLimitIsRefused(t *testing.T) {
	const limit = 8 << 10
	ls := startServer(t, func(cfg *config.Config) {
		cfg.Limits.MaxHeaderBytes = limit
	})

	// Comfortably over the configured ceiling and comfortably under net/http's
	// own 1MB default, so a pass here cannot be net/http's doing.
	big := strings.Repeat("a", 64<<10)
	req := fmt.Sprintf("GET / HTTP/1.1\r\nHost: control.example.com\r\nX-Big: %s\r\n\r\n", big)
	status := rawRequest(t, ls.addr(), req)
	if !strings.Contains(status, "431") {
		t.Errorf("a %d-byte header against maxHeaderBytes=%d got %q, want 431 (LIM-001, ERR table)",
			len(big), limit, status)
	}
}

func TestAHeaderBlockUnderTheLimitIsStillServed(t *testing.T) {
	ls := startServer(t, func(cfg *config.Config) {
		cfg.Limits.MaxHeaderBytes = 64 << 10
	})
	req := fmt.Sprintf("GET /v1/auth/device/methods HTTP/1.1\r\nHost: control.example.com\r\nX-Small: %s\r\n\r\n",
		strings.Repeat("a", 1<<10))
	status := rawRequest(t, ls.addr(), req)
	if strings.Contains(status, "431") {
		t.Errorf("a 1KB header against a 64KB limit was refused: %q", status)
	}
}

// The request-body limit is enforced past routing, where a live tunnel exists
// to forward to; an unknown prefix is 404 (HM-007) and no body goes anywhere.
// That behaviour is covered in internal/server/routing. What belongs here is
// the wiring: the configured value has to reach the data plane, which is the
// exact step that was missing.
func TestTheConfiguredBodyLimitReachesTheDataPlane(t *testing.T) {
	const limit = 7 << 10
	ls := startServer(t, func(cfg *config.Config) {
		cfg.Limits.MaxRequestBody = limit
	})
	if ls.deps == nil || ls.deps.DataPlane == nil {
		t.Fatal("no data plane wired")
	}
	if got := ls.deps.DataPlane.MaxRequestBody; got != limit {
		t.Errorf("DataPlane.MaxRequestBody = %d, want %d -- the configured value is not read", got, limit)
	}
}
