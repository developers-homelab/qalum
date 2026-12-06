package daemon

import (
	"testing"
)

func TestTheStoppingEventIsSentEvenWhenTheDaemonHasAlreadyStopped(t *testing.T) {
	// Stop publishes stopping and then closes stopped. A stream whose handler
	// was not yet waiting (a loaded machine: it had just flushed the headers)
	// finds both ready at once, and select picks one at random; picking stopped
	// ended the stream without the event the client was owed (CI, 0.7 tag).
	for i := 0; i < 64; i++ {
		ch := make(chan Event, 2)
		ch <- Event{Type: EventTypeTunnel, Action: EventRemoved, Name: "demo"}
		ch <- Event{Type: EventTypeDaemon, Action: EventStopping}
		stopped := make(chan struct{})
		close(stopped)
		var sent []string
		relayEvents(make(chan struct{}), stopped, ch, func(e Event) error {
			sent = append(sent, e.Type+":"+e.Action)
			return nil
		})
		if len(sent) != 2 || sent[1] != EventTypeDaemon+":"+EventStopping {
			t.Fatalf("run %d sent %v, want the removed tunnel and then the daemon stopping", i, sent)
		}
	}
}

func TestASubscriberThatFallsBehindIsDisconnectedNotSkipped(t *testing.T) {
	// A stream with a hole in it would leave a client showing a state that is
	// no longer true, with nothing to tell it so. Ending the stream does: it
	// reconnects and lists /tunnels again.
	h := newEventHub()
	sub := h.subscribe()
	for i := 0; i < subscriberBuffer+1; i++ {
		h.publish(Event{Type: EventTypeTunnel, Action: EventState, Name: "demo"})
	}
	n := 0
	for range sub.ch {
		n++
	}
	if n != subscriberBuffer {
		t.Fatalf("got %d events before the stream ended, want the %d that fitted", n, subscriberBuffer)
	}
	if h.count() != 0 {
		t.Fatalf("a dropped subscriber still counts: %d", h.count())
	}
	h.unsubscribe(sub) // already gone: must not close the channel twice
}
