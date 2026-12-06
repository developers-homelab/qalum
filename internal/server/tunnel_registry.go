package server

import (
	"sync"

	"github.com/developers-homelab/qalum/internal/identity"
)

// TunnelRegistry maps allocated prefixes to the Control Channel that owns them.
// It is the single source of truth for "which tunnel serves HOST". HH-003/HM-016
// (grace-period reclaim by credential) build on this in S2. For S1 it only
// tracks active channels; routing lands in S2.
type TunnelRegistry struct {
	mu       sync.RWMutex
	tunnels  map[string]map[string]*tunnel // prefix -> credentialID -> tunnel
	channels map[string]*tunnel            // credentialID -> tunnel (one per channel in S1)
}

type tunnel struct {
	credentialID string
	principalID  string
	prefix       string
	channel      identity.Channel
}

// NewTunnelRegistry constructs the in-memory registry.
func NewTunnelRegistry() *TunnelRegistry {
	return &TunnelRegistry{
		tunnels:  map[string]map[string]*tunnel{},
		channels: map[string]*tunnel{},
	}
}

// RegisterChannel remembers the live channel keyed by credential. S2 adds
// prefix allocation on top.
func (r *TunnelRegistry) RegisterChannel(cred *identity.Credential, ch identity.Channel) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.channels[cred.ID] = &tunnel{
		credentialID: cred.ID,
		principalID:  cred.PrincipalID,
		channel:      ch,
	}
}

// UnregisterChannel removes a channel keyed by credential. S2 will release
// associated prefixes here (with grace period).
func (r *TunnelRegistry) UnregisterChannel(credentialID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, ok := r.channels[credentialID]; ok {
		if buckets, ok2 := r.tunnels[t.prefix]; ok2 {
			delete(buckets, credentialID)
			if len(buckets) == 0 {
				delete(r.tunnels, t.prefix)
			}
		}
		delete(r.channels, credentialID)
	}
}

// HasChannel reports whether a credential currently has a live channel.
func (r *TunnelRegistry) HasChannel(credentialID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.channels[credentialID]
	return ok
}

// PrefixForCredential returns the prefix a credential currently holds, if any.
func (r *TunnelRegistry) PrefixForCredential(credentialID string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.channels[credentialID]
	if !ok {
		return "", false
	}
	return t.prefix, true
}
