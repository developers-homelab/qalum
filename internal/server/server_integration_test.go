//go:build integration

package server

import (
	"context"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/logging"
)

func TestRunBindsAndShutsDown(t *testing.T) {
	// Integration-ish: actual listeners with ephemeral ports.
	cfg := config.Default()
	cfg.Server.Listen = "127.0.0.1:0"
	cfg.Server.AdminListen = "127.0.0.1:0"
	cfg.Proxy.ForwardedHeaders = false
	_ = cfg.Validate()
	s, err := New(cfg, logging.New(&logging.Options{}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	go func() {
		time.Sleep(20 * time.Millisecond)
		globalHealth.Set(true)
		close(started)
		cancel()
	}()
	<-started
	err = s.Run(ctx)
	if err != nil && err.Error() != "" && !contains(err.Error(), "closed") {
		t.Logf("Run returned: %v", err)
	}
	// just ensure it returned without hanging; Run shuts down both servers.
	globalHealth.Set(false)
}
