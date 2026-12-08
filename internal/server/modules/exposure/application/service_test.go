package application_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/exposure/application"
	"github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

type spyChannel struct {
	credID string
	mu     sync.Mutex
	closed []string
}

func (c *spyChannel) CredentialID() string { return c.credID }
func (c *spyChannel) Close(reason string) {
	c.mu.Lock()
	c.closed = append(c.closed, reason)
	c.mu.Unlock()
}
func (c *spyChannel) closedReasons() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.closed...)
}

type staticCounters struct{ in, out, req int64 }

func (c staticCounters) Counters() (int64, int64, int64) { return c.in, c.out, c.req }

type fakeVerifier struct {
	perms map[string]map[string]bool
}

func (v fakeVerifier) VerifyAPIKey(context.Context, string) (accesscontracts.TunnelPrincipal, error) {
	return accesscontracts.TunnelPrincipal{}, nil
}
func (v fakeVerifier) VerifyDeviceKeyChallenge(context.Context, accesscontracts.SignedRequest) (accesscontracts.TunnelPrincipal, error) {
	return accesscontracts.TunnelPrincipal{}, nil
}
func (v fakeVerifier) VerifyDeviceKeyHTTPRequest(context.Context, accesscontracts.SignedRequest) (accesscontracts.TunnelPrincipal, accesscontracts.Account, error) {
	return accesscontracts.TunnelPrincipal{}, accesscontracts.Account{}, nil
}
func (v fakeVerifier) VerifyOwnerActive(context.Context, string) (accesscontracts.Account, error) {
	return accesscontracts.Account{}, nil
}
func (v fakeVerifier) PermissionsOf(_ context.Context, principalID string) (map[string]bool, error) {
	return v.perms[principalID], nil
}
func (v fakeVerifier) GetDeviceKey(context.Context, string) (accesscontracts.DeviceKey, error) {
	return accesscontracts.DeviceKey{}, nil
}

