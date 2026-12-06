package server

import (
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// live_test.go covers the live registry on its own. The registry with a real
// tunnel through it is exercised in internal/bootstrap; here the concern is the
// data structure: what it returns, in what order, and that a snapshot reads the
// counters rather than a copy made at registration.

// fakeCounters is a settable counter source, standing in for the wire loop.
type fakeCounters struct{ in, out, req int64 }

func (f *fakeCounters) Counters() (int64, int64, int64) { return f.in, f.out, f.req }

// fakeChannel records that it was closed and with what reason.
type fakeChannel struct {
	credID string
	closed identity.CloseReason
}

func (f *fakeChannel) CredentialID() string { return f.credID }
func (f *fakeChannel) Close(reason identity.CloseReason) {
	f.closed = reason
}

func liveEntryFor(sessionID, principalID, credentialID string, started time.Time) LiveTunnel {
	return LiveTunnel{
		SessionID:    sessionID,
		PrincipalID:  principalID,
		CredentialID: credentialID,
		Prefix:       "prefix-" + sessionID,
		StartedAt:    started,
	}
}

func TestLiveRegistryListsAndForgets(t *testing.T) {
	r := NewLiveRegistry()
	now := time.Now().UTC()
	r.Register(liveEntryFor("s1", "alice", "c1", now), nil, nil)
	r.Register(liveEntryFor("s2", "bob", "c2", now), nil, nil)

	if got := r.Count(); got != 2 {
		t.Fatalf("Count = %d, want 2", got)
	}
	if got := len(r.List()); got != 2 {
		t.Fatalf("List = %d entries, want 2", got)
	}
	r.Unregister("s1")
	if got := r.Count(); got != 1 {
		t.Fatalf("Count after Unregister = %d, want 1", got)
	}
	if _, ok := r.Get("s1"); ok {
		t.Error("an unregistered session is still gettable")
	}
	if _, ok := r.Get("s2"); !ok {
		t.Error("Unregister removed the wrong entry")
	}
}

// A tunnel with no session id has nothing the console could name it by, and
// session recording is optional. Registering it would produce a row the UI
// cannot act on.
func TestATunnelWithoutASessionIdIsNotRegistered(t *testing.T) {
	r := NewLiveRegistry()
	r.Register(liveEntryFor("", "alice", "c1", time.Now()), nil, nil)
	if got := r.Count(); got != 0 {
		t.Fatalf("Count = %d, want 0", got)
	}
}

func TestLiveRegistryFiltersByPrincipal(t *testing.T) {
	r := NewLiveRegistry()
	now := time.Now().UTC()
	r.Register(liveEntryFor("s1", "alice", "c1", now), nil, nil)
	r.Register(liveEntryFor("s2", "alice", "c2", now), nil, nil)
	r.Register(liveEntryFor("s3", "bob", "c3", now), nil, nil)

	if got := len(r.ByPrincipal("alice")); got != 2 {
		t.Fatalf("alice has %d tunnels, want 2", got)
	}
	if got := r.CountByPrincipal("bob"); got != 1 {
		t.Fatalf("bob has %d tunnels, want 1", got)
	}
	if got := r.ByPrincipal(""); got != nil {
		t.Errorf("an empty principal id returned %d tunnels; it must match nobody", len(got))
	}
	if got := r.CountByPrincipal("nobody"); got != 0 {
		t.Errorf("an unknown principal has %d tunnels", got)
	}
}

// The counters are the wire loop's, read at snapshot time. A registry that
// copied them at registration would report zero for every live tunnel.
func TestSnapshotReadsLiveCounters(t *testing.T) {
	r := NewLiveRegistry()
	counters := &fakeCounters{}
	r.Register(liveEntryFor("s1", "alice", "c1", time.Now().UTC()), counters, nil)

	got, ok := r.Get("s1")
	if !ok {
		t.Fatal("not registered")
	}
	if got.BytesIn != 0 || got.Requests != 0 {
		t.Fatalf("initial counters = %d/%d, want zero", got.BytesIn, got.Requests)
	}

	counters.in, counters.out, counters.req = 1024, 2048, 7
	got, _ = r.Get("s1")
	if got.BytesIn != 1024 || got.BytesOut != 2048 || got.Requests != 7 {
		t.Fatalf("counters = %d/%d/%d, want 1024/2048/7 -- the snapshot is not reading the live values",
			got.BytesIn, got.BytesOut, got.Requests)
	}
	// And through the listing, which is what the console actually calls.
	list := r.List()
	if len(list) != 1 || list[0].Requests != 7 {
		t.Fatalf("List reported %v, want the live counters", list)
	}
}

// A table that reshuffles on every five-second poll is unreadable, so the
// order is newest first with a stable tiebreak.
func TestListIsOrderedNewestFirstAndStable(t *testing.T) {
	r := NewLiveRegistry()
	base := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	r.Register(liveEntryFor("s-old", "alice", "c1", base), nil, nil)
	r.Register(liveEntryFor("s-new", "alice", "c2", base.Add(time.Minute)), nil, nil)
	// Two started in the same instant: the tiebreak has to be deterministic.
	r.Register(liveEntryFor("s-b", "bob", "c3", base.Add(2*time.Minute)), nil, nil)
	r.Register(liveEntryFor("s-a", "bob", "c4", base.Add(2*time.Minute)), nil, nil)

	want := []string{"s-a", "s-b", "s-new", "s-old"}
	for attempt := 0; attempt < 5; attempt++ {
		got := []string{}
		for _, tn := range r.List() {
			got = append(got, tn.SessionID)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("attempt %d: order = %v, want %v", attempt, got, want)
			}
		}
	}
}

