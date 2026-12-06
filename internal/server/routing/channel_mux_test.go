package routing

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

// channel_mux_test.go covers the prefix → live mux registry the data plane
// consults, and the remaining prefix-allocation and host-matching branches.

func TestChannelMuxRegistersAndResolves(t *testing.T) {
	c := NewChannelMux()
	m := newFakeMux()
	c.Set("demo", m)

	if got := c.MuxFor("demo"); got != wireMux(m) {
		t.Fatal("MuxFor did not return the registered mux")
	}
	if got := c.MuxFor("other"); got != nil {
		t.Fatal("MuxFor returned a mux for an unregistered prefix")
	}
}

func TestChannelMuxClearRemovesTheEntry(t *testing.T) {
	// When a Control Channel closes, the data plane must stop finding its mux
	// or requests would be written into a dead connection.
	c := NewChannelMux()
	c.Set("demo", newFakeMux())
	c.Clear("demo")

	if got := c.MuxFor("demo"); got != nil {
		t.Fatal("MuxFor still resolves a cleared prefix")
	}
}

func TestChannelMuxClearUnknownPrefixIsSafe(t *testing.T) {
	NewChannelMux().Clear("never-registered")
}

func TestChannelMuxReplacesOnReconnect(t *testing.T) {
	// A reconnect within the grace period reuses the prefix with a new
	// channel; the registry must point at the new one.
	c := NewChannelMux()
	first, second := newFakeMux(), newFakeMux()
	c.Set("demo", first)
	c.Set("demo", second)

	if got := c.MuxFor("demo"); got != wireMux(second) {
		t.Fatal("MuxFor returned the stale mux after a reconnect")
	}
}

func TestChannelMuxIsSafeUnderConcurrentUse(t *testing.T) {
	c := NewChannelMux()
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.Set("demo", newFakeMux())
			_ = c.MuxFor("demo")
			c.Clear("demo")
		}()
	}
	wg.Wait()
}

func TestPrefixMuxOpensAndRegistersAStream(t *testing.T) {
	var sent []wire.Frame
	var mu sync.Mutex
	wm := wire.NewMux(func(f wire.Frame) error {
		mu.Lock()
		sent = append(sent, keepFrame(f))
		mu.Unlock()
		return nil
	})
	pm := NewPrefixMux(wm)

	s, err := pm.OpenStream(context.Background(), "s-1")
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	if s.ID != "s-1" {
		t.Fatalf("stream id = %q", s.ID)
	}
	// Registered means delivered frames reach the stream.
	wm.Deliver(wire.Frame{T: wire.TypeResp, SID: "s-1", Status: 200})
	select {
	case resp := <-s.Resp():
		if resp.Status != 200 {
			t.Fatalf("status = %d", resp.Status)
		}
	default:
		t.Fatal("the opened stream was not registered with the mux")
	}
}