func TestExposureLifecycleReclaimAndEventDisconnect(t *testing.T) {
	bus := foundation.NewEventBus()
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	var opened []contracts.TunnelOpenedEvent
	var closed []contracts.TunnelClosedEvent
	foundation.Subscribe(bus, func(_ context.Context, ev contracts.TunnelOpenedEvent) {
		opened = append(opened, ev)
	})
	foundation.Subscribe(bus, func(_ context.Context, ev contracts.TunnelClosedEvent) {
		closed = append(closed, ev)
	})

	svc := application.NewInMemoryService(application.Options{
		ControlHost: "control.test",
		Domains: []contracts.Domain{
			{ID: "d1", Host: "tunnel.test", Default: true},
		},
		GracePeriod: 30 * time.Second,
		Clock:       func() time.Time { return now },
		Events:      bus,
		Verifier: fakeVerifier{
			perms: map[string]map[string]bool{
				"u-owner": {foundation.PermTunnelsClose: true},
				"u-other": {foundation.PermTunnelsClose: true},
				"u-ops":   {foundation.PermTunnelsCloseAny: true},
			},
		},
	})

	watchCh, stopWatch := svc.Watch()
	defer stopWatch()

	ch1 := &spyChannel{credID: "cred-1"}
	res1, err := svc.OpenTunnel(context.Background(), contracts.OpenTunnelRequest{
		PrincipalID:     "u-owner",
		PrincipalLabel:  "Alice",
		CredentialID:    "cred-1",
		CredentialLabel: "laptop",
		RequestedPrefix: "demo",
		Mode:            contracts.PrefixEphemeral,
		Counters:        staticCounters{in: 120, out: 340, req: 5},
		Channel:         ch1,
	})
	if err != nil {
		t.Fatalf("OpenTunnel failed: %v", err)
	}
	if res1.PublicHost != "demo.tunnel.test" || len(opened) != 1 || opened[0].Reclaimed {
		t.Fatalf("unexpected open result=%+v opened=%+v", res1, opened)
	}
	select {
	case p := <-watchCh:
		if p != "u-owner" {
			t.Fatalf("expected watch notice u-owner, got %q", p)
		}
	default:
		t.Fatalf("expected immediate watch notice")
	}

	// Verify live snapshots and counters.
	live, ok := svc.Get(res1.SessionID)
	if !ok || live.BytesIn != 120 || live.BytesOut != 340 || live.Requests != 5 {
		t.Fatalf("unexpected live snapshot: %+v ok=%v", live, ok)
	}
	if !svc.HasChannelFor("cred-1") || svc.CountByPrincipal("u-owner") != 1 {
		t.Fatalf("expected live counts for cred-1 and u-owner")
	}

	// Non-owner without close_any cannot force-disconnect.
	if _, err := svc.ForceDisconnect(context.Background(), "u-other", res1.SessionID); !errors.Is(err, contracts.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-owner, got %v", err)
	}

	// Normal disconnect enters grace period and allows reclaim with SAME SessionID (AUD-003).
	effReason := svc.CloseTunnel(context.Background(), contracts.CloseTunnelRequest{
		SessionID:      res1.SessionID,
		PrincipalID:    "u-owner",
		CredentialID:   "cred-1",
		Prefix:         res1.Allocation.Allocated,
		FallbackReason: "client_disconnected",
		BytesIn:        120,
		BytesOut:       340,
		Requests:       5,
	})
	if effReason != "client_disconnected" || len(closed) != 1 || closed[0].GracePeriod != 30*time.Second {
		t.Fatalf("unexpected close outcome reason=%q closed=%+v", effReason, closed)
	}

	ch2 := &spyChannel{credID: "cred-1"}
	res2, err := svc.OpenTunnel(context.Background(), contracts.OpenTunnelRequest{
		PrincipalID:     "u-owner",
		PrincipalLabel:  "Alice",
		CredentialID:    "cred-1",
		RequestedPrefix: "demo",
		Mode:            contracts.PrefixEphemeral,
		Channel:         ch2,
	})
	if err != nil {
		t.Fatalf("reclaim OpenTunnel failed: %v", err)
	}
	if res2.SessionID != res1.SessionID || !res2.Allocation.Reclaimed {
		t.Fatalf("expected same session ID on reclaim: %q vs %q reclaimed=%v", res2.SessionID, res1.SessionID, res2.Allocation.Reclaimed)
	}

	// Force disconnect by operator with close_any marks closed_by_admin, closes wire, and skips grace (CN-055).
	if _, err := svc.ForceDisconnect(context.Background(), "u-ops", res2.SessionID); err != nil {
		t.Fatalf("ForceDisconnect by operator failed: %v", err)
	}
	if reasons := ch2.closedReasons(); len(reasons) != 1 || reasons[0] != protocol.CloseReasonClosedByOwner {
		t.Fatalf("expected wire close reason %q, got %v", protocol.CloseReasonClosedByOwner, reasons)
	}
	effReason = svc.CloseTunnel(context.Background(), contracts.CloseTunnelRequest{
		SessionID:      res2.SessionID,
		PrincipalID:    "u-owner",
		CredentialID:   "cred-1",
		Prefix:         res2.Allocation.Allocated,
		FallbackReason: "client_disconnected",
	})
	if effReason != "closed_by_admin" {
		t.Fatalf("expected recorded reason closed_by_admin, got %q", effReason)
	}
	if live, exists := svc.Serveable("demo"); live || exists {
		t.Fatalf("expected CN-055 immediate release without grace, got live=%v exists=%v", live, exists)
	}

	// EventBus revocation immediately disconnects live channels (ID-034 / ID-057).
	ch3 := &spyChannel{credID: "cred-rev"}
	res3, err := svc.OpenTunnel(context.Background(), contracts.OpenTunnelRequest{
		PrincipalID:     "u-owner",
		CredentialID:    "cred-rev",
		RequestedPrefix: "revapp",
		Mode:            contracts.PrefixEphemeral,
		Channel:         ch3,
	})
	if err != nil {
		t.Fatalf("OpenTunnel ch3 failed: %v", err)
	}
	foundation.Publish(bus, context.Background(), accesscontracts.KeyRevokedEvent{
		PrincipalID: "u-owner",
		KeyID:       "cred-rev",
		Kind:        "api_key",
	})
	if reasons := ch3.closedReasons(); len(reasons) != 1 || reasons[0] != protocol.CloseReasonRevoked {
		t.Fatalf("expected revoked close reason, got %v", reasons)
	}
	if got := svc.ClosingReason(res3.SessionID); got != "credential_revoked" {
		t.Fatalf("expected closing reason credential_revoked, got %q", got)
	}
}
