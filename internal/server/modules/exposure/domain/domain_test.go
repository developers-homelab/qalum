package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/exposure/domain"
)

type fakeChannel struct{ credID string }

func (f fakeChannel) CredentialID() string { return f.credID }
func (f fakeChannel) Close(string)         {}

func TestHostResolverRules(t *testing.T) {
	r := domain.NewHostResolver("Control.Example.com:8443.", []contracts.Domain{
		{ID: "d1", Host: "Tunnel.Example.com", Default: true, ReservedLabels: []string{"ops"}},
	})

	if got := r.Resolve("control.example.com"); got.Kind != contracts.MatchControl {
		t.Fatalf("expected MatchControl, got %+v", got)
	}
	if got := r.Resolve("Demo.Tunnel.Example.com:443."); got.Kind != contracts.MatchTunnel || !got.Wildcard || got.Prefix != "demo" {
		t.Fatalf("expected wildcard match demo, got %+v", got)
	}
	// Multi-label wildcard must NOT match (HM-004).
	if got := r.Resolve("a.b.tunnel.example.com"); got.Kind != contracts.MatchNone {
		t.Fatalf("expected MatchNone for nested label, got %+v", got)
	}
	// Unknown host must NOT fall through (HM-007/008).
	if got := r.Resolve("other.example.org"); got.Kind != contracts.MatchNone {
		t.Fatalf("expected MatchNone for unknown host, got %+v", got)
	}
	if !r.IsReserved("www") || !r.IsReserved("ops") || !r.IsReserved("_acme") || !r.IsReserved("xn--test") {
		t.Fatalf("expected reserved labels to be rejected")
	}
	if r.IsReserved("my-app") {
		t.Fatalf("expected my-app not to be reserved")
	}
	if got := r.DefaultTunnelHost(); got != "tunnel.example.com" {
		t.Fatalf("expected default host tunnel.example.com, got %q", got)
	}
}

func TestPrefixAllocatorGraceReclaimAndQuota(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	alloc := domain.NewPrefixAllocator(
		func(p string) bool { return domain.IsReservedLabel(p, domain.DefaultReservedLabels()) },
		30*time.Second,
		false,
		func() time.Time { return now },
	)
	alloc.SetMaxPerPrincipal(2)

	res, err := alloc.Allocate("cred-1", "u-1", "MyApp", contracts.PrefixEphemeral, true)
	if err != nil {
		t.Fatalf("Allocate failed: %v", err)
	}
	if res.Allocated != "myapp" || res.Requested != "MyApp" || res.Reclaimed {
		t.Fatalf("unexpected allocation: %+v", res)
	}
	alloc.AttachChannel("myapp", "cred-1", fakeChannel{credID: "cred-1"})
	if live, exists := alloc.Serveable("myapp"); !live || !exists {
		t.Fatalf("expected serveable live=true exists=true, got %v %v", live, exists)
	}

	// Conflict with randomFallback=false sets NoSubstitute=true when client accepts fallback.
	conflict, err := alloc.Allocate("cred-2", "u-2", "myapp", contracts.PrefixEphemeral, true)
	if !errors.Is(err, contracts.ErrPrefixUnavailable) || !conflict.NoSubstitute {
		t.Fatalf("expected ErrPrefixUnavailable with NoSubstitute=true, got %+v err=%v", conflict, err)
	}

	// Release enters grace period (HM-015/HM-017).
	if grace := alloc.Release("myapp", "cred-1"); grace != 30*time.Second {
		t.Fatalf("expected 30s grace, got %v", grace)
	}
	if live, exists := alloc.Serveable("myapp"); live || !exists {
		t.Fatalf("expected grace serveable live=false exists=true, got %v %v", live, exists)
	}

	// Different credential of same principal CANNOT reclaim during grace (HM-016).
	if _, err := alloc.Allocate("cred-other", "u-1", "myapp", contracts.PrefixEphemeral, false); !errors.Is(err, contracts.ErrPrefixUnavailable) {
		t.Fatalf("expected another credential blocked during grace, got %v", err)
	}

	// Same credential reclaims inside grace (HM-016/AUD-003).
	reclaimed, err := alloc.Allocate("cred-1", "u-1", "myapp", contracts.PrefixEphemeral, false)
	if err != nil || !reclaimed.Reclaimed {
		t.Fatalf("expected reclaim, got %+v err=%v", reclaimed, err)
	}

	// Quota check (LIM-001): second prefix succeeds, third rejected with ErrTooManyTunnels.
	if _, err := alloc.Allocate("cred-1", "u-1", "app2", contracts.PrefixEphemeral, false); err != nil {
		t.Fatalf("second prefix failed: %v", err)
	}
	if _, err := alloc.Allocate("cred-1", "u-1", "app3", contracts.PrefixEphemeral, false); !errors.Is(err, contracts.ErrTooManyTunnels) {
		t.Fatalf("expected ErrTooManyTunnels, got %v", err)
	}

	// CN-055 immediate release bypasses grace.
	alloc.ReleaseImmediatelyOnClose("app2", "cred-1")
	if grace := alloc.Release("app2", "cred-1"); grace != 0 {
		t.Fatalf("expected immediate release grace=0, got %v", grace)
	}
	if live, exists := alloc.Serveable("app2"); live || exists {
		t.Fatalf("expected app2 gone immediately, got %v %v", live, exists)
	}

	// Random fallback when enabled produces <req>-<8chars> (HM-011).
	alloc.SetRandomFallback(true)
	sub, err := alloc.Allocate("cred-2", "u-2", "myapp", contracts.PrefixEphemeral, true)
	if err != nil || !strings.HasPrefix(sub.Allocated, "myapp-") || len(sub.Allocated) != len("myapp-")+8 {
		t.Fatalf("unexpected fallback allocation: %+v err=%v", sub, err)
	}

	// Grace expiration makes prefix free again.
	alloc.Release("myapp", "cred-1")
	now = now.Add(31 * time.Second)
	if live, exists := alloc.Serveable("myapp"); live || exists {
		t.Fatalf("expected expired grace to report not exists, got %v %v", live, exists)
	}
	alloc.Cleanup(now)
	if _, err := alloc.Allocate("cred-2", "u-2", "myapp", contracts.PrefixEphemeral, false); err != nil {
		t.Fatalf("expected expired prefix allocatable by another cred, got %v", err)
	}
}
