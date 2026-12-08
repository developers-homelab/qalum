//go:build integration

package remote_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"sync"
	"testing"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/remote"
	"github.com/developers-homelab/qalum/internal/server/modules/remote/contracts"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

type spyRemoteHandle struct {
	mu       sync.Mutex
	sent     []protocol.RemoteMessage
	revoked  []string
	refused  []string
	replaced int
}

func (h *spyRemoteHandle) Send(msg protocol.RemoteMessage) error {
	h.mu.Lock()
	h.sent = append(h.sent, msg)
	h.mu.Unlock()
	return nil
}
func (h *spyRemoteHandle) Revoke(reason string) {
	h.mu.Lock()
	h.revoked = append(h.revoked, reason)
	h.mu.Unlock()
}
func (h *spyRemoteHandle) Refuse(reason string) {
	h.mu.Lock()
	h.refused = append(h.refused, reason)
	h.mu.Unlock()
}
func (h *spyRemoteHandle) Replace() {
	h.mu.Lock()
	h.replaced++
	h.mu.Unlock()
}
func (h *spyRemoteHandle) CloseGoingAway(string) {}

func TestRemotePairingCommandAndEventRevocation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 14, 0, 0, 0, time.UTC)

	cfg := &config.Config{
		Server:  config.ServerConfig{DataDir: t.TempDir()},
		Control: config.ControlConfig{Host: "control.test"},
		Domains: []config.DomainConfig{{ID: "d1", Host: "tunnel.test", Default: true}},
	}

	stack, err := foundation.Open(ctx, foundation.Options{
		Config: cfg,
		Clock:  func() time.Time { return now },
		ExtraMigrations: []foundation.MigrationSource{
			access.MigrationSource(dbport.EngineSQLite),
			remote.MigrationSource(dbport.EngineSQLite),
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
	pairingSvc, remoteAuth, hub, err := remote.WireDirect(stack, accSvc, verifier, settingsSvc)
	if err != nil {
		t.Fatalf("remote.WireDirect: %v", err)
	}

	admin, err := accSvc.SeedAdminOffline(ctx, "admin", "AdminPass1234!", "Admin User")
	if err != nil {
		t.Fatalf("SeedAdminOffline: %v", err)
	}
	alice, err := accSvc.CreateAccount(ctx, admin.ID, accesscontracts.CreateAccountRequest{
		Username:    "alice",
		DisplayName: "Alice",
		Password:    "AlicePass1234!",
		Roles:       []string{foundation.RoleUser},
	})
	if err != nil {
		t.Fatalf("CreateAccount alice: %v", err)
	}

	// Import a device key for alice.
	devPub, _, _ := ed25519.GenerateKey(rand.Reader)
	dk, err := accSvc.ImportDeviceKey(ctx, alice.ID, accesscontracts.ImportDeviceKeyRequest{
		PublicKey: devPub,
		Hostname:  "alice-laptop",
		Label:     "laptop",
	})
	if err != nil {
		t.Fatalf("ImportDeviceKey: %v", err)
	}

	// 1. Default policy is deny (RM-001): StartPairing must fail with ErrRemoteNotAllowed.
	remPub, remPriv, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := pairingSvc.StartPairing(ctx, alice.ID, dk.ID, remPub, "alice-laptop"); !errors.Is(err, contracts.ErrRemoteNotAllowed) {
		t.Fatalf("expected ErrRemoteNotAllowed under default deny, got %v", err)
	}

	// 2. Allow system default -> StartPairing -> ConfirmPairing (RM-010/RM-011).
	if _, _, err := pairingSvc.SetDefaultAccess(ctx, admin.ID, contracts.RemoteAllow); err != nil {
		t.Fatalf("SetDefaultAccess allow: %v", err)
	}
	started, err := pairingSvc.StartPairing(ctx, alice.ID, dk.ID, remPub, "alice-laptop")
	if err != nil || started.Code == "" || started.Device.PairingVersion != 1 {
		t.Fatalf("StartPairing: %+v err=%v", started, err)
	}
	// Wrong code increments attempts without activating.
	if _, err := pairingSvc.ConfirmPairing(ctx, alice.ID, started.Device.ID, "0000-0000"); !errors.Is(err, contracts.ErrRemoteCodeMismatch) {
		t.Fatalf("expected ErrRemoteCodeMismatch, got %v", err)
	}
	active, err := pairingSvc.ConfirmPairing(ctx, alice.ID, started.Device.ID, started.Code)
	if err != nil || active.Status != contracts.RemoteActive {
		t.Fatalf("ConfirmPairing: %+v err=%v", active, err)
	}

	// 3. Challenge + AuthenticateRemote (single-use nonce + Ed25519 signature, RM-020).
	nonce, _, err := remoteAuth.IssueRemoteChallenge(ctx, active.ID)
	if err != nil {
		t.Fatalf("IssueRemoteChallenge: %v", err)
	}
	sig := protocol.SignRemoteChallenge(remPriv, protocol.Audience(cfg.Control.Host), active.ID, nonce)
	authed, err := remoteAuth.AuthenticateRemote(ctx, active.ID, nonce, sig)
	if err != nil || authed.ID != active.ID {
		t.Fatalf("AuthenticateRemote: %+v err=%v", authed, err)
	}
	// Replay same nonce must fail with ErrUnknownChallenge.
	if _, err := remoteAuth.AuthenticateRemote(ctx, active.ID, nonce, sig); !errors.Is(err, contracts.ErrUnknownChallenge) {
		t.Fatalf("expected ErrUnknownChallenge on replay, got %v", err)
	}

	// 4. Attach live channel -> Snapshot with Generation echo (RM-030) -> Signed Command (RM-040) -> Result (RM-042).
	handle := &spyRemoteHandle{}
	gen := hub.Attach(active.ID, alice.ID, active.PairingVersion, handle)

	// Stale generation snapshot rejected.
	if out := hub.ApplySnapshot(active.ID, gen, protocol.RemoteMessage{
		T: protocol.RemoteSnapshot, Generation: gen + 99, Seq: 1,
	}, true); out != contracts.SnapshotStale {
		t.Fatalf("expected stale snapshot for wrong generation, got %v", out)
	}
	// Valid snapshot accepted.
	if out := hub.ApplySnapshot(active.ID, gen, protocol.RemoteMessage{
		T:          protocol.RemoteSnapshot,
		Generation: gen,
		Seq:        1,
		Connections: []protocol.RemoteConnection{
			{ID: "c1", Name: "web", Scope: protocol.RemoteScopeGlobal, Version: "v1", Target: "127.0.0.1:8080", State: protocol.RemoteStateClosed},
		},
	}, true); out != contracts.SnapshotTaken {
		t.Fatalf("expected SnapshotTaken, got %v", out)
	}

	op, err := hub.Command(ctx, contracts.RemoteCommand{
		DeviceID:      active.ID,
		OwnerID:       alice.ID,
		OperatorID:    alice.ID,
		OpID:          "op-1",
		Action:        protocol.RemoteOpen,
		ConnectionID:  "c1",
		ConfigVersion: "v1",
	})
	if err != nil || op.State != contracts.RemoteOpPending {
		t.Fatalf("Command: %+v err=%v", op, err)
	}
	handle.mu.Lock()
	if len(handle.sent) != 1 || !protocol.VerifyCommand(pairingSvc.ServerPublicKey(), protocol.Audience(cfg.Control.Host), handle.sent[0]) {
		t.Fatalf("expected signed command verifiable by ServerPublicKey, got %+v", handle.sent)
	}
	handle.mu.Unlock()

	settled, ok := hub.ApplyResult(active.ID, gen, protocol.RemoteMessage{
		T:         protocol.RemoteResult,
		OpID:      "op-1",
		OK:        true,
		PublicURL: "https://web.tunnel.test",
	})
	if !ok || settled.State != contracts.RemoteOpDone || settled.PublicURL != "https://web.tunnel.test" {
		t.Fatalf("ApplyResult: %+v ok=%v", settled, ok)
	}

	// 5. Revoking the underlying device key in access auto-revokes the Remote pairing and kicks the channel (RM-013)!
	if _, err := accSvc.RevokeDeviceKey(ctx, alice.ID, alice.ID, dk.ID, "lost laptop"); err != nil {
		t.Fatalf("RevokeDeviceKey: %v", err)
	}
	reloaded, err := pairingSvc.Device(ctx, active.ID)
	if err != nil || reloaded.Status != contracts.RemoteRevoked || reloaded.RevokeReason != contracts.RemoteReasonDeviceKeyRevoked {
		t.Fatalf("expected auto-revoked pairing on device key revoke, got %+v err=%v", reloaded, err)
	}
	handle.mu.Lock()
	if len(handle.revoked) != 1 || handle.revoked[0] != contracts.RemoteReasonDeviceKeyRevoked {
		t.Fatalf("expected live channel revoked with %q, got %v", contracts.RemoteReasonDeviceKeyRevoked, handle.revoked)
	}
	handle.mu.Unlock()
}
