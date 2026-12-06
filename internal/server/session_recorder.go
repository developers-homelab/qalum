package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server/routing"
)

// session_recorder.go turns a live Control Channel into the durable session
// row §19.4 is written against.
//
// The schema, the store and the audit service all existed; nothing called
// them. routing.NewSessionStore had no caller outside its own tests, and
// audit.Record was reached only from the local-login handler, which the router
// never dispatched to. A full run of the deployed server -- six tunnels, two
// rejected credentials, several allocations and a refusal -- left both tables
// empty, so every AUD-001..AUD-015 item rested on rows that were never
// inserted.

// AuditRecorder is the subset of the audit service this package needs. Kept as
// an interface so the server does not depend on the audit implementation and
// so tests can assert on what was recorded.
type AuditRecorder interface {
	Record(ctx context.Context, principalID, credentialID, eventType string, detail map[string]interface{}) error
}

// Audit event types recorded from this package. They mirror the audit
// package's constants; duplicating the strings here keeps the dependency at
// the interface above.
const (
	auditAuthSuccess    = "auth_success"
	auditAuthFailure    = "auth_failure"
	auditPrefixClaimed  = "prefix_claimed"
	auditPrefixReleased = "prefix_released"
)

// LifecycleMetrics is the subset of the metrics registry the Control Channel
// and the wire loop move. Kept as an interface for the same reason as
// AuditRecorder: the lifecycle should not depend on the exposition format.
type LifecycleMetrics interface {
	IncActiveChannels()
	DecActiveChannels()
	IncActiveTunnels()
	DecActiveTunnels()
}

// SessionTracker maps a live tunnel to the session row it opened, so a
// reconnect inside the grace period can update that row (AUD-003) instead of
// opening a second one for the same tunnel.
type SessionTracker struct {
	mu sync.Mutex
	// keyed by credential + allocated prefix: HM-016 lets only the same
	// credential reclaim, so that pair identifies the tunnel.
	open map[string]trackedSession
}

// trackedSession remembers a session id for as long as its prefix could still
// be reclaimed.
//
// The entry cannot simply be dropped when the channel closes: HM-015 keeps the
// prefix for its owner through the grace window, and a reconnect inside that
// window has to find the row it already opened (AUD-003). It cannot be kept
// forever either, or a long-running server accumulates one entry per ephemeral
// prefix it has ever allocated. So it is kept exactly as long as the prefix
// remains reclaimable.
type trackedSession struct {
	id string
	// keepUntil is zero while the tunnel is live, and the end of the grace
	// window once it has closed.
	keepUntil time.Time
}

func NewSessionTracker() *SessionTracker {
	return &SessionTracker{open: map[string]trackedSession{}}
}

func sessionKey(credID, prefix string) string { return credID + "\x00" + prefix }

func (t *SessionTracker) get(credID, prefix string) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := sessionKey(credID, prefix)
	e, ok := t.open[key]
	if !ok {
		return "", false
	}
	if !e.keepUntil.IsZero() && time.Now().After(e.keepUntil) {
		delete(t.open, key)
		return "", false
	}
	return e.id, true
}

func (t *SessionTracker) put(credID, prefix, sessionID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneLocked()
	t.open[sessionKey(credID, prefix)] = trackedSession{id: sessionID}
}

// retire marks the session closed but still reclaimable until grace elapses.
func (t *SessionTracker) retire(credID, prefix string, grace time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := sessionKey(credID, prefix)
	e, ok := t.open[key]
	if !ok {
		return
	}
	if grace <= 0 {
		delete(t.open, key)
		return
	}
	e.keepUntil = time.Now().Add(grace)
	t.open[key] = e
	t.pruneLocked()
}

func (t *SessionTracker) pruneLocked() {
	now := time.Now()
	for k, e := range t.open {
		if !e.keepUntil.IsZero() && now.After(e.keepUntil) {
			delete(t.open, k)
		}
	}
}

// newSessionID returns an opaque identifier for a session row.
func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// clientInfo is the originating address recorded on the session (AUD-001) and
// whether it came from a trusted hop (TP-004). It travels on the context
// because WireLoop.Serve is handed a connection, not a request.
type clientInfo struct {
	Address string
	Trusted bool
}

