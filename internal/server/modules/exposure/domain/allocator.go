package domain

import (
	"crypto/rand"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
)

const defaultGracePeriod = 60 * time.Second

// PrefixAllocator owns live prefix leases, grace-period holds (HM-015..HM-018),
// random fallback (HM-011..HM-013), and per-principal quotas (LIM-001).
type PrefixAllocator struct {
	mu          sync.Mutex
	allocated   map[string]*allocation
	gracePeriod time.Duration
	reserved    func(string) bool
	randomFB    bool
	maxPerPrinc int
	now         func() time.Time
}

type allocation struct {
	prefix    string
	mode      contracts.PrefixMode
	credID    string
	principal string
	channel   contracts.ChannelHandle
	released  bool
	expires   time.Time
	noGrace   bool
}

// NewPrefixAllocator builds an in-memory prefix allocator.
func NewPrefixAllocator(reserved func(string) bool, grace time.Duration, randomFallback bool, clock func() time.Time) *PrefixAllocator {
	if grace <= 0 {
		grace = defaultGracePeriod
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &PrefixAllocator{
		allocated:   map[string]*allocation{},
		gracePeriod: grace,
		reserved:    reserved,
		randomFB:    randomFallback,
		now:         clock,
	}
}

// NormalizePrefix canonicalizes a requested prefix (HM-002).
func NormalizePrefix(p string) string {
	return strings.ToLower(strings.TrimSpace(p))
}

// GracePeriod reports the configured grace window (HM-015).
func (a *PrefixAllocator) GracePeriod() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.gracePeriod
}

// SetGracePeriod updates the grace period for subsequent releases.
func (a *PrefixAllocator) SetGracePeriod(d time.Duration) {
	if d <= 0 {
		d = defaultGracePeriod
	}
	a.mu.Lock()
	a.gracePeriod = d
	a.mu.Unlock()
}

// SetRandomFallback toggles server random fallback (HM-011).
func (a *PrefixAllocator) SetRandomFallback(on bool) {
	a.mu.Lock()
	a.randomFB = on
	a.mu.Unlock()
}

// SetMaxPerPrincipal sets the LIM-001 concurrent tunnel limit per principal (0 = unlimited).
func (a *PrefixAllocator) SetMaxPerPrincipal(n int) {
	if n < 0 {
		n = 0
	}
	a.mu.Lock()
	a.maxPerPrinc = n
	a.mu.Unlock()
}

// Allocate allocates, reclaims, or substitutes a prefix according to HM-009..HM-016 & LIM-001.
func (a *PrefixAllocator) Allocate(credID, principalID, requested string, mode contracts.PrefixMode, acceptRandomFallback bool) (contracts.AllocationResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()

	asked := requested
	requested = NormalizePrefix(requested)

	if !a.withinPrincipalBudgetLocked(principalID, requested, credID, now) {
		return contracts.AllocationResult{
			Requested: asked,
			Mode:      mode,
			Reason:    contracts.ErrTooManyTunnels.Error(),
		}, contracts.ErrTooManyTunnels
	}

	if mode == contracts.PrefixClaimed {
		if a.isUnavailableLocked(requested, now) {
			return contracts.AllocationResult{
				Requested: asked,
				Mode:      mode,
				Reason:    contracts.ErrPrefixUnavailable.Error(),
			}, contracts.ErrPrefixUnavailable
		}
		a.allocated[requested] = &allocation{
			prefix:    requested,
			mode:      mode,
			credID:    credID,
			principal: principalID,
			expires:   farFuture(),
		}
		return contracts.AllocationResult{Requested: asked, Allocated: requested, Mode: mode}, nil
	}

	// Ephemeral, purely random (HM-012).
	if requested == "" {
		gen, err := RandomPrefix()
		if err != nil {
			return contracts.AllocationResult{}, err
		}
		a.allocated[gen] = &allocation{
			prefix:    gen,
			mode:      mode,
			credID:    credID,
			principal: principalID,
			expires:   farFuture(),
		}
		return contracts.AllocationResult{Requested: "", Allocated: gen, Mode: mode}, nil
	}

	// Requested ephemeral: HM-016 same-credential reclaim inside grace.
	if e, ok := a.allocated[requested]; ok && e.released && e.credID == credID && !now.After(e.expires) {
		e.released = false
		e.noGrace = false
		e.expires = farFuture()
		return contracts.AllocationResult{
			Requested: asked,
			Allocated: requested,
			Mode:      mode,
			Reclaimed: true,
		}, nil
	}

	if !a.isUnavailableLocked(requested, now) {
		a.allocated[requested] = &allocation{
			prefix:    requested,
			mode:      mode,
			credID:    credID,
			principal: principalID,
			expires:   farFuture(),
		}
		return contracts.AllocationResult{Requested: asked, Allocated: requested, Mode: mode}, nil
	}

	// Conflict: random fallback requires both server support and client acceptance (HM-011).
	if a.randomFB && acceptRandomFallback {
		gen, err := RandomPrefix()
		if err != nil {
			return contracts.AllocationResult{}, err
		}
		sub := requested + "-" + gen
		a.allocated[sub] = &allocation{
			prefix:    sub,
			mode:      mode,
			credID:    credID,
			principal: principalID,
			expires:   farFuture(),
		}
		return contracts.AllocationResult{Requested: asked, Allocated: sub, Mode: mode}, nil
	}

	return contracts.AllocationResult{
		Requested:    asked,
		Mode:         mode,
		Reason:       contracts.ErrPrefixUnavailable.Error(),
		NoSubstitute: acceptRandomFallback && !a.randomFB,
	}, contracts.ErrPrefixUnavailable
}

