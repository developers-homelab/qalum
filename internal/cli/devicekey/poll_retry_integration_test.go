//go:build integration

package devicekey

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// pollServer answers each poll from a script: an HTTP status to send, or 0 to
// drop the connection without answering, the way a restarting server does.
type pollServer struct {
	mu     sync.Mutex
	script []int
}

func (p *pollServer) next() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.script) == 0 {
		return http.StatusOK
	}
	s := p.script[0]
	p.script = p.script[1:]
	return s
}

func newPollServer(t *testing.T, script ...int) *httptest.Server {
	t.Helper()
	ps := &pollServer{script: script}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch s := ps.next(); s {
		case 0:
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		case http.StatusOK:
			_, _ = w.Write([]byte(`{"status":"approved","key_id":"k-1"}`))
		default:
			w.WriteHeader(s)
			_, _ = w.Write([]byte(`{"error":"unavailable","code":503,"message":"the server cannot reach a service it needs; try again shortly"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPollingWaitsOutAServerThatIsRestarting(t *testing.T) {
	// A server restarting drops the connection; one whose cache is down
	// answers 503. Neither is an answer about the login, so polling waits
	// them out instead of ending the login with exit 3.
	srv := newPollServer(t, 0, http.StatusServiceUnavailable)
	var out bytes.Buffer
	c := &Client{HTTP: srv.Client(), Host: srv.URL, Out: &out}
	keyID, err := c.Poll(context.Background(), &Registration{Handle: "h", PollIntervalSec: 0, ExpiresInSec: 60})
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if keyID != "k-1" {
		t.Fatalf("key id = %q", keyID)
	}
	if n := strings.Count(out.String(), "still waiting"); n != 1 {
		t.Errorf("printed the retry notice %d times, want once:\n%s", n, out.String())
	}
}

func TestARegistrationTheServerNoLongerHasIsGone(t *testing.T) {
	// A memory-mode restart forgets every registration; polling it is a 404,
	// and the advice is to run login again -- not a raw "no such registration".
	srv := newPollServer(t, http.StatusNotFound)
	c := &Client{HTTP: srv.Client(), Host: srv.URL, Out: &bytes.Buffer{}}
	_, err := c.Poll(context.Background(), &Registration{Handle: "h", ExpiresInSec: 60})
	if !errors.Is(err, ErrGone) {
		t.Fatalf("Poll = %v, want ErrGone", err)
	}
}
