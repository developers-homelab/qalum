//go:build integration

package server

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/routing"
	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

// --- Run ---

func TestRunBindsBothListenersAndReportsReady(t *testing.T) {
	s := serverFor(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !globalHealth.Get() {
		time.Sleep(10 * time.Millisecond)
	}
	if !globalHealth.Get() {
		cancel()
		t.Fatal("server never reported ready after binding (OBS-001)")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after context cancellation")
	}
	globalHealth.Set(false)
}

func TestRunReportsAPublicListenFailure(t *testing.T) {
	held, err := listenLocal()
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer held.Close()

	s := serverFor(t, func(c *config.Config) {
		c.Server.Listen = held.Addr().String()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.Run(ctx); err == nil {
		t.Fatal("Run succeeded with an unbindable public listener")
	}
}

func TestRunReportsAnAdminListenFailure(t *testing.T) {
	// The admin listener carries health and metrics; failing to bind it must
	// not leave a server that looks up but is unobservable.
	held, err := listenLocal()
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer held.Close()

	s := serverFor(t, func(c *config.Config) {
		c.Server.AdminListen = held.Addr().String()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.Run(ctx); err == nil {
		t.Fatal("Run succeeded with an unbindable admin listener")
	}
}

// listenLocal binds an ephemeral loopback port so a test can hold it.
func listenLocal() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }

// lockedLog collects log output written from the server's goroutines.
type lockedLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestAnAbortedTunnelResponseIsBrokenAndStillLogged(t *testing.T) {
	// ERR-006 ends a response that broke off after its headers abnormally,
	// which net/http does when the handler panics with http.ErrAbortHandler.
	// The access line (OBS-005) was written after the handler returned, so an
	// aborted request would have vanished from the log -- exactly the request
	// an operator most needs to find.
	s := serverFor(t, nil)
	var log lockedLog
	s.logger = slog.New(slog.NewTextHandler(&log, nil))

	prefixes := routing.NewPrefixAllocator(func(string) bool { return false }, time.Minute, false)
	if _, err := prefixes.Allocate("cred-a", "p1", "demo", routing.PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	prefixes.AttachChannel("demo", "cred-a", &fakeChannel{credID: "cred-a"})
	var mux *wire.Mux
	mux = wire.NewMux(func(f wire.Frame) error {
		if f.T == wire.TypeReq {
			// The application answers, sends part of its body, and breaks.
			go func() {
				mux.Deliver(wire.Frame{T: wire.TypeResp, SID: f.SID, Status: http.StatusOK, H: map[string][]string{}})
				mux.Deliver(wire.Frame{T: wire.TypeBody, SID: f.SID, Data: []byte("partial")})
				mux.Deliver(wire.Frame{T: wire.TypeErr, SID: f.SID})
			}()
		}
		return nil
	})
	channels := routing.NewChannelMux()
	channels.Set("demo", routing.NewPrefixMux(mux))
	s.SetDataPlane(&routing.DataPlane{
		Resolver: routing.NewResolver(
			routing.ControlHost{Host: "control.example.com"},
			[]routing.Domain{{ID: "default", Host: "tunnel.example.com", Default: true}},
		),
		Prefixes:     prefixes,
		MuxFor:       channels.MuxFor,
		RespHeaderTO: 5 * time.Second,
	})

	srv := httptest.NewServer(s.publicMux())
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/broken", nil)
	req.Host = "demo.tunnel.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err == nil {
		t.Fatalf("the caller read %q and a clean end; the response broke off (ERR-006)", body)
	}

	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(log.String(), "path=/broken") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(log.String(), "path=/broken") {
		t.Fatalf("the aborted request has no access line (OBS-005); log:\n%s", log.String())
	}
	// The line names the tunnel it resolved to, although the handler never
	// returned a value for it.
	for _, want := range []string{"route=tunnel", "tunnel=demo", "aborted=true"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("the aborted request's access line lacks %s (OBS-005); log:\n%s", want, log.String())
		}
	}
}
