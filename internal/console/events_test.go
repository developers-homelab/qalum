//go:build integration

package console

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// events_test.go covers the console's change stream (CN-075): what it tells,
// whom, when, and when it stops.

// fakeChanges stands in for the live registry's feed.
type fakeChanges struct {
	mu   sync.Mutex
	subs []chan string
}

func (f *fakeChanges) Watch() (<-chan string, func()) {
	ch := make(chan string, 8)
	f.mu.Lock()
	f.subs = append(f.subs, ch)
	f.mu.Unlock()
	return ch, func() {}
}

func (f *fakeChanges) tell(principalID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ch := range f.subs {
		ch <- principalID
	}
}

// stream is one open event stream, read a line at a time.
type stream struct {
	resp   *http.Response
	events chan streamEvent
}

func (h *readHarness) openStream(t *testing.T, token string) *stream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.srv.URL+PathPrefix+"events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("GET events: %v", err)
	}
	// Registered after the harness, so it runs before the server closes:
	// httptest waits for every open request.
	t.Cleanup(func() { cancel(); _ = resp.Body.Close() })
	s := &stream{resp: resp, events: make(chan streamEvent, 64)}
	go func() {
		defer close(s.events)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			var e streamEvent
			if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
				return
			}
			s.events <- e
		}
	}()
	return s
}

// next is the next event other than a heartbeat, or "" if none arrives.
func (s *stream) next(t *testing.T, within time.Duration) streamEvent {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case e, ok := <-s.events:
			if !ok {
				return streamEvent{Type: "closed"}
			}
			if e.Type != eventHeartbeat {
				return e
			}
		case <-deadline:
			return streamEvent{}
		}
	}
}

func (s *stream) hello(t *testing.T) streamEvent {
	t.Helper()
	if s.resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", s.resp.StatusCode)
	}
	e := s.next(t, 3*time.Second)
	if e.Type != eventHello {
		t.Fatalf("first event = %+v, want hello", e)
	}
	return e
}

func newEventHarness(t *testing.T, interval time.Duration) (*readHarness, *fakeChanges) {
	t.Helper()
	h := newReadHarness(t)
	changes := &fakeChanges{}
	h.handler.Changes = changes
	h.handler.PollInterval = interval
	return h, changes
}

func TestTheEventStreamOpensWithHelloAndBeats(t *testing.T) {
	h, _ := newEventHarness(t, 50*time.Millisecond)
	_, token := h.admin(t, "alice")
	s := h.openStream(t, token)
	if ct := s.resp.Header.Get("Content-Type"); ct != "application/x-ndjson" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := s.resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q", cc)
	}
	hello := s.hello(t)
	// CN-052: the stream watches one node's registry and says which.
	if hello.Node != "node-under-test" || hello.IntervalSeconds < 1 {
		t.Errorf("hello = %+v", hello)
	}
	// Nothing changed, so only heartbeats follow.
	for i := 0; i < 3; i++ {
		select {
		case e := <-s.events:
			if e.Type != eventHeartbeat {
				t.Fatalf("event %d = %+v with nothing changed, want a heartbeat", i, e)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no heartbeat")
		}
	}
}

func TestATunnelOpeningIsToldAtOnceOnlyToThoseWhoMaySeeIt(t *testing.T) {
	// The interval is long, so whatever arrives came from the registry feed.
	h, changes := newEventHarness(t, time.Hour)
	admin, adminToken := h.admin(t, "alice")
	bob := h.account(t, "bob", "correct-horse-battery-staple")
	bobToken := h.tokenFor(t, "bob")
	adminStream, bobStream := h.openStream(t, adminToken), h.openStream(t, bobToken)
	adminStream.hello(t)
	bobStream.hello(t)

	changes.tell(admin.ID)
	if e := adminStream.next(t, 2*time.Second); e.Type != eventConnections {
		t.Fatalf("admin heard %+v, want connections", e)
	}
	// Bob may read only his own tunnels (CN-022): another's opening is not
	// his to hear about, not even that it happened.
	changes.tell(bob.ID)
	if e := bobStream.next(t, 2*time.Second); e.Type != eventConnections {
		t.Fatalf("bob heard %+v, want connections for his own tunnel", e)
	}
	if e := bobStream.next(t, 200*time.Millisecond); e.Type != "" {
		t.Fatalf("bob heard a second event %+v: the admin's tunnel was told to him", e)
	}
	// tunnels:read.any sees everyone's.
	if e := adminStream.next(t, 2*time.Second); e.Type != eventConnections {
		t.Fatalf("admin heard %+v about bob's tunnel, want connections", e)
	}
}