type clientInfoKey struct{}

func withClientInfo(ctx context.Context, info clientInfo) context.Context {
	return context.WithValue(ctx, clientInfoKey{}, info)
}

func clientInfoFrom(ctx context.Context) clientInfo {
	if v, ok := ctx.Value(clientInfoKey{}).(clientInfo); ok {
		return v
	}
	return clientInfo{}
}

// openSession inserts the row for a newly allocated tunnel, or updates the
// existing row when the client reclaimed a prefix still in grace (AUD-003).
// A recording failure is reported to the caller's logger rather than failing
// the tunnel: refusing to serve because the audit write failed would turn an
// observability fault into an outage.
func openSession(
	ctx context.Context,
	store routing.SessionStore,
	tracker *SessionTracker,
	credID, principalID, label string,
	res routing.AllocationResult,
) (string, error) {
	if store == nil {
		return "", nil
	}
	if res.Reclaimed && tracker != nil {
		if id, ok := tracker.get(credID, res.Allocated); ok {
			return id, store.UpdateSessionOnReclaim(ctx, id)
		}
	}
	info := clientInfoFrom(ctx)
	rec := &routing.SessionRecord{
		ID:                     newSessionID(),
		PrincipalID:            principalID,
		PrincipalLabelSnapshot: label,
		CredentialID:           credID,
		RequestedPrefix:        res.Requested,
		AllocatedPrefix:        res.Allocated,
		StartedAt:              time.Now().UTC(),
		ClientAddress:          info.Address,
		ClientAddressTrusted:   info.Trusted,
	}
	if err := store.InsertSession(ctx, rec); err != nil {
		return "", err
	}
	if tracker != nil {
		tracker.put(credID, res.Allocated, rec.ID)
	}
	return rec.ID, nil
}

// closeSession stamps the row with its end time, reason and counters. It uses
// its own context: the request context is already cancelled by the time a
// channel closes, and a session that never gets an ended_at is exactly the
// unreconciled row AUD-002 is about.
func closeSession(
	store routing.SessionStore,
	tracker *SessionTracker,
	sessionID, credID, prefix, reason string,
	grace time.Duration,
	bytesIn, bytesOut, requests int64,
) error {
	if store == nil || sessionID == "" {
		return nil
	}
	if tracker != nil {
		tracker.retire(credID, prefix, grace)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return store.UpdateSessionOnClose(ctx, sessionID, time.Now().UTC(), reason, bytesIn, bytesOut, requests)
}

// recordAudit writes one audit event for this channel, if auditing is wired.
// A failure is logged, never propagated: the tunnel is already serving, and
// an audit-store fault should not become an outage.
func (l *ChannelWireLoop) recordAudit(ctx context.Context, cred *identity.Credential, event string, detail map[string]interface{}) {
	if l.Audit == nil || cred == nil {
		return
	}
	if err := l.Audit.Record(ctx, cred.PrincipalID, cred.ID, event, detail); err != nil && l.Logger != nil {
		l.Logger.Error("audit event not recorded", "event", event, "error", err)
	}
}

// finishSession stamps the session row and records the release.
func (l *ChannelWireLoop) finishSession(cred *identity.Credential, prefix, reason string) {
	grace := time.Duration(0)
	if l.Prefixes != nil {
		grace = l.Prefixes.GracePeriod()
	}
	if err := closeSession(l.Sessions, l.Tracker, l.sessionID, cred.ID, prefix, reason, grace,
		l.bytesIn.Load(), l.bytesOut.Load(), l.requests.Load()); err != nil && l.Logger != nil {
		l.Logger.Error("session not closed", "error", err, "session_id", l.sessionID)
	}
	auditCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	l.recordAudit(auditCtx, cred, auditPrefixReleased, map[string]interface{}{
		"prefix":   prefix,
		"reason":   reason,
		"requests": l.requests.Load(),
	})
}

// closeReason distinguishes an orderly shutdown from a client that vanished,
// which is the distinction AUD-002 asks the end_reason column to carry.
func closeReason(ctx context.Context, err error) string {
	if ctx.Err() != nil {
		return "server_shutdown"
	}
	if err == nil {
		return "closed"
	}
	if isClosedErr(err) {
		return "client_disconnected"
	}
	return "error"
}
