//go:build integration

package server

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/logging"
)

func getDebug(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// OBS-008: the debug listener serves the runtime profiles, and the command
// line -- which can carry a password -- is not one of them.
func TestDebugListenerServesProfilesButNotTheCommandLine(t *testing.T) {
	cfg := config.Default()
	_, _, _, stop := startServer(t, cfg)
	defer stop()
	dbg := "http://" + cfg.Server.DebugListen

	for _, p := range []string{
		"/debug/pprof/",
		"/debug/pprof/goroutine?debug=1",
		"/debug/pprof/heap",
		"/debug/pprof/symbol",
	} {
		if code, _ := getDebug(t, dbg+p); code != http.StatusOK {
			t.Errorf("debug listener %s = %d, want 200", p, code)
		}
	}
	if _, body := getDebug(t, dbg+"/debug/pprof/goroutine?debug=1"); !strings.Contains(body, "goroutine profile") {
		t.Errorf("goroutine profile body does not look like one: %.80q", body)
	}

	code, body := getDebug(t, dbg+"/debug/pprof/cmdline")
	if code != http.StatusNotFound {
		t.Errorf("debug listener /debug/pprof/cmdline = %d, want 404 (OBS-008)", code)
	}
	if strings.Contains(body, "qalum") || strings.Contains(body, ".test") {
		t.Errorf("cmdline answer names the program: %q", body)
	}
}

// OBS-008 with CN-004 and OBS-003: profiles are on the debug listener only.
func TestProfilesAreNotServedOnTheAdminOrPublicListener(t *testing.T) {
	cfg := config.Default()
	_, pub, adm, stop := startServer(t, cfg)
	defer stop()

	for _, base := range []string{adm, pub} {
		for _, p := range []string{"/debug/pprof/", "/debug/pprof/heap", "/debug/pprof/cmdline"} {
			code, body := getDebug(t, base+p)
			if code == http.StatusOK || strings.Contains(body, "heap profile") || strings.Contains(body, "Types of profiles") {
				t.Errorf("%s%s = %d serving a profile; only the debug listener may (OBS-008)", base, p, code)
			}
		}
	}
}

func TestAnEmptyDebugListenTurnsTheDebugListenerOff(t *testing.T) {
	cfg := config.Default()
	cfg.Server.DebugListen = ""
	s, _, adm, stop := startServer(t, cfg)
	defer stop()
	if s.debug != nil {
		t.Fatal("server.debugListen \"\" still built a debug listener")
	}
	if code, _ := getDebug(t, adm+"/healthz"); code != http.StatusOK {
		t.Fatalf("healthz = %d, want 200 with the debug listener off", code)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// OBS-008: the debug listener is on by default, so an address already taken
// on the host must not stop a server that would otherwise run.
func TestADebugListenerThatCannotBindDoesNotStopTheServer(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer held.Close()

	cfg := config.Default()
	cfg.Server.Listen = freeAddr(t)
	cfg.Server.AdminListen = freeAddr(t)
	cfg.Server.DebugListen = held.Addr().String()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	logs := &syncBuffer{}
	s, err := New(cfg, logging.New(&logging.Options{Output: logs}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- s.Run(ctx) }()

	adm := "http://" + cfg.Server.AdminListen
	deadline := time.Now().Add(3 * time.Second)
	up := false
	for time.Now().Before(deadline) && !up {
		select {
		case err := <-errCh:
			t.Fatalf("Run returned while the debug address was taken: %v", err)
		default:
		}
		if resp, err := http.Get(adm + "/readyz"); err == nil {
			up = resp.StatusCode == http.StatusOK
			_ = resp.Body.Close()
		}
		if !up {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !up {
		t.Fatal("server never became ready with the debug address taken")
	}
	if !strings.Contains(logs.String(), "debug listener not started") {
		t.Errorf("no warning that the debug listener did not start; log:\n%s", logs.String())
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Errorf("Run = %v, want a clean stop", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not stop in time")
	}
}
