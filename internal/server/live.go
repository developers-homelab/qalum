package server

import (
	"sort"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// live.go answers "who is connected right now" (CN-050, ID-060).
//
// The answer cannot come from the session table. A row with a NULL ended_at is
// a tunnel that was open when the row was last written -- after an unclean stop
// it is history awaiting reconciliation (AUD-002), not a connection anyone can
// close. The live registry is the channels this process is currently serving,
// which is also the only thing it can act on.
//
// It is therefore per-node by construction (CN-052). The response says which
// node it came from rather than implying it covers the deployment.

// LiveTunnel is a snapshot of one live tunnel. Counters are read at snapshot
// time, so two fields of the same snapshot may be microseconds apart -- which
// is the correct trade for never blocking the wire loop to render a table.
type LiveTunnel struct {
	SessionID            string
	PrincipalID          string
	CredentialID         string
	CredentialLabel      string
	Prefix               string
	PublicHost           string
	ClientAddress        string
	ClientAddressTrusted bool
	StartedAt            time.Time
	BytesIn              int64
	BytesOut             int64
	Requests             int64
}

// counterSource is the live half of an entry: the wire loop owns the atomics,
// and the registry reads them without taking any of its locks.
type counterSource interface {
	Counters() (bytesIn, bytesOut, requests int64)
}

type liveEntry struct {
	meta     LiveTunnel
	counters counterSource
	// closing is why this tunnel is being closed, when something other than
	// the client decided it. Without it the wire loop can only infer the
	// reason from the read error, and a channel the server closed on purpose
	// is indistinguishable from a client that vanished -- so an administrative
	// close ends up recorded against the user (AUD-002, CN-054).
	closing string
	// channel is the handle a console-initiated close will use (CN-053). It is
	// held here rather than looked up by credential, because closing by
	// credential closes every channel that credential holds and a credential
	// can hold several.
	channel identity.Channel
}

// LiveRegistry tracks the tunnels this node is serving, keyed by session id.
//
// It is keyed by session id and not by credential deliberately: the session id
// is what a session row, an audit event and the console all name a tunnel by,
// and it is the only key that identifies exactly one connection.
type LiveRegistry struct {
	mu      sync.RWMutex
	entries map[string]*liveEntry
	// watchers hear which principal's tunnels changed (Watch).
	watchers map[chan string]struct{}
}

// NewLiveRegistry constructs an empty registry.
func NewLiveRegistry() *LiveRegistry {
	return &LiveRegistry{entries: map[string]*liveEntry{}}
}

// Register adds a live tunnel. A tunnel with no session id is not registered:
// without one there is nothing the console could name it by, and session
// recording is optional in tests.
func (r *LiveRegistry) Register(meta LiveTunnel, counters counterSource, channel identity.Channel) {
	if r == nil || meta.SessionID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries[meta.SessionID] = &liveEntry{meta: meta, counters: counters, channel: channel}
	r.notify(meta.PrincipalID)
}

// MarkClosing records why a tunnel is about to be closed, so the session row
// says who ended it rather than blaming the client (AUD-002).
//
// Called before the close, because the wire loop stamps the row as it unwinds
// and there is no ordering in which it could ask afterwards.
func (r *LiveRegistry) MarkClosing(sessionID, reason string) bool {
	if r == nil || sessionID == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[sessionID]
	if !ok {
		return false
	}
	e.closing = reason
	return true
}

// MarkClosingByCredential records the reason for every tunnel a credential
// holds. Revocation and suspension act on a credential (ID-034/ID-057), so
// that is the shape they need.
func (r *LiveRegistry) MarkClosingByCredential(credentialID, reason string) int {
	if r == nil || credentialID == "" {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, e := range r.entries {
		if e.meta.CredentialID == credentialID {
			e.closing = reason
			n++
		}
	}
	return n
}

// ClosingReason returns the recorded reason for a session, or "" when nothing
// recorded one -- in which case the client ended it and the wire loop's own
// classification is the truth.
func (r *LiveRegistry) ClosingReason(sessionID string) string {
	if r == nil || sessionID == "" {
		return ""
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if e, ok := r.entries[sessionID]; ok {
		return e.closing
	}
	return ""
}

// Unregister removes a tunnel that has closed.
func (r *LiveRegistry) Unregister(sessionID string) {
	if r == nil || sessionID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[sessionID]; ok {
		delete(r.entries, sessionID)
		r.notify(e.meta.PrincipalID)
	}
}

// Watch returns a feed of the principals whose tunnels on this node opened or
// closed, for the console's event stream (CN-075), and the function that
// ends it. A watcher that falls behind loses notices rather than holding up
// the wire loop that registered the tunnel: the stream also compares what it
// shows at every interval, so a lost notice costs at most one interval.
func (r *LiveRegistry) Watch() (<-chan string, func()) {
	ch := make(chan string, 64)
	if r == nil {
		return ch, func() {}
	}
	r.mu.Lock()
	if r.watchers == nil {
		r.watchers = map[chan string]struct{}{}
	}
	r.watchers[ch] = struct{}{}
	r.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			r.mu.Lock()
			delete(r.watchers, ch)
			r.mu.Unlock()
		})
	}
}

