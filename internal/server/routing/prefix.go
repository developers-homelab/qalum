package routing

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// PrefixMode is HM-010's allocation mode.
type PrefixMode int

const (
	PrefixEphemeral PrefixMode = iota
	PrefixClaimed
)

// String names the mode for audit detail and logs. The wire already uses these
// spellings ("claimed" in the register frame), so they are the stable ones.
func (m PrefixMode) String() string {
	if m == PrefixClaimed {
		return "claimed"
	}
	return "ephemeral"
}

// AllocationResult is the outcome of a prefix request (HM-009).
type AllocationResult struct {
	Requested string
	Allocated string
	Mode      PrefixMode
	Reason    string // populated on refusal
	// Reclaimed reports that the caller took back a prefix it still held in
	// grace rather than being allocated a new one. AUD-003 turns on the
	// distinction: a reconnect inside the grace window updates the existing
	// session rather than opening a second one for the same tunnel.
	Reclaimed bool
	// NoSubstitute is set on a refusal to a caller that accepted a substitute
	// when this server has random fallback disabled (HM-011). It depends on
	// the server's setting and the caller's request only, never on why the
	// prefix was unavailable, so it is the same for every prefix (HM-013).
	NoSubstitute bool
}

// PrefixAllocator owns the live prefix table. It coordinates with the tunnel
// registry conceptually; here it is the source of truth for allocated prefixes
// and grace-period state.
type PrefixAllocator struct {
	mu          sync.Mutex
	allocated   map[string]*allocation // allocated prefix -> entry
	gracePeriod time.Duration          // HM-015, default 60s
	reserved    func(string) bool      // HM-006 reserved label check
	randomFB    bool                   // server random-fallback enabled (HM-011)
	maxPerPrinc int                    // LIM-001, 0 = unlimited
}

type allocation struct {
	prefix    string
	mode      PrefixMode
	credID    string
	principal string
	channel   identity.Channel
	released  bool // in grace period
	expires   time.Time
	// noGrace skips the grace window when this allocation is released
	// (CN-055): set when the tunnel was closed on purpose rather than lost.
	noGrace bool
}

// NewPrefixAllocator builds the allocator. grace defaults to 60s (HM-015).
func NewPrefixAllocator(reserved func(string) bool, grace time.Duration, randomFallback bool) *PrefixAllocator {
	if grace <= 0 {
		grace = 60 * time.Second
	}
	return &PrefixAllocator{
		allocated:   map[string]*allocation{},
		gracePeriod: grace,
		reserved:    reserved,
		randomFB:    randomFallback,
	}
}

// GracePeriod reports the configured grace window (HM-015). The data plane
// uses it as the Retry-After hint so the caller is told to come back when the
// prefix could actually be live again.
func (a *PrefixAllocator) GracePeriod() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.gracePeriod
}

// SetGracePeriod changes the grace window (HM-015) for prefixes released from
// now on; zero or less is the 60s default.
func (a *PrefixAllocator) SetGracePeriod(d time.Duration) {
	if d <= 0 {
		d = 60 * time.Second
	}
	a.mu.Lock()
	a.gracePeriod = d
	a.mu.Unlock()
}

// SetRandomFallback turns the server's random-prefix fallback (HM-011) on or
// off for allocations from now on.
func (a *PrefixAllocator) SetRandomFallback(on bool) {
	a.mu.Lock()
	a.randomFB = on
	a.mu.Unlock()
}

// ErrPrefixUnavailable is a uniform refusal — HM-013 forbids distinguishing
// taken/reserved/policy-refused.
var ErrPrefixUnavailable = errors.New("prefix not available")

