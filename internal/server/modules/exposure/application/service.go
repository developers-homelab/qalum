package application

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/exposure/domain"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// Options configures a standalone in-memory exposure Service (also used by unit tests).
type Options struct {
	ControlHost     string
	Domains         []contracts.Domain
	GracePeriod     time.Duration
	RandomFallback  bool
	MaxPerPrincipal int
	Clock           func() time.Time
	Events          *foundation.EventBus
	Verifier        accesscontracts.TunnelCredentialVerifier
	Settings        accesscontracts.SettingsService
}

type liveEntry struct {
	meta     contracts.LiveTunnel
	counters contracts.CounterSource
	closing  string
	channel  contracts.ChannelHandle
}

type trackedSession struct {
	id        string
	keepUntil time.Time
}

type trackedChannel struct {
	principalID string
	handle      contracts.ChannelHandle
}

// Service implements contracts.ExposurePort and contracts.LiveTunnelQueryPort
// purely in memory (zero SQL).
type Service struct {
	resolver  *domain.HostResolver
	allocator *domain.PrefixAllocator
	events    *foundation.EventBus
	verifier  accesscontracts.TunnelCredentialVerifier
	settings  accesscontracts.SettingsService
	now       func() time.Time

	mu       sync.RWMutex
	entries  map[string]*liveEntry
	watchers map[chan string]struct{}
	channels map[contracts.ChannelHandle]trackedChannel

	sessionMu sync.Mutex
	sessions  map[string]trackedSession
}

// NewService wires exposure from foundation.Stack and access contracts,
// subscribing to identity/credential/settings events on foundation.EventBus.
func NewService(
	stack *foundation.Stack,
	verifier accesscontracts.TunnelCredentialVerifier,
	settingsSvc accesscontracts.SettingsService,
) *Service {
	domains := make([]contracts.Domain, 0, len(stack.Config.Domains))
	for _, d := range stack.Config.Domains {
		domains = append(domains, contracts.Domain{
			ID:             d.ID,
			Host:           d.Host,
			Default:        d.Default,
			ReservedLabels: append([]string(nil), d.ReservedLabels...),
		})
	}
	grace := stack.Config.Tunnels.GracePeriod
	randomFB := stack.Config.Tunnels.RandomFallback
	maxPerPrinc := stack.Config.Limits.MaxTunnelsPerIdentity
	if settingsSvc != nil {
		ctx := context.Background()
		if list, err := settingsSvc.ListDomains(ctx); err == nil && len(list) > 0 {
			domains = mapSettingDomains(list)
		}
		if d := settingsSvc.Duration(ctx, "tunnels.gracePeriod"); d > 0 {
			grace = d
		}
		randomFB = settingsSvc.Bool(ctx, "tunnels.randomFallback")
		maxPerPrinc = settingsSvc.Int(ctx, "limits.maxTunnelsPerIdentity")
	}
	return NewInMemoryService(Options{
		ControlHost:     stack.Config.Control.Host,
		Domains:         domains,
		GracePeriod:     grace,
		RandomFallback:  randomFB,
		MaxPerPrincipal: maxPerPrinc,
		Clock:           stack.Clock,
		Events:          stack.Events,
		Verifier:        verifier,
		Settings:        settingsSvc,
	})
}

// NewInMemoryService constructs a zero-SQL exposure Service from explicit Options.
func NewInMemoryService(opts Options) *Service {
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	res := domain.NewHostResolver(opts.ControlHost, opts.Domains)
	alloc := domain.NewPrefixAllocator(res.IsReserved, opts.GracePeriod, opts.RandomFallback, clock)
	alloc.SetMaxPerPrincipal(opts.MaxPerPrincipal)

	s := &Service{
		resolver:  res,
		allocator: alloc,
		events:    opts.Events,
		verifier:  opts.Verifier,
		settings:  opts.Settings,
		now:       clock,
		entries:   map[string]*liveEntry{},
		watchers:  map[chan string]struct{}{},
		channels:  map[contracts.ChannelHandle]trackedChannel{},
		sessions:  map[string]trackedSession{},
	}
	s.subscribeEvents()
	return s
}

