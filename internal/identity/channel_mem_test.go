package identity

import (
	"sync"
	"testing"
)

// channel_mem_test.go covers the credential → live channel map revocation
// closes through (ID-034), and the reasons it closes with (ID-035).

type recordingChannel struct {
	credID string
	mu     sync.Mutex
	closed []CloseReason
}

func (c *recordingChannel) CredentialID() string { return c.credID }
func (c *recordingChannel) PrincipalID() string  { return "p1" }
func (c *recordingChannel) Close(r CloseReason) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = append(c.closed, r)
}
func (c *recordingChannel) closedReasons() []CloseReason {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]CloseReason(nil), c.closed...)
}

func TestChannelMapCloseByCredentialOnlyClosesThatCredential(t *testing.T) {
	m := NewMemoryChannelMap()
	a := &recordingChannel{credID: "cred-a"}
	b := &recordingChannel{credID: "cred-b"}
	m.Register(a)
	m.Register(b)

	m.CloseByCredential("cred-a", CloseReasonRevoked)

	if got := a.closedReasons(); len(got) != 1 || got[0] != CloseReasonRevoked {
		t.Fatalf("cred-a closed = %v, want [revoked]", got)
	}
	if got := b.closedReasons(); len(got) != 0 {
		t.Fatalf("cred-b closed = %v, want none", got)
	}
}

func TestChannelMapClosesEveryChannelForOneCredential(t *testing.T) {
	// One credential may hold several channels; revocation must reach all.
	m := NewMemoryChannelMap()
	a := &recordingChannel{credID: "cred-a"}
	b := &recordingChannel{credID: "cred-a"}
	m.Register(a)
	m.Register(b)

	m.CloseByCredential("cred-a", CloseReasonRevoked)
	for i, c := range []*recordingChannel{a, b} {
		if len(c.closedReasons()) != 1 {
			t.Fatalf("channel %d not closed", i)
		}
	}
}

func TestChannelMapUnregisterStopsFurtherCloses(t *testing.T) {
	m := NewMemoryChannelMap()
	c := &recordingChannel{credID: "cred-a"}
	m.Register(c)
	m.Unregister("cred-a", c)

	m.CloseByCredential("cred-a", CloseReasonRevoked)
	if got := c.closedReasons(); len(got) != 0 {
		t.Fatalf("unregistered channel was closed: %v", got)
	}
}

func TestChannelMapUnregisterUnknownIsSafe(t *testing.T) {
	m := NewMemoryChannelMap()
	m.Unregister("absent", &recordingChannel{credID: "absent"})
}

func TestChannelMapCloseAllUsesGivenReason(t *testing.T) {
	// SC-005: graceful shutdown closes channels with a restart reason so
	// clients reconnect promptly rather than treating it as terminal.
	m := NewMemoryChannelMap()
	a := &recordingChannel{credID: "cred-a"}
	b := &recordingChannel{credID: "cred-b"}
	m.Register(a)
	m.Register(b)

	m.CloseAll(CloseReasonShutdown)
	for name, c := range map[string]*recordingChannel{"a": a, "b": b} {
		got := c.closedReasons()
		if len(got) != 1 || got[0] != CloseReasonShutdown {
			t.Fatalf("channel %s closed = %v, want [shutdown]", name, got)
		}
	}
}

func TestChannelMapCloseAllClearsRegistry(t *testing.T) {
	m := NewMemoryChannelMap()
	c := &recordingChannel{credID: "cred-a"}
	m.Register(c)
	m.CloseAll(CloseReasonShutdown)
	m.CloseByCredential("cred-a", CloseReasonRevoked)
	if got := c.closedReasons(); len(got) != 1 {
		t.Fatalf("channel closed %d times, want 1 (registry not cleared)", len(got))
	}
}

func TestChannelMapIgnoresNilRegistration(t *testing.T) {
	m := NewMemoryChannelMap()
	m.Register(nil)
	m.CloseAll(CloseReasonShutdown)
}

func TestChannelMapIsSafeUnderConcurrentUse(t *testing.T) {
	m := NewMemoryChannelMap()
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := &recordingChannel{credID: "cred"}
			m.Register(c)
			m.CloseByCredential("cred", CloseReasonRevoked)
			m.Unregister("cred", c)
		}(i)
	}
	wg.Wait()
}