// Allocate handles a prefix request (HM-009/HM-010). requested == "" means
// purely random (HM-012). The mode determines ephemeral vs claimed behaviour.
// On conflict:
//   - claimed (HM-010): always rejected, never substituted
//   - ephemeral: refused unless server random-fallback + client accepts (HM-011)
func (a *PrefixAllocator) Allocate(credID, principalID, requested string, mode PrefixMode, acceptRandomFallback bool) (AllocationResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()

	// A prefix becomes a DNS label, and HM-002 lowercases every authority
	// before resolving it. Normalising here -- once, at the only place a
	// prefix is allocated -- is what keeps the key the data plane looks up
	// equal to the key that was registered. The allocated form is canonical;
	// the requested form is reported as the caller wrote it, so HM-009 can
	// still show what was asked for beside what was given.
	asked := requested
	requested = normalizePrefix(requested)

	// LIM-001: one principal cannot take an unbounded share of the prefix
	// space. Reclaiming a prefix already held is not a new allocation, so the
	// count is taken before the reclaim paths below.
	if !a.withinPrincipalBudgetLocked(principalID, requested, credID, now) {
		return AllocationResult{Requested: asked, Mode: mode, Reason: ErrTooManyTunnels.Error()}, ErrTooManyTunnels
	}

	if mode == PrefixClaimed {
		// HM-010: never substituted. If taken/reserved/refused → uniform refusal.
		if a.isUnavailableLocked(requested, now) {
			return AllocationResult{Requested: asked, Mode: mode, Reason: ErrPrefixUnavailable.Error()}, ErrPrefixUnavailable
		}
		a.allocated[strings.ToLower(requested)] = &allocation{
			prefix: requested, mode: mode, credID: credID, principal: principalID,
			expires: farFuture(),
		}
		return AllocationResult{Requested: asked, Allocated: requested, Mode: mode}, nil
	}

	// Ephemeral.
	if requested == "" {
		// HM-012: purely random, no semantic portion.
		gen, err := RandomPrefix()
		if err != nil {
			return AllocationResult{}, err
		}
		a.allocated[gen] = &allocation{
			prefix: gen, mode: mode, credID: credID, principal: principalID,
			expires: farFuture(),
		}
		return AllocationResult{Requested: "", Allocated: gen, Mode: mode}, nil
	}
	// Requested ephemeral.
	// HM-016: if THIS credential held the prefix and it's in grace, reclaim it
	// (same credential only; another credential, even same principal, cannot).
	key := strings.ToLower(requested)
	if e, ok := a.allocated[key]; ok && e.released && e.credID == credID && !now.After(e.expires) {
		e.released = false
		e.expires = farFuture()
		return AllocationResult{Requested: asked, Allocated: requested, Mode: mode, Reclaimed: true}, nil
	}
	if !a.isUnavailableLocked(requested, now) {
		a.allocated[key] = &allocation{
			prefix: requested, mode: mode, credID: credID, principal: principalID,
			expires: farFuture(),
		}
		return AllocationResult{Requested: asked, Allocated: requested, Mode: mode}, nil
	}
	// Conflict: random fallback requires both server support and client accept.
	if a.randomFB && acceptRandomFallback {
		gen, err := RandomPrefix()
		if err != nil {
			return AllocationResult{}, err
		}
		sub := requested + "-" + gen
		a.allocated[strings.ToLower(sub)] = &allocation{
			prefix: sub, mode: mode, credID: credID, principal: principalID,
			expires: farFuture(),
		}
		return AllocationResult{Requested: asked, Allocated: sub, Mode: mode}, nil
	}
	// HM-013: uniform refusal. HM-011: a caller that accepted a substitute is
	// told the server does not make one, which is all this branch can mean
	// for it -- a server with fallback enabled substituted above.
	return AllocationResult{
		Requested: asked, Mode: mode, Reason: ErrPrefixUnavailable.Error(),
		NoSubstitute: acceptRandomFallback && !a.randomFB,
	}, ErrPrefixUnavailable
}

// normalizePrefix is the canonical form of a prefix: trimmed and lowercased,
// matching what HM-002 does to the label in an authority. Every prefix the
// allocator stores or returns has been through it.
func normalizePrefix(p string) string {
	return strings.ToLower(strings.TrimSpace(p))
}

// isUnavailableLocked reports whether prefix is taken, reserved, or refused by
// policy. HM-013 forbids distinguishing them, so this is a single boolean.
func (a *PrefixAllocator) isUnavailableLocked(prefix string, now time.Time) bool {
	if prefix == "" {
		return true // empty not allowed for claimed
	}
	if a.reserved != nil && a.reserved(prefix) {
		return true
	}
	if e, ok := a.allocated[strings.ToLower(prefix)]; ok {
		// In grace period: still unavailable to others (HM-016).
		if e.released && now.After(e.expires) {
			// Grace expired: reclaimable.
			return false
		}
		return true
	}
	return false
}

