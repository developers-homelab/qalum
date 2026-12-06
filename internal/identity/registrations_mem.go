package identity

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// MemoryRegistrationStore is the in-memory DeviceRegistrationStore, used when
// cache.url is unset. A restart forgets every registration, which costs a
// login in progress its URL: the CLI is told the handle is gone and to run
// login again. That is the trade for a store an anonymous endpoint writes to
// never being the database.
type MemoryRegistrationStore struct {
	mu   sync.Mutex
	regs map[string]*DeviceRegistration
	max  int
	// lastFullSweep rate-limits the sweep a full store does on create: under
	// a flood, every refused request scanning the whole map would hold the
	// lock that polls and approvals need.
	lastFullSweep time.Time
}

// NewMemoryRegistrationStore returns an empty store bounded at
// MaxRegistrations.
func NewMemoryRegistrationStore() *MemoryRegistrationStore {
	return &MemoryRegistrationStore{regs: map[string]*DeviceRegistration{}, max: MaxRegistrations}
}

var _ DeviceRegistrationStore = (*MemoryRegistrationStore)(nil)

// forgotten reports whether r is past what the store keeps.
func forgotten(r *DeviceRegistration, now time.Time) bool {
	return now.After(r.ExpiresAt.Add(RegistrationRetention))
}

func (s *MemoryRegistrationStore) CreateRegistration(_ context.Context, r *DeviceRegistration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, taken := s.regs[r.Handle]; taken {
		return ErrAlreadyExists
	}
	if len(s.regs) >= s.max {
		if r.CreatedAt.Sub(s.lastFullSweep) >= time.Second {
			s.lastFullSweep = r.CreatedAt
			s.cleanupLocked(r.CreatedAt)
		}
		if len(s.regs) >= s.max {
			return fmt.Errorf("%w: %d registrations are already waiting", ErrUnavailable, len(s.regs))
		}
	}
	s.regs[r.Handle] = r.Clone()
	return nil
}

func (s *MemoryRegistrationStore) RegistrationByHandle(_ context.Context, handle string) (*DeviceRegistration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.regs[handle]
	if !ok {
		return nil, ErrNotFound
	}
	return r.Clone(), nil
}

func (s *MemoryRegistrationStore) UpdateRegistration(
	_ context.Context, handle string, fn func(*DeviceRegistration) error,
) (*DeviceRegistration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.regs[handle]
	if !ok {
		return nil, ErrNotFound
	}
	work := r.Clone()
	if err := fn(work); err != nil {
		return nil, err
	}
	s.regs[handle] = work
	return work.Clone(), nil
}

// Cleanup forgets every registration past RegistrationRetention at now. It
// returns how many it removed.
func (s *MemoryRegistrationStore) Cleanup(now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cleanupLocked(now)
}

func (s *MemoryRegistrationStore) cleanupLocked(now time.Time) int {
	n := 0
	for h, r := range s.regs {
		if forgotten(r, now) {
			delete(s.regs, h)
			n++
		}
	}
	return n
}

// StartCleanup runs Cleanup every interval until ctx is done, the way the
// prefix allocator forgets its grace entries. Without it the store would
// only shrink when it filled up.
func (s *MemoryRegistrationStore) StartCleanup(ctx context.Context, every time.Duration) {
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				s.Cleanup(now.UTC())
			}
		}
	}()
}

// setMax lowers the bound, for tests that need to fill the store.
func (s *MemoryRegistrationStore) setMax(n int) { s.max = n }