func TestPrefixMuxSendDelegates(t *testing.T) {
	var sent []wire.Frame
	wm := wire.NewMux(func(f wire.Frame) error {
		sent = append(sent, keepFrame(f))
		return nil
	})
	pm := NewPrefixMux(wm)

	if err := pm.Send(wire.Frame{T: wire.TypeReq, SID: "s-1"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(sent) != 1 || sent[0].SID != "s-1" {
		t.Fatalf("frames = %+v", sent)
	}
}

// --- remaining prefix-allocator branches ---

func TestChannelForReturnsTheAttachedChannel(t *testing.T) {
	a := NewPrefixAllocator(nil, time.Minute, false)
	if _, err := a.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	if got := a.ChannelFor("demo"); got != nil {
		t.Fatal("ChannelFor returned a channel before one was attached")
	}
	a.AttachChannel("demo", "cred-a", stubChannel{})
	if got := a.ChannelFor("demo"); got == nil {
		t.Fatal("ChannelFor returned nil after AttachChannel")
	}
	if got := a.ChannelFor("no-such-prefix"); got != nil {
		t.Fatal("ChannelFor returned a channel for an unknown prefix")
	}
}

func TestChannelForIgnoresAReleasedPrefix(t *testing.T) {
	// During the grace period the prefix exists but has no live channel; the
	// data plane relies on that to choose 503 over forwarding.
	a := NewPrefixAllocator(nil, time.Minute, false)
	if _, err := a.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	a.AttachChannel("demo", "cred-a", stubChannel{})
	a.Release("demo", "cred-a")

	if got := a.ChannelFor("demo"); got != nil {
		t.Fatal("ChannelFor returned a channel for a prefix in its grace period")
	}
}

func TestAttachChannelRejectsAForeignCredential(t *testing.T) {
	// Attaching another credential's channel to a prefix would hand it that
	// tunnel's traffic.
	a := NewPrefixAllocator(nil, time.Minute, false)
	if _, err := a.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	a.AttachChannel("demo", "cred-b", stubChannel{})
	if got := a.ChannelFor("demo"); got != nil {
		t.Fatal("a different credential attached its channel to the prefix")
	}
}

func TestGracePeriodDefaultsWhenUnset(t *testing.T) {
	// HM-015 names 60 seconds as the default; a zero or negative value must
	// fall back rather than releasing prefixes immediately.
	for _, grace := range []time.Duration{0, -time.Second} {
		a := NewPrefixAllocator(nil, grace, false)
		if _, err := a.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
			t.Fatalf("Allocate: %v", err)
		}
		a.Release("demo", "cred-a")
		if !a.Reclaim("demo", "cred-a") {
			t.Fatalf("grace %v: the prefix was released immediately", grace)
		}
	}
}

func TestReleaseIgnoresAForeignCredential(t *testing.T) {
	a := NewPrefixAllocator(nil, time.Minute, false)
	if _, err := a.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	a.Release("demo", "cred-b")
	if live, _ := a.Serveable("demo"); live {
		// The prefix has no channel attached, so live is false either way;
		// what matters is that it was not moved into the grace period.
	}
	if a.Reclaim("demo", "cred-a") {
		t.Fatal("a foreign credential's Release moved the prefix into grace")
	}
}

func TestReleaseUnknownPrefixIsSafe(t *testing.T) {
	NewPrefixAllocator(nil, time.Minute, false).Release("never-allocated", "cred-a")
}

func TestReclaimUnknownPrefix(t *testing.T) {
	a := NewPrefixAllocator(nil, time.Minute, false)
	if a.Reclaim("never-allocated", "cred-a") {
		t.Fatal("Reclaim succeeded for a prefix that was never allocated")
	}
}

func TestReclaimALivePrefixIsRefused(t *testing.T) {
	// Reclaim is for the grace window; a prefix that was never released is not
	// reclaimable, it is simply held.
	a := NewPrefixAllocator(nil, time.Minute, false)
	if _, err := a.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	if a.Reclaim("demo", "cred-a") {
		t.Fatal("Reclaim succeeded on a prefix that is not in its grace period")
	}
}

func TestClaimedPrefixIsUnaffectedByRelease(t *testing.T) {
	// HM-018: claimed prefixes persist independently of any Control Channel.
	a := NewPrefixAllocator(nil, time.Minute, false)
	if _, err := a.Allocate("cred-a", "p1", "demo", PrefixClaimed, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	a.Release("demo", "cred-a")

	// Still unavailable to anyone else.
	if _, err := a.Allocate("cred-b", "p2", "demo", PrefixEphemeral, false); err == nil {
		t.Fatal("a claimed prefix became allocatable after Release (HM-018)")
	}
}

func TestClaimedAllocationRejectsAnEmptyPrefix(t *testing.T) {
	a := NewPrefixAllocator(nil, time.Minute, false)
	if _, err := a.Allocate("cred-a", "p1", "", PrefixClaimed, false); err == nil {
		t.Fatal("an empty claimed prefix was accepted")
	}
}

func TestReservedPrefixIsRefused(t *testing.T) {
	// HM-006 / HM-013: reserved labels are refused, and indistinguishably from
	// taken ones.
	a := NewPrefixAllocator(func(p string) bool { return IsReserved(p, DefaultReservedLabels()) },
		time.Minute, false)
	for _, prefix := range []string{"www", "api", "admin", "_dmarc", "xn--abc"} {
		if _, err := a.Allocate("cred-a", "p1", prefix, PrefixEphemeral, false); err == nil {
			t.Errorf("reserved prefix %q was allocated", prefix)
		}
	}
}

func TestCleanupRemovesOnlyExpiredGracePrefixes(t *testing.T) {
	a := NewPrefixAllocator(nil, 10*time.Millisecond, false)
	if _, err := a.Allocate("cred-a", "p1", "expired", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	if _, err := a.Allocate("cred-b", "p2", "live", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	a.Release("expired", "cred-a")

	a.Cleanup(time.Now().Add(time.Second))

	if _, exists := a.Serveable("expired"); exists {
		t.Error("an expired grace prefix survived cleanup")
	}
	if _, exists := a.Serveable("live"); !exists {
		t.Error("cleanup removed a live prefix")
	}
}

// --- host matching branches ---

func TestLabelOfAndParentOf(t *testing.T) {
	for _, tc := range []struct{ host, domain, want string }{
		{"demo.tunnel.example.com", "tunnel.example.com", "demo"},
		{"tunnel.example.com", "tunnel.example.com", ""},
		{"other.example.com", "tunnel.example.com", ""},
		{"", "tunnel.example.com", ""},
	} {
		if got := labelOf(tc.host, tc.domain); got != tc.want {
			t.Errorf("labelOf(%q,%q) = %q, want %q", tc.host, tc.domain, got, tc.want)
		}
	}
	for host, want := range map[string]string{
		"demo.tunnel.example.com": "tunnel.example.com",
		"example.com":             "com",
		"com":                     "",
		"":                        "",
	} {
		if got := parentOf(host); got != want {
			t.Errorf("parentOf(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestLabelCount(t *testing.T) {
	for host, want := range map[string]int{
		"":                        0,
		"com":                     1,
		"example.com":             2,
		"demo.tunnel.example.com": 4,
	} {
		if got := labelCount(host); got != want {
			t.Errorf("labelCount(%q) = %d, want %d", host, got, want)
		}
	}
}

func TestIsReservedCategories(t *testing.T) {
	reserved := DefaultReservedLabels()
	for prefix, want := range map[string]bool{
		"www":       true,
		"WWW":       true, // case-insensitive
		"_dmarc":    true,
		"_anything": true, // any label beginning with _
		"xn--abc":   true, // punycode prefix
		"demo":      false,
		"":          false,
	} {
		if got := IsReserved(prefix, reserved); got != want {
			t.Errorf("IsReserved(%q) = %v, want %v", prefix, got, want)
		}
	}
}

func TestDefaultReservedLabelsCoverTheRecommendedList(t *testing.T) {
	// HM-006's RECOMMENDED defaults.
	have := map[string]bool{}
	for _, l := range DefaultReservedLabels() {
		have[l] = true
	}
	for _, want := range []string{
		"www", "api", "admin", "control", "mail", "smtp", "imap", "ftp",
		"ns", "mx", "autodiscover", "_domainkey", "_dmarc",
	} {
		if !have[want] {
			t.Errorf("DefaultReservedLabels is missing %q (HM-006)", want)
		}
	}
}
