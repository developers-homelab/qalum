package identity

import (
	"sync"
)

// memoryChannelMap is the in-memory implementation of ChannelMap. It is the
// single source of truth for "which credential has which live channel".
type memoryChannelMap struct {
	mu       sync.Mutex
	byCredID map[string]map[Channel]struct{}
}

// NewMemoryChannelMap returns a ChannelMap backed by maps. Safe for
// concurrent use.
func NewMemoryChannelMap() ChannelMap {
	return &memoryChannelMap{byCredID: make(map[string]map[Channel]struct{})}
}

func (m *memoryChannelMap) Register(c Channel) {
	if c == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	set, ok := m.byCredID[c.CredentialID()]
	if !ok {
		set = make(map[Channel]struct{})
		m.byCredID[c.CredentialID()] = set
	}
	set[c] = struct{}{}
}

func (m *memoryChannelMap) Unregister(credentialID string, c Channel) {
	m.mu.Lock()
	defer m.mu.Unlock()
	set, ok := m.byCredID[credentialID]
	if !ok {
		return
	}
	delete(set, c)
	if len(set) == 0 {
		delete(m.byCredID, credentialID)
	}
}

func (m *memoryChannelMap) CloseByCredential(credentialID string, reason CloseReason) {
	m.mu.Lock()
	set := m.byCredID[credentialID]
	m.byCredID[credentialID] = make(map[Channel]struct{})
	m.mu.Unlock()
	for c := range set {
		c.Close(reason)
	}
}

func (m *memoryChannelMap) CloseAll(reason CloseReason) {
	m.mu.Lock()
	all := m.byCredID
	m.byCredID = make(map[string]map[Channel]struct{})
	m.mu.Unlock()
	for _, set := range all {
		for c := range set {
			c.Close(reason)
		}
	}
}