func (s *Service) subscribeEvents() {
	if s.events == nil {
		return
	}
	foundation.Subscribe(s.events, func(ctx context.Context, ev accesscontracts.PrincipalSuspendedEvent) {
		s.ForceDisconnectByPrincipal(ctx, ev.PrincipalID, "principal_suspended", protocol.CloseReasonRevoked)
	})
	foundation.Subscribe(s.events, func(ctx context.Context, ev accesscontracts.PrincipalDeletedEvent) {
		s.ForceDisconnectByPrincipal(ctx, ev.PrincipalID, "principal_deleted", protocol.CloseReasonRevoked)
	})
	foundation.Subscribe(s.events, func(ctx context.Context, ev accesscontracts.KeyRevokedEvent) {
		s.ForceDisconnectByCredential(ctx, ev.KeyID, "credential_revoked", protocol.CloseReasonRevoked)
	})
	foundation.Subscribe(s.events, func(ctx context.Context, ev accesscontracts.SettingsChangedEvent) {
		if s.settings == nil {
			return
		}
		switch ev.Key {
		case "domains":
			_ = s.ReloadDomains(ctx)
		case "tunnels.gracePeriod":
			s.SetGracePeriod(s.settings.Duration(ctx, "tunnels.gracePeriod"))
		case "tunnels.randomFallback":
			s.SetRandomFallback(s.settings.Bool(ctx, "tunnels.randomFallback"))
		case "limits.maxTunnelsPerIdentity":
			s.SetMaxPerPrincipal(s.settings.Int(ctx, "limits.maxTunnelsPerIdentity"))
		}
	})
}

func mapSettingDomains(list []accesscontracts.SettingDomain) []contracts.Domain {
	out := make([]contracts.Domain, 0, len(list))
	for _, d := range list {
		out = append(out, contracts.Domain{
			ID:             d.ID,
			Host:           d.Host,
			Default:        d.Default,
			ReservedLabels: append([]string(nil), d.ReservedLabels...),
		})
	}
	return out
}

// TrackChannel registers an active Control Channel (even prior to prefix allocation)
// so immediate revocation (ID-034) closes it regardless of lifecycle stage.
func (s *Service) TrackChannel(principalID string, ch contracts.ChannelHandle) {
	if ch == nil {
		return
	}
	s.mu.Lock()
	s.channels[ch] = trackedChannel{principalID: principalID, handle: ch}
	s.mu.Unlock()
}

// UntrackChannel removes a Control Channel when its connection terminates.
func (s *Service) UntrackChannel(_ string, ch contracts.ChannelHandle) {
	if ch == nil {
		return
	}
	s.mu.Lock()
	delete(s.channels, ch)
	s.mu.Unlock()
}

// OpenTunnel allocates (or reclaims) a prefix, registers the live tunnel, and
// publishes TunnelOpenedEvent synchronously for telemetry.
func (s *Service) OpenTunnel(ctx context.Context, req contracts.OpenTunnelRequest) (contracts.OpenTunnelResult, error) {
	allocRes, err := s.allocator.Allocate(
		req.CredentialID,
		req.PrincipalID,
		req.RequestedPrefix,
		req.Mode,
		req.AcceptRandomFallback,
	)
	if err != nil {
		return contracts.OpenTunnelResult{Allocation: allocRes}, err
	}
	if req.Channel != nil {
		s.allocator.AttachChannel(allocRes.Allocated, req.CredentialID, req.Channel)
	}

	now := s.now()
	var sessionID string
	if allocRes.Reclaimed {
		if existing, ok := s.getTrackedSession(req.CredentialID, allocRes.Allocated, now); ok {
			sessionID = existing
		}
	}
	if sessionID == "" {
		sessionID = newSessionID()
		allocRes.Reclaimed = false
	}
	s.putTrackedSession(req.CredentialID, allocRes.Allocated, sessionID, now)

	publicHost := allocRes.Allocated
	if base := s.resolver.DefaultTunnelHost(); base != "" {
		publicHost = allocRes.Allocated + "." + base
	}

	meta := contracts.LiveTunnel{
		SessionID:            sessionID,
		PrincipalID:          req.PrincipalID,
		CredentialID:         req.CredentialID,
		CredentialLabel:      req.CredentialLabel,
		Prefix:               allocRes.Allocated,
		PublicHost:           publicHost,
		ClientAddress:        req.ClientAddress,
		ClientAddressTrusted: req.ClientAddressTrusted,
		StartedAt:            now,
	}

	s.mu.Lock()
	s.entries[sessionID] = &liveEntry{
		meta:     meta,
		counters: req.Counters,
		channel:  req.Channel,
	}
	if req.Channel != nil {
		s.channels[req.Channel] = trackedChannel{principalID: req.PrincipalID, handle: req.Channel}
	}
	s.notifyLocked(req.PrincipalID)
	s.mu.Unlock()

	labelSnap := strings.TrimSpace(req.PrincipalLabel)
	if labelSnap == "" {
		labelSnap = req.PrincipalID
	}
	foundation.Publish(s.events, ctx, contracts.TunnelOpenedEvent{
		SessionID:            sessionID,
		PrincipalID:          req.PrincipalID,
		PrincipalLabel:       labelSnap,
		CredentialID:         req.CredentialID,
		RequestedPrefix:      allocRes.Requested,
		AllocatedPrefix:      allocRes.Allocated,
		PublicHost:           publicHost,
		Mode:                 allocRes.Mode,
		Reclaimed:            allocRes.Reclaimed,
		ClientAddress:        req.ClientAddress,
		ClientAddressTrusted: req.ClientAddressTrusted,
		StartedAt:            now,
	})

	return contracts.OpenTunnelResult{
		SessionID:  sessionID,
		PublicHost: publicHost,
		Allocation: allocRes,
	}, nil
}