// CN-062: the device list asks the registry which credential is connected.
func TestHasChannelForReportsConnectedCredentials(t *testing.T) {
	r := NewLiveRegistry()
	r.Register(liveEntryFor("s1", "alice", "c1", time.Now().UTC()), nil, nil)

	if !r.HasChannelFor("c1") {
		t.Error("a connected credential reports no channel")
	}
	if r.HasChannelFor("c2") {
		t.Error("an idle credential reports a channel")
	}
	if r.HasChannelFor("") {
		t.Error("an empty credential id matched something")
	}
	r.Unregister("s1")
	if r.HasChannelFor("c1") {
		t.Error("the credential still reports a channel after the tunnel closed")
	}
}

// CN-053: the close handle is per session, because closing by credential would
// close every channel that credential holds.
func TestChannelForIsPerSession(t *testing.T) {
	r := NewLiveRegistry()
	first := &fakeChannel{credID: "c1"}
	second := &fakeChannel{credID: "c1"}
	now := time.Now().UTC()
	r.Register(liveEntryFor("s1", "alice", "c1", now), nil, first)
	r.Register(liveEntryFor("s2", "alice", "c1", now), nil, second)

	ch, ok := r.ChannelFor("s1")
	if !ok {
		t.Fatal("no channel for s1")
	}
	ch.Close(identity.CloseReasonRevoked)

	if first.closed != identity.CloseReasonRevoked {
		t.Error("the addressed session was not closed")
	}
	if second.closed != "" {
		t.Error("closing one session closed the other session of the same credential (CN-053)")
	}
	if _, ok := r.ChannelFor("nope"); ok {
		t.Error("an unknown session id returned a channel")
	}
	// An entry registered without a handle reports none rather than a nil one.
	r.Register(liveEntryFor("s3", "alice", "c9", now), nil, nil)
	if _, ok := r.ChannelFor("s3"); ok {
		t.Error("an entry with no channel reported one")
	}
}

// A nil registry is the shape the older tests and tools use, and must not
// panic: the wire loop simply does not publish itself.
func TestANilRegistryIsUsable(t *testing.T) {
	var r *LiveRegistry
	r.Register(liveEntryFor("s1", "alice", "c1", time.Now()), nil, nil)
	r.Unregister("s1")
	if r.Count() != 0 || r.CountByPrincipal("alice") != 0 {
		t.Error("a nil registry counted something")
	}
	if r.List() != nil || r.ByPrincipal("alice") != nil {
		t.Error("a nil registry listed something")
	}
	if _, ok := r.Get("s1"); ok {
		t.Error("a nil registry returned an entry")
	}
	if r.HasChannelFor("c1") {
		t.Error("a nil registry reported a channel")
	}
	if _, ok := r.ChannelFor("s1"); ok {
		t.Error("a nil registry returned a channel")
	}
	_, stop := r.Watch()
	stop()
}