func TestCountersThatMoveAreToldAtTheNextTick(t *testing.T) {
	h, _ := newEventHarness(t, 50*time.Millisecond)
	admin, token := h.admin(t, "alice")
	conn := Connection{SessionID: "s1", PrincipalID: admin.ID, Prefix: "demo", StartedAt: time.Now().UTC()}
	h.live.set(conn)
	s := h.openStream(t, token)
	s.hello(t)
	if e := s.next(t, 300*time.Millisecond); e.Type != "" {
		t.Fatalf("%+v with nothing changed", e)
	}
	conn.Requests, conn.BytesOut = 1, 512
	h.live.set(conn)
	if e := s.next(t, 2*time.Second); e.Type != eventConnections {
		t.Fatalf("after a request went through: %+v, want connections", e)
	}
	if e := s.next(t, 300*time.Millisecond); e.Type != "" {
		t.Fatalf("%+v: the same change told twice", e)
	}
}

func TestTheApprovalQueueIsToldOnlyToApprovers(t *testing.T) {
	h, _ := newEventHarness(t, 50*time.Millisecond)
	_, adminToken := h.admin(t, "alice")
	h.account(t, "bob", "correct-horse-battery-staple")
	bobToken := h.tokenFor(t, "bob")
	adminStream, bobStream := h.openStream(t, adminToken), h.openStream(t, bobToken)
	adminStream.hello(t)
	bobStream.hello(t)

	carol := h.account(t, "carol", "correct-horse-battery-staple")
	if err := h.principals.SetPrincipalStatus(context.Background(), carol.ID, identity.StatusPendingApproval); err != nil {
		t.Fatal(err)
	}
	if e := adminStream.next(t, 2*time.Second); e.Type != eventPending {
		t.Fatalf("admin heard %+v, want pending_users", e)
	}
	if e := bobStream.next(t, 300*time.Millisecond); e.Type != "" {
		t.Fatalf("bob, who may not approve, heard %+v", e)
	}
}

func TestAStreamEndsWhenItsSessionNoLongerHolds(t *testing.T) {
	// CN-012 for a request that lasts: what would refuse the next request
	// ends the stream at the next tick.
	h, _ := newEventHarness(t, 50*time.Millisecond)
	bob := h.account(t, "bob", "correct-horse-battery-staple")
	token := h.tokenFor(t, "bob")
	s := h.openStream(t, token)
	s.hello(t)
	if err := h.principals.SetPrincipalStatus(context.Background(), bob.ID, identity.StatusSuspended); err != nil {
		t.Fatal(err)
	}
	if e := s.next(t, 2*time.Second); e.Type != eventEnd || e.Reason != "session" {
		t.Fatalf("after suspension: %+v, want end/session", e)
	}
	if e := s.next(t, 2*time.Second); e.Type != "closed" {
		t.Fatalf("after end: %+v, want the stream closed", e)
	}
}

func TestShutdownEndsEveryStream(t *testing.T) {
	h, _ := newEventHarness(t, time.Hour)
	_, token := h.admin(t, "alice")
	a, b := h.openStream(t, token), h.openStream(t, token)
	a.hello(t)
	b.hello(t)
	h.handler.CloseStreams()
	h.handler.CloseStreams() // twice is harmless
	for _, s := range []*stream{a, b} {
		if e := s.next(t, 2*time.Second); e.Type != "closed" {
			t.Fatalf("after CloseStreams: %+v, want the stream closed", e)
		}
	}
}

func TestTheEventStreamIsAReadForASignedInCaller(t *testing.T) {
	h, _ := newEventHarness(t, time.Hour)
	if resp := h.get(t, PathPrefix+"events"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("without a session = %d, want 401", resp.StatusCode)
	}
	_, token := h.admin(t, "alice")
	if resp := h.post(t, PathPrefix+"events", "{}", withBearer(token)); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d, want 405", resp.StatusCode)
	}
}