// notify tells every watcher; the caller holds r.mu.
func (r *LiveRegistry) notify(principalID string) {
	for ch := range r.watchers {
		select {
		case ch <- principalID:
		default:
		}
	}
}

// List returns every live tunnel on this node, newest first.
func (r *LiveRegistry) List() []LiveTunnel {
	return r.filter(func(*liveEntry) bool { return true })
}

// ByPrincipal returns the live tunnels owned by one principal. This is the
// user console's view, and the reason it is a registry query rather than a
// filter applied after the fact: /me must never be able to return someone
// else's connection (CN-022).
func (r *LiveRegistry) ByPrincipal(principalID string) []LiveTunnel {
	if principalID == "" {
		return nil
	}
	return r.filter(func(e *liveEntry) bool { return e.meta.PrincipalID == principalID })
}

// Get returns one live tunnel by session id.
func (r *LiveRegistry) Get(sessionID string) (LiveTunnel, bool) {
	if r == nil {
		return LiveTunnel{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[sessionID]
	if !ok {
		return LiveTunnel{}, false
	}
	return snapshot(e), true
}

// Count reports how many tunnels are live on this node.
func (r *LiveRegistry) Count() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.entries)
}

// CountByPrincipal reports how many tunnels one principal holds on this node.
// The admin user view uses it, and ID-051 will use it to refuse a delete that
// would orphan live tunnels.
func (r *LiveRegistry) CountByPrincipal(principalID string) int {
	if r == nil || principalID == "" {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := 0
	for _, e := range r.entries {
		if e.meta.PrincipalID == principalID {
			n++
		}
	}
	return n
}

// HasChannelFor reports whether a credential currently holds a live tunnel.
// The device list uses it to say which entry is the machine in front of you
// (CN-062).
func (r *LiveRegistry) HasChannelFor(credentialID string) bool {
	if r == nil || credentialID == "" {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, e := range r.entries {
		if e.meta.CredentialID == credentialID {
			return true
		}
	}
	return false
}

// ChannelFor returns the channel handle for one live session, for the
// console-initiated close in W3 (CN-053).
func (r *LiveRegistry) ChannelFor(sessionID string) (identity.Channel, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[sessionID]
	if !ok || e.channel == nil {
		return nil, false
	}
	return e.channel, true
}

func (r *LiveRegistry) filter(keep func(*liveEntry) bool) []LiveTunnel {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make([]LiveTunnel, 0, len(r.entries))
	for _, e := range r.entries {
		if keep(e) {
			out = append(out, snapshot(e))
		}
	}
	r.mu.RUnlock()
	// Newest first, with the session id as the tiebreak so the order is stable
	// across calls -- a table that reshuffles on every poll is unreadable.
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].SessionID < out[j].SessionID
		}
		return out[i].StartedAt.After(out[j].StartedAt)
	})
	return out
}

// snapshot copies the static metadata and reads the live counters.
func snapshot(e *liveEntry) LiveTunnel {
	t := e.meta
	if e.counters != nil {
		t.BytesIn, t.BytesOut, t.Requests = e.counters.Counters()
	}
	return t
}

// Counters exposes the wire loop's session counters to the registry (AUD-001).
func (l *ChannelWireLoop) Counters() (bytesIn, bytesOut, requests int64) {
	return l.bytesIn.Load(), l.bytesOut.Load(), l.requests.Load()
}
