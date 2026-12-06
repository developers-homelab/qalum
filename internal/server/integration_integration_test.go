//go:build integration

package server

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/logging"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func startServer(t *testing.T, cfg *config.Config) (*Server, string, string, func()) {
	t.Helper()
	cfg.Server.Listen = freeAddr(t)
	cfg.Server.AdminListen = freeAddr(t)
	// The debug listener's default is a fixed port (OBS-008), which parallel
	// tests would fight over. A test that set its own value keeps it.
	if cfg.Server.DebugListen == config.DefaultDebugListen {
		cfg.Server.DebugListen = freeAddr(t)
	}
	cfg.Proxy.ForwardedHeaders = false
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	s, err := New(cfg, logging.New(&logging.Options{}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- s.Run(ctx) }()
	// Give the listeners a moment to bind and flip ready.
	deadline := time.Now().Add(2 * time.Second)
	pub := "http://" + cfg.Server.Listen
	adm := "http://" + cfg.Server.AdminListen
	for time.Now().Before(deadline) {
		if resp, err := http.Get(adm + "/healthz"); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cleanup := func() {
		cancel()
		select {
		case <-errCh:
		case <-time.After(3 * time.Second):
			t.Error("server did not stop in time")
		}
	}
	return s, pub, adm, cleanup
}

func TestIntegrationHealthAndReadyOnAdminListener(t *testing.T) {
	// OBS-001 + OBS-003: health/ready on admin listener; public listener MUST
	// NOT expose them.
	cfg := config.Default()
	_, pub, adm, stop := startServer(t, cfg)
	defer stop()

	// Admin listener: /healthz → 200 ok.
	resp, err := http.Get(adm + "/healthz")
	if err != nil {
		t.Fatalf("healthz: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d, want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) == "" || !contains(string(body), "ok") {
		t.Fatalf("healthz body = %q", string(body))
	}

	// Public listener: /healthz MUST NOT be served here (OBS-003).
	resp, err = http.Get(pub + "/healthz")
	if err != nil {
		t.Fatalf("public healthz: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatal("public listener served /healthz — violates OBS-003")
	}
}

func TestIntegrationUnknownHostReturns404WithCorrelation(t *testing.T) {
	// HM-007 groundwork + OBS-004 + ERR-003 groundwork.
	cfg := config.Default()
	_, pub, _, stop := startServer(t, cfg)
	defer stop()

	req, _ := http.NewRequest(http.MethodGet, pub+"/", nil)
	req.Host = "no-such.tunnel.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (HM-007)", resp.StatusCode)
	}
	if id := resp.Header.Get("X-Qalum-Request-Id"); id == "" {
		t.Fatal("missing X-Qalum-Request-Id (OBS-004/ERR-003)")
	}
	_ = fmt.Sprintf
}