// ReleaseImmediatelyOnClose marks a prefix to be freed outright when its
// channel closes, instead of being held for the grace period (CN-055).
//
// The grace window exists so an unintended disconnect can reclaim its hostname
// (HM-015). A close somebody asked for from the console is not one, and holding
// the prefix afterwards makes the next question "why does the URL still return
// 503".
//
// It marks rather than deletes because the wire loop owns the shutdown
// sequence: releasing the prefix here would open a window in which another
// client could take it while the closing loop still holds the mux for it, and
// that loop's Clear would then remove the new tunnel's mux.
func (a *PrefixAllocator) ReleaseImmediatelyOnClose(prefix, credID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.allocated[normalizePrefix(prefix)]
	if !ok || e.credID != credID {
		return false
	}
	e.noGrace = true
	return true
}

// ReleaseAllOfCredentialOnClose marks every prefix a credential holds to be
// freed outright rather than held in grace, and reports how many.
//
// The grace window exists so a client that dropped can reclaim its own prefix
// on reconnect (HM-015). A revoked credential is the one case where that
// cannot happen: it was just made permanently unusable, so holding its names
// for it serves nobody and locks their owner out of them. CN-055 already had
// the mechanism -- "closed on purpose rather than lost" -- and only the
// console's close button was using it.
func (a *PrefixAllocator) ReleaseAllOfCredentialOnClose(credID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	var n int
	for _, e := range a.allocated {
		if e.credID == credID && e.mode != PrefixClaimed {
			e.noGrace = true
			n++
		}
	}
	return n
}

// Release moves an ephemeral prefix into the grace period (HM-015). Claimed
// prefixes are unaffected by release (HM-018).
func (a *PrefixAllocator) Release(prefix string, credID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := normalizePrefix(prefix)
	e, ok := a.allocated[key]
	if !ok || e.mode == PrefixClaimed {
		return // HM-018
	}
	if e.credID != credID {
		return // not the owner
	}
	if e.noGrace {
		// CN-055: freed outright, so the name is available again the moment
		// the tunnel it belonged to is gone.
		delete(a.allocated, key)
		return
	}
	e.released = true
	e.expires = time.Now().Add(a.gracePeriod)
	e.channel = nil
}

// Reclaim lets the same credential reclaim its prefix within the grace period
// (HM-016). It MUST NOT be allocatable to another credential — including one
// belonging to the same principal — during grace.
func (a *PrefixAllocator) Reclaim(prefix, credID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := strings.ToLower(prefix)
	e, ok := a.allocated[key]
	if !ok || !e.released {
		return false
	}
	if time.Now().After(e.expires) {
		return false // grace expired
	}
	if e.credID != credID {
		return false // HM-016: same credential only
	}
	e.released = false
	e.expires = farFuture()
	return true
}

// Serveable reports whether a prefix currently has a live channel attached
// (used by the data plane to choose 503 vs 200). A prefix inside its grace
// window returns (false, true) — no live channel but the prefix exists
// (HM-017 → 503).
//
// A prefix whose grace has run out returns (false, false), the same as one
// that never existed. It used to answer "in grace" for as long as the process
// ran, because the check looked at `released` and never at `expires`: the
// allocator would happily hand the name to somebody else while the data plane
// went on telling every caller of the old address to retry in fifteen seconds,
// for a tunnel that was not coming back.
func (a *PrefixAllocator) Serveable(prefix string) (live bool, exists bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := strings.ToLower(prefix)
	e, ok := a.allocated[key]
	if !ok {
		return false, false
	}
	if e.released {
		if time.Now().After(e.expires) {
			// The grace window is over. The name is free -- Allocate would
			// give it to the next caller -- so the honest answer here is that
			// there is no tunnel for this host.
			return false, false
		}
		// HM-017: during grace, exists but not live → caller returns 503.
		return false, true
	}
	return e.channel != nil, true
}

