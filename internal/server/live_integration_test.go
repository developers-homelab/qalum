//go:build integration

package server

import (
	"fmt"
	"testing"
	"time"
)

func TestWatchersHearWhoseTunnelOpenedOrClosed(t *testing.T) {
	// CN-075: the console's event stream learns of a tunnel opening or
	// closing as it happens, and whose it is, so it tells only the people
	// allowed to see it.
	r := NewLiveRegistry()
	feed, stop := r.Watch()
	now := time.Now().UTC()
	r.Register(liveEntryFor("s1", "alice", "c1", now), nil, nil)
	r.Unregister("s1")
	r.Unregister("s1") // already gone: nothing changed, nothing said
	for _, want := range []string{"alice", "alice"} {
		select {
		case got := <-feed:
			if got != want {
				t.Fatalf("notice = %q, want %q", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("no notice for %q", want)
		}
	}
	select {
	case got := <-feed:
		t.Fatalf("an extra notice %q for a tunnel that was already gone", got)
	default:
	}

	stop()
	stop() // twice is harmless
	r.Register(liveEntryFor("s2", "bob", "c2", now), nil, nil)
	select {
	case got := <-feed:
		t.Fatalf("a stopped watcher heard %q", got)
	default:
	}
}

func TestASlowWatcherDoesNotHoldUpTheRegistry(t *testing.T) {
	r := NewLiveRegistry()
	_, stop := r.Watch() // never read
	defer stop()
	done := make(chan struct{})
	go func() {
		now := time.Now().UTC()
		for i := 0; i < 1000; i++ {
			r.Register(liveEntryFor(fmt.Sprint("s", i), "alice", "c1", now), nil, nil)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("registering blocked on a watcher that does not read")
	}
}
