package console

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"net/http"
	"sort"
	"strconv"
	"time"

	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	exposurecontracts "github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
)

const (
	eventHello       = "hello"
	eventConnections = "connections"
	eventPending     = "pending_users"
	eventHeartbeat   = "heartbeat"
	eventEnd         = "end"
)

type streamEvent struct {
	Type            string `json:"type"`
	Node            string `json:"node,omitempty"`
	IntervalSeconds int    `json:"interval_seconds,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

// CloseStreams ends every open /v1/console/events stream during graceful shutdown.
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

const (
	kickKeyPrincipalPrefix = "principal:"
	kickKeySessionPrefix   = "session:"
)

func (h *Handler) ensureEventSubs() {
	if h.Events == nil {
		return
	}
	h.eventSubOnce.Do(func() {
		foundation.Subscribe(h.Events, func(_ context.Context, ev accesscontracts.SessionRevokedEvent) {
			if ev.SessionID != "" {
				h.notifyKickKey(kickKeySessionPrefix + ev.SessionID)
				return
			}
			if ev.PrincipalID != "" {
				h.notifyKickKey(kickKeyPrincipalPrefix + ev.PrincipalID)
			}
		})
		foundation.Subscribe(h.Events, func(_ context.Context, ev accesscontracts.PrincipalSuspendedEvent) {
			if ev.PrincipalID != "" {
				h.notifyKickKey(kickKeyPrincipalPrefix + ev.PrincipalID)
			}
		})
		foundation.Subscribe(h.Events, func(_ context.Context, ev accesscontracts.PrincipalDeletedEvent) {
			if ev.PrincipalID != "" {
				h.notifyKickKey(kickKeyPrincipalPrefix + ev.PrincipalID)
			}
		})
	})
}

func (h *Handler) registerSessionKick(principalID, sessionID string) (<-chan struct{}, func()) {
	h.ensureEventSubs()
	ch := make(chan struct{}, 1)
	var keys []string
	if principalID != "" {
		keys = append(keys, kickKeyPrincipalPrefix+principalID)
	}
	if sessionID != "" {
		keys = append(keys, kickKeySessionPrefix+sessionID)
	}
	h.streamsMu.Lock()
	if h.streamKicks == nil {
		h.streamKicks = map[string]map[chan struct{}]struct{}{}
	}
	for _, k := range keys {
		if h.streamKicks[k] == nil {
			h.streamKicks[k] = map[chan struct{}]struct{}{}
		}
		h.streamKicks[k][ch] = struct{}{}
	}
	h.streamsMu.Unlock()

	return ch, func() {
		h.streamsMu.Lock()
		for _, k := range keys {
			if m := h.streamKicks[k]; m != nil {
				delete(m, ch)
				if len(m) == 0 {
					delete(h.streamKicks, k)
				}
			}
		}
		h.streamsMu.Unlock()
	}
}

func (h *Handler) notifyKickKey(key string) {
	h.streamsMu.Lock()
	defer h.streamsMu.Unlock()
	for ch := range h.streamKicks[key] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// handleEvents streams CN-075 NDJSON change notices for one authenticated browser session.
func (h *Handler) handleEvents(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if actor.SessionID == "" {
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
			"the event stream belongs to a console session")
		return
	}
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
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
	if h.Live != nil {
		feed, stopWatch := h.Live.Watch()
		defer stopWatch()
		changes = feed
	}

	// Immediate session/suspension kick notifications via a single process-wide
	// EventBus subscription routed to active stream waiters (zero per-request leak).
	sessionEnded, unregisterKick := h.registerSessionKick(actor.Account.ID, actor.SessionID)
	defer unregisterKick()

	token := bearerToken(r)
	interval := h.pollInterval(r.Context())
	if interval <= 0 {
		interval = 5 * time.Second
	}
	shown := h.shownConnections(actor)
	pending, pendingKnown := h.pendingDigest(r.Context(), actor)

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
		case <-sessionEnded:
			send(streamEvent{Type: eventEnd, Reason: "session"})
			return
		case owner := <-changes:
			if !actor.CanActOn(foundation.PermTunnelsRead, owner) {
				continue
			}
			shown = h.shownConnections(actor)
			if !send(streamEvent{Type: eventConnections}) {
				return
			}
		case <-ticker.C:
			next, ok := h.reauthoriseStream(r.Context(), token)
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
			if digest, known := h.pendingDigest(r.Context(), actor); known && (!pendingKnown || digest != pending) {
				changed := pendingKnown
				pending, pendingKnown = digest, true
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

func (h *Handler) reauthoriseStream(ctx context.Context, token string) (*Actor, bool) {
	if h.Access == nil {
		return nil, false
	}
	acc, sid, err := h.Access.VerifyAccessToken(ctx, token)
	if err != nil || acc.Status != accesscontracts.StatusActive {
		return nil, false
	}
	perms := make(map[string]bool, len(acc.Permissions))
	for _, p := range acc.Permissions {
		perms[p] = true
	}
	return &Actor{Account: acc, SessionID: sid, Permissions: perms}, true
}

func (h *Handler) shownConnections(actor *Actor) uint64 {
	if h.Live == nil || actor == nil {
		return 0
	}
	var conns []exposurecontracts.LiveTunnel
	switch {
	case actor.Can(foundation.PermTunnelsReadAny):
		conns = h.Live.List()
	case actor.Can(foundation.PermTunnelsRead):
		conns = h.Live.ByPrincipal(actor.Account.ID)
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

func (h *Handler) pendingDigest(ctx context.Context, actor *Actor) (uint64, bool) {
	if h.Access == nil || actor == nil || !actor.Can(foundation.PermUsersApprove) {
		return 0, false
	}
	list, err := h.Access.ListAccounts(ctx, accesscontracts.StatusPendingApproval)
	if err != nil {
		return 0, false
	}
	ids := make([]string, len(list))
	for i, acc := range list {
		ids[i] = acc.ID
	}
	sort.Strings(ids)
	sum := fnv.New64a()
	for _, id := range ids {
		sum.Write([]byte(id))
		sum.Write([]byte{0})
	}
	return sum.Sum64(), true
}
