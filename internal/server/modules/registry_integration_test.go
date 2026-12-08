//go:build integration

package modules_test

import (
	"context"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/runtime"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules"
)

func TestUserRootBootsFullModuleDAGViaStartRoot(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{
		Server:  config.ServerConfig{DataDir: t.TempDir()},
		Control: config.ControlConfig{Host: "control.test"},
		Domains: []config.DomainConfig{{ID: "d0", Host: "tunnel.test", Default: true}},
	}
	fastPW := modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8}
	stack, err := foundation.Open(ctx, foundation.Options{
		Config:          cfg,
		ExtraMigrations: modules.AllMigrations(dbport.EngineSQLite),
		PasswordParams:  &fastPW,
	})
	if err != nil {
		t.Fatalf("foundation.Open: %v", err)
	}
	defer func() { _ = stack.Close() }()

	host, err := runtime.New(runtime.Options{
		DrainTimeout:   5 * time.Second,
		CleanupTimeout: 5 * time.Second,
	}, nil)
	if err != nil {
		t.Fatalf("runtime.New: %v", err)
	}

	root := modules.NewUserRoot()
	if err := runtime.StartRoot(ctx, host, foundation.NewModule(stack), root); err != nil {
		t.Fatalf("runtime.StartRoot: %v", err)
	}
	defer func() { _ = host.Stop(ctx) }()

	if !host.Ready() {
		t.Fatalf("expected runtime host Ready() == true")
	}
	c := root.Contracts
	if c.Access == nil || c.Verifier == nil || c.Settings == nil ||
		c.Exposure == nil || c.LiveTunnels == nil || c.Telemetry == nil ||
		c.Remote == nil || c.RemoteAuth == nil || c.RemoteHub == nil {
		t.Fatalf("expected all 9 bounded-context contracts resolved, got %+v", c)
	}
}