// AttachChannel binds a live channel to a prefix for request forwarding.
func (a *PrefixAllocator) AttachChannel(prefix, credID string, ch identity.Channel) {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := strings.ToLower(prefix)
	if e, ok := a.allocated[key]; ok && e.credID == credID {
		e.channel = ch
	}
}

// ChannelFor returns the live channel for a prefix, if any.
func (a *PrefixAllocator) ChannelFor(prefix string) identity.Channel {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := strings.ToLower(prefix)
	if e, ok := a.allocated[key]; ok && !e.released {
		return e.channel
	}
	return nil
}

// RandomPrefix returns a random prefix satisfying SEC-004: >=40 bits of
// entropy, 8 Crockford base32 characters. It is NOT access control.
//
// Lowercase, because the value becomes a DNS label and HM-002 lowercases every
// authority before resolving it. Crockford is canonically written uppercase,
// and emitting it that way made every randomly allocated tunnel unreachable:
// the client printed HOST.tunnel.example.com, the resolver looked up
// "host", and the registry held "HOST".
func RandomPrefix() (string, error) {
	// 40 bits = 5 bytes; 8 base32 chars (5 bits/char) = 40 bits.
	const crockford = "0123456789abcdefghjkmnpqrstvwxyz"
	var b [5]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("random prefix: %w", err)
	}
	var out [8]byte
	// Pack 40 bits from b into 8 5-bit groups (big-endian).
	bits := uint64(b[0])<<32 | uint64(b[1])<<24 | uint64(b[2])<<16 | uint64(b[3])<<8 | uint64(b[4])
	for i := 7; i >= 0; i-- {
		out[i] = crockford[bits&0x1f]
		bits >>= 5
	}
	return string(out[:]), nil
}

// StartCleanup sweeps grace-expired allocations until ctx is done, so an
// entry that nobody asks about again does not sit in the table for the life of
// the process. Serveable and Allocate both treat an expired entry as gone, so
// this is housekeeping rather than correctness -- but a table that only ever
// grows is its own kind of fault.
func (a *PrefixAllocator) StartCleanup(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = time.Minute
	}
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				a.Cleanup(now)
			}
		}
	}()
}

// Cleanup removes grace-expired ephemeral allocations (housekeeping).
func (a *PrefixAllocator) Cleanup(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, e := range a.allocated {
		if e.released && now.After(e.expires) {
			delete(a.allocated, k)
		}
	}
}

func farFuture() time.Time { return time.Unix(1<<31, 0).UTC() }

// SetMaxPerPrincipal bounds how many prefixes one principal may hold at once
// (LIM-001). Zero, the zero value, means unlimited.
func (a *PrefixAllocator) SetMaxPerPrincipal(n int) {
	a.mu.Lock()
	a.maxPerPrinc = n
	a.mu.Unlock()
}

// ErrTooManyTunnels is the refusal when a principal is at its LIM-001 budget.
// It is distinct from ErrPrefixUnavailable: HM-013 requires refusals about a
// *prefix* to be uniform so they cannot be used to probe what is taken, and
// this one says nothing about any prefix -- only about the caller's own usage,
// which the caller already knows.
var ErrTooManyTunnels = errors.New("prefix budget exhausted for this identity")

// withinPrincipalBudgetLocked reports whether principalID may take one more
// prefix. Reclaiming a prefix the same credential still holds in grace does
// not count against the budget, since it is not a new allocation.
func (a *PrefixAllocator) withinPrincipalBudgetLocked(principalID, requested, credID string, now time.Time) bool {
	if a.maxPerPrinc <= 0 || principalID == "" {
		return true
	}
	if requested != "" {
		if e, ok := a.allocated[strings.ToLower(requested)]; ok && e.credID == credID && !now.After(e.expires) {
			return true // reclaim or re-registration, not an additional prefix
		}
	}
	held := 0
	for _, e := range a.allocated {
		if e.principal != principalID {
			continue
		}
		if e.released && now.After(e.expires) {
			continue // grace expired; the prefix is no longer theirs
		}
		held++
	}
	return held < a.maxPerPrinc
}
