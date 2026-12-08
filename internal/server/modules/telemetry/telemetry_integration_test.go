//go:build integration

package telemetry_test

import (
	"context"
	"testing"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/exposure"
	exposurecontracts "github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/telemetry"
	"github.com/developers-homelab/qalum/internal/server/modules/telemetry/contracts"
)

type stubChannel struct{ credID string }

func (s stubChannel) CredentialID() string { return s.credID }
func (s stubChannel) Close(string)         {}

func TestTelemetryProjectionReclaimPagingAndAccountDeletePreservation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)

	cfg := &config.Config{
		Server:  config.ServerConfig{DataDir: t.TempDir()},
		Control: config.ControlConfig{Host: "control.test"},
		Domains: []config.DomainConfig{{ID: "d1", Host: "tunnel.test", Default: true}},
		Tunnels: config.TunnelsConfig{GracePeriod: 30 * time.Second},
	}

	stack, err := foundation.Open(ctx, foundation.Options{
		Config: cfg,
		Clock:  func() time.Time { return now },
		ExtraMigrations: []foundation.MigrationSource{
			access.MigrationSource(dbport.EngineSQLite),
			telemetry.MigrationSource(dbport.EngineSQLite),
		},
		PasswordParams: &modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
	})
	if err != nil {
		t.Fatalf("foundation.Open: %v", err)
	}
	defer func() { _ = stack.Close() }()

	accSvc, verifier, settingsSvc, err := access.WireDirect(stack)
	if err != nil {
		t.Fatalf("access.WireDirect: %v", err)
	}
	expPort, _ := exposure.WireDirect(stack, verifier, settingsSvc)
	ledger := telemetry.WireDirect(stack)

	admin, err := accSvc.SeedAdminOffline(ctx, "admin", "AdminPass1234!", "Admin User")
	if err != nil {
		t.Fatalf("SeedAdminOffline: %v", err)
	}
	bob, err := accSvc.CreateAccount(ctx, admin.ID, accesscontracts.CreateAccountRequest{
		Username:    "bob",
		DisplayName: "Bob Builder",
		Password:    "BobPass123456!",
		Roles:       []string{foundation.RoleUser},
	})
	if err != nil {
		t.Fatalf("CreateAccount bob: %v", err)
	}

	// 1. Open -> close -> reclaim updates the SAME session row (AUD-003).
	open1, err := expPort.OpenTunnel(ctx, exposurecontracts.OpenTunnelRequest{
		PrincipalID:          bob.ID,
		PrincipalLabel:       bob.DisplayName,
		CredentialID:         "cred-bob-1",
		RequestedPrefix:      "webapp",
		Mode:                 exposurecontracts.PrefixEphemeral,
		ClientAddress:        "203.0.113.10",
		ClientAddressTrusted: true,
		Channel:              stubChannel{credID: "cred-bob-1"},
	})
	if err != nil {
		t.Fatalf("OpenTunnel 1: %v", err)
	}
	row1, err := ledger.GetSession(ctx, open1.SessionID)
	if err != nil {
		t.Fatalf("GetSession 1: %v", err)
	}
	if row1.EndedAt != nil || row1.PrincipalLabelSnapshot != "Bob Builder" || !row1.ClientAddressTrusted {
		t.Fatalf("unexpected open session row: %+v", row1)
	}

	now = now.Add(5 * time.Second)
	expPort.CloseTunnel(ctx, exposurecontracts.CloseTunnelRequest{
		SessionID:      open1.SessionID,
		PrincipalID:    bob.ID,
		CredentialID:   "cred-bob-1",
		Prefix:         open1.Allocation.Allocated,
		FallbackReason: "client_disconnected",
		BytesIn:        500,
		BytesOut:       1500,
		Requests:       7,
	})
	rowClosed, err := ledger.GetSession(ctx, open1.SessionID)
	if err != nil || rowClosed.EndedAt == nil || rowClosed.EndReason != "client_disconnected" || rowClosed.RequestCount != 7 {
		t.Fatalf("unexpected closed session row: %+v err=%v", rowClosed, err)
	}

	now = now.Add(5 * time.Second)
	openReclaim, err := expPort.OpenTunnel(ctx, exposurecontracts.OpenTunnelRequest{
		PrincipalID:     bob.ID,
		PrincipalLabel:  bob.DisplayName,
		CredentialID:    "cred-bob-1",
		RequestedPrefix: "webapp",
		Mode:            exposurecontracts.PrefixEphemeral,
		Channel:         stubChannel{credID: "cred-bob-1"},
	})
	if err != nil || openReclaim.SessionID != open1.SessionID {
		t.Fatalf("expected reclaim same session id, got %+v err=%v", openReclaim, err)
	}
	rowReclaimed, err := ledger.GetSession(ctx, open1.SessionID)
	if err != nil || rowReclaimed.EndedAt != nil || rowReclaimed.EndReason != "" || rowReclaimed.RequestCount != 7 {
		t.Fatalf("expected reopened session preserving counters, got %+v err=%v", rowReclaimed, err)
	}

	// 2. Open a second session and verify keyset paging + orphan reconciliation (AUD-002).
	now = now.Add(10 * time.Second)
	open2, err := expPort.OpenTunnel(ctx, exposurecontracts.OpenTunnelRequest{
		PrincipalID:     bob.ID,
		PrincipalLabel:  bob.DisplayName,
		CredentialID:    "cred-bob-2",
		RequestedPrefix: "api2",
		Mode:            exposurecontracts.PrefixEphemeral,
		Channel:         stubChannel{credID: "cred-bob-2"},
	})
	if err != nil {
		t.Fatalf("OpenTunnel 2: %v", err)
	}

	page1, err := ledger.ListSessions(ctx, contracts.SessionFilter{PrincipalID: bob.ID, Limit: 1})
	if err != nil || len(page1.Sessions) != 1 || page1.Sessions[0].ID != open2.SessionID || page1.NextCursor == "" {
		t.Fatalf("unexpected page1: %+v err=%v", page1, err)
	}
	page2, err := ledger.ListSessions(ctx, contracts.SessionFilter{PrincipalID: bob.ID, Limit: 1, Cursor: page1.NextCursor})
	if err != nil || len(page2.Sessions) != 1 || page2.Sessions[0].ID != open1.SessionID || page2.NextCursor != "" {
		t.Fatalf("unexpected page2: %+v err=%v", page2, err)
	}

	// Reconcile open rows as unclean shutdown.
	now = now.Add(1 * time.Minute)
	if err := ledger.ReconcileOpenSessions(ctx, "server_unclean_stop"); err != nil {
		t.Fatalf("ReconcileOpenSessions: %v", err)
	}
	openList, err := ledger.ListSessions(ctx, contracts.SessionFilter{OpenOnly: true})
	if err != nil || len(openList.Sessions) != 0 {
		t.Fatalf("expected 0 open sessions after reconcile, got %+v err=%v", openList, err)
	}

	// 3. Delete bob's account: session history & principal_label_snapshot MUST survive (ID-016 / AUD-012).
	if err := accSvc.DeleteAccount(ctx, admin.ID, bob.ID); err != nil {
		t.Fatalf("DeleteAccount bob: %v", err)
	}
	cnt, err := ledger.CountSessionsByPrincipal(ctx, bob.ID)
	if err != nil || cnt != 2 {
		t.Fatalf("expected 2 preserved sessions after account delete, got %d err=%v", cnt, err)
	}
	afterDel, err := ledger.GetSession(ctx, open1.SessionID)
	if err != nil || afterDel.PrincipalLabelSnapshot != "Bob Builder" {
		t.Fatalf("expected preserved snapshot 'Bob Builder', got %+v err=%v", afterDel, err)
	}

	// 4. Prune closed sessions older than cutoff (AUD-014).
	pruned, err := ledger.PruneBefore(ctx, now.Add(time.Second))
	if err != nil || pruned != 2 {
		t.Fatalf("expected 2 pruned sessions, got %d err=%v", pruned, err)
	}
}
