package console

import (
	"encoding/json"
	"hash/fnv"
	"net/http"
	"strconv"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
)

// events.go is the console's change stream (CN-075).
//
// The live views used to poll: every few seconds each open tab re-read its
// table whether anything had changed or not, and a tunnel that opened waited
// for the next tick to appear. The stream turns that around. It carries no
// data -- only which view has something new -- and the view re-reads through
// the same endpoint it always used, so paging, permissions and the shape of
// every answer stay exactly where they were.
//
// What changes is told two ways. A tunnel opening or closing on this node is
// told as it happens (LiveChanges). Everything else a view shows -- a tunnel's
// counters, the approval queue, which lives in the database and so changes on
// any node -- is compared here once an interval, and told only when it moved.
// The same tick re-checks the session and its permissions (CN-012), and sends
// a heartbeat so an idle stream is neither cut by a proxy nor mistaken for a
// dead one.

// LiveChanges is the feed of whose tunnels opened or closed on this node.
type LiveChanges interface {
	Watch() (<-chan string, func())
}

// Event kinds a view listens for.
const (
	eventHello       = "hello"
	eventConnections = "connections"
	eventPending     = "pending_users"
	eventHeartbeat   = "heartbeat"
	eventEnd         = "end"
)

// streamEvent is one line of the stream.
type streamEvent struct {
	Type string `json:"type"`
	// On hello: the node whose registry this stream watches (CN-052), and how
	// often it checks and sends a heartbeat.
	Node            string `json:"node,omitempty"`
	IntervalSeconds int    `json:"interval_seconds,omitempty"`
	// On end: why the server stopped. "session" means the session or its
	// token no longer holds, and the client signs in again or refreshes.
	Reason string `json:"reason,omitempty"`
}

// defaultEventInterval applies when no poll interval is configured.
const defaultEventInterval = 5 * time.Second

// CloseStreams ends every open event stream. The server calls it when it
// shuts down: a stream would otherwise hold the listener open until the
// drain window ran out.
func (h *Handler) CloseStreams() {
	stop := h.streamStop()
	h.streamsMu.Lock()
	defer h.streamsMu.Unlock()
	select {
	case <-stop:
	default:
		close(stop)
	}
}

func (h *Handler) streamStop() chan struct{} {
	h.streamsMu.Lock()
	defer h.streamsMu.Unlock()
	if h.streamsDone == nil {
		h.streamsDone = make(chan struct{})
	}
	return h.streamsDone
}

func (h *Handler) eventInterval() time.Duration {
	if d := h.pollInterval(); d > 0 {
		return d
	}
	return defaultEventInterval
}

// handleEvents streams change notices to one console session.
func (h *Handler) handleEvents(w http.ResponseWriter, r *http.Request, actor *Actor) {
	// The stream re-checks its session on every tick, which a device-key
	// request has none of; `qalum admin` has nothing to watch anyway.
	if actor.Session == nil {
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
			"the event stream belongs to a console session")
		return
	}
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	// A buffering proxy would hold every notice back; nginx reads this.
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	send := func(e streamEvent) bool {
		b, _ := json.Marshal(e)
		if _, err := w.Write(append(b, '\n')); err != nil {
			return false
		}
		return rc.Flush() == nil
	}

	var changes <-chan string
	if h.Changes != nil {
		feed, stop := h.Changes.Watch()
		defer stop()
		changes = feed
	}
	token := bearerToken(r)
	interval := h.eventInterval()
	shown := h.shownConnections(actor)
	pending, pendingKnown := h.pendingCount(r, actor)

	// Whole seconds, rounded up: a client times the stream out on it.
	seconds := int((interval + time.Second - 1) / time.Second)
	if !send(streamEvent{Type: eventHello, Node: h.NodeID, IntervalSeconds: seconds}) {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	stop := h.streamStop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-stop:
			return
		case owner := <-changes:
			if !actor.CanActOn(identity.PermTunnelsRead, owner) {
				continue
			}
			// The tick would see the same change and tell it again.
			shown = h.shownConnections(actor)
			if !send(streamEvent{Type: eventConnections}) {
				return
			}
		case <-ticker.C:
			next, ok := h.reauthorise(r, token)
			if !ok {
				send(streamEvent{Type: eventEnd, Reason: "session"})
				return
			}
			actor = next
			if now := h.shownConnections(actor); now != shown {
				shown = now
				if !send(streamEvent{Type: eventConnections}) {
					return
				}
			}
			if count, known := h.pendingCount(r, actor); known && (!pendingKnown || count != pending) {
				changed := pendingKnown
				pending, pendingKnown = count, true
				if changed && !send(streamEvent{Type: eventPending}) {
					return
				}
			}
			if !send(streamEvent{Type: eventHeartbeat}) {
				return
			}
		}
	}
}

// reauthorise resolves the stream's token again, as every request does
// (CN-012): a session that ended, an account suspended or a token that ran
// out ends the stream, and a role taken away narrows what it tells from the
// next tick on.
func (h *Handler) reauthorise(r *http.Request, token string) (*Actor, bool) {
	p, sess, err := h.Sessions.Resolve(r.Context(), token)
	if err != nil || p == nil || p.Status != identity.StatusActive {
		return nil, false
	}
	actor := &Actor{Principal: p, Session: sess, Permissions: identity.PermissionSet{}}
	if h.Permissions != nil {
		perms, err := h.Permissions.PermissionsOf(r.Context(), p.ID)
		if err != nil {
			h.logger().ErrorContext(r.Context(), "resolve permissions for the event stream",
				"principal_id", p.ID, "error", err)
			return nil, false
		}
		actor.Permissions = perms
	}
	return actor, true
}

// shownConnections condenses what the caller's live views show -- which
// tunnels, and their counters -- into one value that changes when any of it
// does. The elapsed time is left out: it changes every second, and the view
// adds the time since it read the table itself.
func (h *Handler) shownConnections(actor *Actor) uint64 {
	if h.Live == nil || actor.Principal == nil {
		return 0
	}
	var conns []Connection
	switch {
	case actor.Can(identity.PermTunnelsReadAny):
		conns = h.Live.List()
	case actor.Can(identity.PermTunnelsRead):
		conns = h.Live.ByPrincipal(actor.Principal.ID)
	default:
		return 0
	}
	sum := fnv.New64a()
	for _, c := range conns {
		sum.Write([]byte(c.SessionID))
		sum.Write([]byte{0})
		for _, n := range []int64{c.Requests, c.BytesIn, c.BytesOut} {
			sum.Write([]byte(strconv.FormatInt(n, 10)))
			sum.Write([]byte{0})
		}
	}
	return sum.Sum64()
}

// pendingCount is the length of the approval queue, for a caller who may
// approve; known is false for anyone else, or when it could not be read.
func (h *Handler) pendingCount(r *http.Request, actor *Actor) (count int, known bool) {
	if h.Directory == nil || !actor.Can(identity.PermUsersApprove) {
		return 0, false
	}
	n, err := h.Directory.CountPrincipalsByStatus(r.Context(), identity.StatusPendingApproval)
	if err != nil {
		return 0, false
	}
	return n, true
}