func (a *PrefixAllocator) isUnavailableLocked(prefix string, now time.Time) bool {
	if prefix == "" {
		return true
	}
	if a.reserved != nil && a.reserved(prefix) {
		return true
	}
	if e, ok := a.allocated[prefix]; ok {
		if e.released && now.After(e.expires) {
			return false
		}
		return true
	}
	return false
}

// AttachChannel binds a live channel handle to an allocated prefix.
func (a *PrefixAllocator) AttachChannel(prefix, credID string, ch contracts.ChannelHandle) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e, ok := a.allocated[NormalizePrefix(prefix)]; ok && e.credID == credID {
		e.channel = ch
	}
}

// ReleaseImmediatelyOnClose marks one prefix to bypass grace when closed (CN-055).
func (a *PrefixAllocator) ReleaseImmediatelyOnClose(prefix, credID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.allocated[NormalizePrefix(prefix)]
	if !ok || e.credID != credID {
		return false
	}
	e.noGrace = true
	return true
}

// ReleaseAllOfCredentialOnClose marks all ephemeral prefixes of credID to bypass grace.
func (a *PrefixAllocator) ReleaseAllOfCredentialOnClose(credID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, e := range a.allocated {
		if e.credID == credID && e.mode != contracts.PrefixClaimed {
			e.noGrace = true
			n++
		}
	}
	return n
}

// ReleaseAllOfPrincipalOnClose marks all ephemeral prefixes of principalID to bypass grace.
func (a *PrefixAllocator) ReleaseAllOfPrincipalOnClose(principalID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, e := range a.allocated {
		if e.principal == principalID && e.mode != contracts.PrefixClaimed {
			e.noGrace = true
			n++
		}
	}
	return n
}

// Release moves an ephemeral prefix into grace (HM-015) or frees it immediately if noGrace (CN-055).
// Returns the effective grace duration applied (0 if freed immediately or claimed).
func (a *PrefixAllocator) Release(prefix, credID string) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := NormalizePrefix(prefix)
	e, ok := a.allocated[key]
	if !ok || e.mode == contracts.PrefixClaimed {
		return 0
	}
	if e.credID != credID {
		return 0
	}
	if e.noGrace {
		delete(a.allocated, key)
		return 0
	}
	e.released = true
	e.expires = a.now().Add(a.gracePeriod)
	e.channel = nil
	return a.gracePeriod
}

// Serveable reports (live, exists) for data-plane routing (HM-017: false, true -> 503).
func (a *PrefixAllocator) Serveable(prefix string) (live bool, exists bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.allocated[NormalizePrefix(prefix)]
	if !ok {
		return false, false
	}
	if e.released {
		if a.now().After(e.expires) {
			return false, false
		}
		return false, true
	}
	return e.channel != nil, true
}

// Cleanup removes grace-expired ephemeral entries.
func (a *PrefixAllocator) Cleanup(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, e := range a.allocated {
		if e.released && now.After(e.expires) {
			delete(a.allocated, k)
		}
	}
}

func (a *PrefixAllocator) withinPrincipalBudgetLocked(principalID, requested, credID string, now time.Time) bool {
	if a.maxPerPrinc <= 0 || principalID == "" {
		return true
	}
	if requested != "" {
		if e, ok := a.allocated[requested]; ok && e.credID == credID && !now.After(e.expires) {
			return true
		}
	}
	held := 0
	for _, e := range a.allocated {
		if e.principal != principalID {
			continue
		}
		if e.released && now.After(e.expires) {
			continue
		}
		held++
	}
	return held < a.maxPerPrinc
}

// RandomPrefix generates an 8-character lowercase Crockford base32 prefix (40 bits, SEC-004).
func RandomPrefix() (string, error) {
	const crockford = "0123456789abcdefghjkmnpqrstvwxyz"
	var b [5]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("exposure: random prefix: %w", err)
	}
	var out [8]byte
	bits := uint64(b[0])<<32 | uint64(b[1])<<24 | uint64(b[2])<<16 | uint64(b[3])<<8 | uint64(b[4])
	for i := 7; i >= 0; i-- {
		out[i] = crockford[bits&0x1f]
		bits >>= 5
	}
	return string(out[:]), nil
}

func farFuture() time.Time { return time.Unix(1<<31, 0).UTC() }