// CloseTunnel unregisters a live tunnel, releases its prefix (entering grace or
// freeing outright if marked noGrace), and publishes TunnelClosedEvent.
func (s *Service) CloseTunnel(ctx context.Context, req contracts.CloseTunnelRequest) string {
	now := s.now()
	reason := req.FallbackReason
	bytesIn, bytesOut, requests := req.BytesIn, req.BytesOut, req.Requests

	s.mu.Lock()
	var principalID string = req.PrincipalID
	if e, ok := s.entries[req.SessionID]; ok {
		alreadyClosing := e.closing != ""
		if e.closing != "" {
			reason = e.closing
		}
		if e.counters != nil && bytesIn == 0 && bytesOut == 0 && requests == 0 {
			bytesIn, bytesOut, requests = e.counters.Counters()
		}
		if principalID == "" {
			principalID = e.meta.PrincipalID
		}
		delete(s.entries, req.SessionID)
		if !alreadyClosing {
			s.notifyLocked(principalID)
		}
	}
	s.mu.Unlock()

	if reason == "" {
		reason = "closed"
	}

	var appliedGrace time.Duration
	if req.Prefix != "" && req.CredentialID != "" {
		appliedGrace = s.allocator.Release(req.Prefix, req.CredentialID)
		s.retireTrackedSession(req.CredentialID, req.Prefix, appliedGrace, now)
	}

	if req.SessionID != "" {
		foundation.Publish(s.events, ctx, contracts.TunnelClosedEvent{
			SessionID:    req.SessionID,
			PrincipalID:  principalID,
			CredentialID: req.CredentialID,
			Prefix:       req.Prefix,
			Reason:       reason,
			GracePeriod:  appliedGrace,
			BytesIn:      bytesIn,
			BytesOut:     bytesOut,
			Requests:     requests,
			EndedAt:      now,
		})
	}
	return reason
}

// ForceDisconnect authorizes and terminates one live tunnel immediately without grace (CN-053..055).
func (s *Service) ForceDisconnect(ctx context.Context, actorID, sessionID string) (contracts.LiveTunnel, error) {
	s.mu.RLock()
	e, ok := s.entries[sessionID]
	if !ok || e.closing != "" {
		s.mu.RUnlock()
		return contracts.LiveTunnel{}, contracts.ErrTunnelNotFound
	}
	snap := snapshotEntry(e)
	s.mu.RUnlock()

	isOwner := actorID != "" && snap.PrincipalID == actorID
	if s.verifier != nil {
		perms, err := s.verifier.PermissionsOf(ctx, actorID)
		if err != nil {
			return contracts.LiveTunnel{}, err
		}
		if !foundation.Allows(perms, foundation.PermTunnelsClose, actorID, snap.PrincipalID) {
			return contracts.LiveTunnel{}, contracts.ErrForbidden
		}
	}

	reason := "closed_by_admin"
	if isOwner {
		reason = "closed_by_owner"
	}

	s.mu.Lock()
	live, stillThere := s.entries[sessionID]
	if !stillThere || live.closing != "" {
		s.mu.Unlock()
		return contracts.LiveTunnel{}, contracts.ErrTunnelNotFound
	}
	live.closing = reason
	ch := live.channel
	snap = snapshotEntry(live)
	s.notifyLocked(snap.PrincipalID)
	s.mu.Unlock()

	prefixReleased := s.allocator.ReleaseImmediatelyOnClose(snap.Prefix, snap.CredentialID)
	snap.CloseReason = reason
	snap.PrefixReleased = prefixReleased
	if ch != nil {
		ch.Close(protocol.CloseReasonClosedByOwner)
	}
	return snap, nil
}

