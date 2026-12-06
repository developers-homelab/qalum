package daemon

import (
	"net/http"
	"sync"
	"time"
)

// events.go is `GET /events`: what changed, as it changes, for a client that
// shows the tunnels and would otherwise poll -- the desktop app first.
//
// A subscriber that falls too far behind is disconnected rather than sent a
// stream with holes in it. It reconnects and lists /tunnels again, which is
// what it does after any disconnect anyway; a gap it could not see would leave
// it showing a state that is no longer true.

// Event types and actions.
const (
	EventTypeTunnel = "tunnel"
	EventTypeDaemon = "daemon"

	// A tunnel was registered, changed state (or where it forwards), or was
	// removed. Tunnel carries it as it is now; for removed, as it was.
	EventCreated = "created"
	EventState   = "state"
	EventRemoved = "removed"
	// What `connect` would have printed in a terminal about a connection the
	// daemon opened by name: the upstream is another machine, or a cloud
	// metadata address (CD-025..CD-027). Warning says it.
	EventWarning = "warning"
	// The daemon is about to stop; the stream ends after this.
	EventStopping = "stopping"
)

// Event is one line of `GET /events`.
type Event struct {
	Type   string `json:"type"`
	Action string `json:"action"`
	Name   string `json:"name,omitempty"`
	// Resource is which part of the config changed, for EventTypeConfig:
	// ResourceServers, ResourceConnections or ResourceStacks (changes.go).
	Resource string      `json:"resource,omitempty"`
	Tunnel   *TunnelInfo `json:"tunnel,omitempty"`
	Warning  string      `json:"warning,omitempty"`
	Time     string      `json:"time"`
}

// subscriberBuffer is how far a subscriber may fall behind before it is
// disconnected. Events are small and come in bursts of a few per tunnel.
const subscriberBuffer = 256

type subscriber struct {
	ch chan Event
}

type eventHub struct {
	mu   sync.Mutex
	subs map[*subscriber]struct{}
}

func newEventHub() *eventHub { return &eventHub{subs: map[*subscriber]struct{}{}} }

func (h *eventHub) subscribe() *subscriber {
	s := &subscriber{ch: make(chan Event, subscriberBuffer)}
	h.mu.Lock()
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	return s
}

// unsubscribe forgets s. Its channel may already be closed by publish.
func (h *eventHub) unsubscribe(s *subscriber) {
	h.mu.Lock()
	if _, ok := h.subs[s]; ok {
		delete(h.subs, s)
		close(s.ch)
	}
	h.mu.Unlock()
}

// count is how many clients are following events; while any is, the idle
// countdown is paused (CD-013).
func (h *eventHub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// publish hands e to every subscriber without waiting for any of them. One
// whose buffer is full is dropped: its channel closes, its stream ends.
func (h *eventHub) publish(e Event) {
	if e.Time == "" {
		e.Time = time.Now().UTC().Format(time.RFC3339Nano)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		select {
		case s.ch <- e:
		default:
			delete(h.subs, s)
			close(s.ch)
		}
	}
}

func (d *Daemon) publishTunnel(action string, info TunnelInfo) {
	e := Event{Type: EventTypeTunnel, Action: action, Name: info.Name, Tunnel: &info}
	d.events.publish(e)
	if info.Stack != "" && d.stackEvents != nil {
		d.stackEvents.publish(e)
	}
}

// tunnelChanged is every tunnel's notify hook: a state transition, or a
// change to where an automatic port forwards.
func (d *Daemon) tunnelChanged(t *tunnel) {
	info := t.info()
	d.publishTunnel(EventState, info)
	// A tunnel's state is part of every Remote snapshot (RM-030).
	d.remote.changed()
	if closedByServer(info) {
		// Closed on purpose by the server: unless-stopped leaves it closed
		// when the daemon next starts (CD-121).
		d.markStopped(info.Name, StoppedByServer)
	}
}

// handleEvents streams events until the client hangs up, the daemon stops,
// or the client falls too far behind.
func (d *Daemon) handleEvents(w http.ResponseWriter, r *http.Request) {
	sub := d.events.subscribe()
	defer d.events.unsubscribe(sub)
	// The countdown pauses now that someone is following (CD-013).
	d.armIdle()
	s := startStream(w, http.StatusOK)
	relayEvents(r.Context().Done(), d.stopped, sub.ch, func(e Event) error { return s.send(e) })
}

// relayEvents sends what arrives on ch until the client hangs up (done), the
// daemon stops, or ch closes; the stopping event is the last one sent.
//
// Stop publishes stopping before it closes stopped, so once stopped is closed
// the events still queued -- stopping among them -- are sent before the
// stream ends. select picks at random among ready cases: without the drain, a
// handler that found both ready ended the stream without saying why.
func relayEvents(done, stopped <-chan struct{}, ch <-chan Event, send func(Event) error) {
	// relay sends one event and says whether the stream goes on.
	relay := func(e Event, ok bool) bool {
		if !ok || send(e) != nil {
			return false
		}
		return e.Type != EventTypeDaemon || e.Action != EventStopping
	}
	for {
		select {
		case <-done:
			return
		case <-stopped:
			for {
				select {
				case e, ok := <-ch:
					if !relay(e, ok) {
						return
					}
				default:
					return
				}
			}
		case e, ok := <-ch:
			if !relay(e, ok) {
				return
			}
		}
	}
}
