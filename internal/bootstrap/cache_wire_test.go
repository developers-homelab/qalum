//go:build integration

package bootstrap

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server"
)

func TestWithoutACacheTheLoginStateIsInThisProcess(t *testing.T) {
	d, _ := wireFor(t, testConfig(t))
	if d.Cache != nil {
		t.Fatal("Deps.Cache is set although cache.url is empty")
	}
}

func TestAConfiguredCacheThatDoesNotAnswerStopsTheServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	cfg := testConfig(t)
	cfg.Cache.URL = "redis://qalum:hunter2@" + addr + "/0"
	srv, err := server.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	d, err := Wire(context.Background(), cfg, srv, "test")
	if err == nil {
		_ = d.Close()
		t.Fatal("Wire succeeded with a cache that does not answer; the server would have come up with its login state somewhere else")
	}
	if !strings.Contains(err.Error(), "cache.url") {
		t.Errorf("err = %v, want it to name cache.url", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("err = %v, echoes the password", err)
	}
}

func TestTwoServersSharingACacheShareTheirChallenges(t *testing.T) {
	url := os.Getenv("QALUM_TEST_REDIS_URL")
	if url == "" {
		t.Skip("QALUM_TEST_REDIS_URL is not set")
	}
	wire := func() *Deps {
		cfg := testConfig(t)
		cfg.Server.DataDir = t.TempDir()
		cfg.Cache.URL = url
		d, _ := wireFor(t, cfg)
		if d.Cache == nil {
			t.Fatal("Deps.Cache is nil although cache.url is set")
		}
		return d
	}
	a, b := wire(), wire()
	ctx := context.Background()
	nonce, _ := identity.NewChallenge()
	now := time.Now().UTC()
	if err := a.TunnelAuth.Challenges.Issue(ctx, "dk-shared", nonce, now.Add(time.Minute)); err != nil {
		t.Fatalf("Issue on A: %v", err)
	}
	spent, err := b.TunnelAuth.Challenges.Consume(ctx, "dk-shared", nonce, now)
	if err != nil || !spent {
		t.Fatalf("Consume on B = %v, %v; a challenge issued by one instance must be spendable at another", spent, err)
	}
	if again, _ := a.TunnelAuth.Challenges.Consume(ctx, "dk-shared", nonce, now); again {
		t.Fatal("the challenge B spent was spendable again at A")
	}
}