// ForceDisconnectByCredential marks closing, drops grace, and closes all channels of credentialID (ID-034).
func (s *Service) ForceDisconnectByCredential(_ context.Context, credentialID, reason, closeWireReason string) int {
	if credentialID == "" {
		return 0
	}
	if reason == "" {
		reason = "credential_revoked"
	}
	if closeWireReason == "" {
		closeWireReason = protocol.CloseReasonRevoked
	}
	s.allocator.ReleaseAllOfCredentialOnClose(credentialID)

	toClose := map[contracts.ChannelHandle]struct{}{}
	notified := map[string]bool{}
	s.mu.Lock()
	for _, e := range s.entries {
		if e.meta.CredentialID == credentialID {
			if e.closing == "" && !notified[e.meta.PrincipalID] {
				notified[e.meta.PrincipalID] = true
				s.notifyLocked(e.meta.PrincipalID)
			}
			e.closing = reason
			if e.channel != nil {
				toClose[e.channel] = struct{}{}
			}
		}
	}
	for ch := range s.channels {
		if ch.CredentialID() == credentialID {
			toClose[ch] = struct{}{}
		}
	}
	s.mu.Unlock()

	for ch := range toClose {
		ch.Close(closeWireReason)
	}
	return len(toClose)
}

// ForceDisconnectByPrincipal marks closing, drops grace, and closes all channels of principalID (ID-057).
func (s *Service) ForceDisconnectByPrincipal(_ context.Context, principalID, reason, closeWireReason string) int {
	if principalID == "" {
		return 0
	}
	if reason == "" {
		reason = "principal_suspended"
	}
	if closeWireReason == "" {
		closeWireReason = protocol.CloseReasonRevoked
	}
	s.allocator.ReleaseAllOfPrincipalOnClose(principalID)

	toClose := map[contracts.ChannelHandle]struct{}{}
	notified := false
	s.mu.Lock()
	for _, e := range s.entries {
		if e.meta.PrincipalID == principalID {
			if e.closing == "" && !notified {
				notified = true
				s.notifyLocked(principalID)
			}
			e.closing = reason
			if e.channel != nil {
				toClose[e.channel] = struct{}{}
			}
		}
	}
	for ch, tc := range s.channels {
		if tc.principalID == principalID {
			toClose[ch] = struct{}{}
		}
	}
	s.mu.Unlock()

	for ch := range toClose {
		ch.Close(closeWireReason)
	}
	return len(toClose)
}

// CloseAllChannels drains every connected Control Channel (SC-005).
func (s *Service) CloseAllChannels(reason string) {
	if reason == "" {
		reason = protocol.CloseReasonShutdown
	}
	s.mu.Lock()
	toClose := make([]contracts.ChannelHandle, 0, len(s.channels))
	for ch := range s.channels {
		toClose = append(toClose, ch)
	}
	s.mu.Unlock()
	for _, ch := range toClose {
		ch.Close(reason)
	}
}

// ReloadDomains refreshes tunnel domains from SettingsService.
func (s *Service) ReloadDomains(ctx context.Context) error {
	if s.settings == nil {
		return nil
	}
	list, err := s.settings.ListDomains(ctx)
	if err != nil {
		return err
	}
	s.resolver.Replace(mapSettingDomains(list))
	return nil
}

// ReplaceDomains swaps the resolver's tunnel domain set.
func (s *Service) ReplaceDomains(domains []contracts.Domain) {
	s.resolver.Replace(domains)
}

func (s *Service) SetGracePeriod(d time.Duration) { s.allocator.SetGracePeriod(d) }
func (s *Service) SetRandomFallback(on bool)      { s.allocator.SetRandomFallback(on) }
func (s *Service) SetMaxPerPrincipal(n int)       { s.allocator.SetMaxPerPrincipal(n) }

// CleanupExpired sweeps grace-expired prefixes and session tracker entries.
func (s *Service) CleanupExpired(now time.Time) {
	s.allocator.Cleanup(now)
	s.sessionMu.Lock()
	s.pruneSessionsLocked(now)
	s.sessionMu.Unlock()
}

// StartCleanup periodically sweeps grace-expired entries until ctx is canceled.
func (s *Service) StartCleanup(ctx context.Context, every time.Duration) {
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
				s.CleanupExpired(now.UTC())
			}
		}
	}()
}

// --- LiveTunnelQueryPort ---

func (s *Service) ResolveHost(authority string) contracts.HostMatch {
	return s.resolver.Resolve(authority)
}

func (s *Service) DefaultTunnelHost() string {
	return s.resolver.DefaultTunnelHost()
}

func (s *Service) GracePeriod() time.Duration {
	return s.allocator.GracePeriod()
}

func (s *Service) Serveable(prefix string) (live bool, exists bool) {
	return s.allocator.Serveable(prefix)
}

func (s *Service) ClosingReason(sessionID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if e, ok := s.entries[sessionID]; ok {
		return e.closing
	}
	return ""
}

func (s *Service) List() []contracts.LiveTunnel {
	return s.filter(func(e *liveEntry) bool { return e.closing == "" })
}

func (s *Service) ByPrincipal(principalID string) []contracts.LiveTunnel {
	if principalID == "" {
		return nil
	}
	return s.filter(func(e *liveEntry) bool { return e.closing == "" && e.meta.PrincipalID == principalID })
}

func (s *Service) Get(sessionID string) (contracts.LiveTunnel, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.entries[sessionID]
	if !ok || e.closing != "" {
		return contracts.LiveTunnel{}, false
	}
	return snapshotEntry(e), true
}

func (s *Service) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, e := range s.entries {
		if e.closing == "" {
			n++
		}
	}
	return n
}

func (s *Service) CountByPrincipal(principalID string) int {
	if principalID == "" {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, e := range s.entries {
		if e.closing == "" && e.meta.PrincipalID == principalID {
			n++
		}
	}
	return n
}

func (s *Service) HasChannelFor(credentialID string) bool {
	if credentialID == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, e := range s.entries {
		if e.closing == "" && e.meta.CredentialID == credentialID {
			return true
		}
	}
	return false
}

// Watch returns a non-blocking feed of principal IDs whose tunnels opened or closed (CN-075).
func (s *Service) Watch() (<-chan string, func()) {
	ch := make(chan string, 64)
	s.mu.Lock()
	s.watchers[ch] = struct{}{}
	s.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.watchers, ch)
			s.mu.Unlock()
		})
	}
}

func (s *Service) notifyLocked(principalID string) {
	for ch := range s.watchers {
		select {
		case ch <- principalID:
		default:
		}
	}
}

func (s *Service) filter(keep func(*liveEntry) bool) []contracts.LiveTunnel {
	s.mu.RLock()
	out := make([]contracts.LiveTunnel, 0, len(s.entries))
	for _, e := range s.entries {
		if keep(e) {
			out = append(out, snapshotEntry(e))
		}
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].SessionID < out[j].SessionID
		}
		return out[i].StartedAt.After(out[j].StartedAt)
	})
	return out
}

func snapshotEntry(e *liveEntry) contracts.LiveTunnel {
	t := e.meta
	if e.counters != nil {
		t.BytesIn, t.BytesOut, t.Requests = e.counters.Counters()
	}
	return t
}

func sessionKey(credID, prefix string) string { return credID + "\x00" + prefix }

func (s *Service) getTrackedSession(credID, prefix string, now time.Time) (string, bool) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	key := sessionKey(credID, prefix)
	e, ok := s.sessions[key]
	if !ok {
		return "", false
	}
	if !e.keepUntil.IsZero() && now.After(e.keepUntil) {
		delete(s.sessions, key)
		return "", false
	}
	return e.id, true
}

func (s *Service) putTrackedSession(credID, prefix, sessionID string, now time.Time) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	s.pruneSessionsLocked(now)
	s.sessions[sessionKey(credID, prefix)] = trackedSession{id: sessionID}
}

func (s *Service) retireTrackedSession(credID, prefix string, grace time.Duration, now time.Time) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	key := sessionKey(credID, prefix)
	e, ok := s.sessions[key]
	if !ok {
		return
	}
	if grace <= 0 {
		delete(s.sessions, key)
		return
	}
	e.keepUntil = now.Add(grace)
	s.sessions[key] = e
	s.pruneSessionsLocked(now)
}

func (s *Service) pruneSessionsLocked(now time.Time) {
	for k, e := range s.sessions {
		if !e.keepUntil.IsZero() && now.After(e.keepUntil) {
			delete(s.sessions, k)
		}
	}
}

func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

var (
	_ contracts.ExposurePort        = (*Service)(nil)
	_ contracts.LiveTunnelQueryPort = (*Service)(nil)
)
