package identity

import (
	"context"
	"testing"
)

// fakePrincipalStore is an in-memory PrincipalStore + PrincipalCounter.
type fakePrincipalStore struct {
	byID  map[string]*Principal
	byKey map[string]*Principal
}

func newFakePrincipalStore() *fakePrincipalStore {
	return &fakePrincipalStore{byID: map[string]*Principal{}, byKey: map[string]*Principal{}}
}

func keyOf(issuer, subject string) string { return issuer + "|" + subject }

func (s *fakePrincipalStore) CreatePrincipal(ctx context.Context, p *Principal) error {
	if _, ok := s.byKey[keyOf(p.Issuer, p.Subject)]; ok {
		return ErrAlreadyExists
	}
	s.byID[p.ID] = p
	s.byKey[keyOf(p.Issuer, p.Subject)] = p
	return nil
}
func (s *fakePrincipalStore) PrincipalByID(ctx context.Context, id string) (*Principal, error) {
	if p, ok := s.byID[id]; ok {
		return p, nil
	}
	return nil, ErrNotFound
}
func (s *fakePrincipalStore) PrincipalByKey(ctx context.Context, issuer, subject string) (*Principal, error) {
	if p, ok := s.byKey[keyOf(issuer, subject)]; ok {
		return p, nil
	}
	return nil, ErrNotFound
}
func (s *fakePrincipalStore) UpdatePrincipal(ctx context.Context, p *Principal) error {
	if _, ok := s.byID[p.ID]; !ok {
		return ErrNotFound
	}
	cur := s.byID[p.ID]
	cur.DisplayName = p.DisplayName
	cur.Email = p.Email
	cur.EmailVerified = p.EmailVerified
	cur.Status = p.Status
	cur.IsAdmin = p.IsAdmin
	return nil
}
func (s *fakePrincipalStore) SetPrincipalStatus(ctx context.Context, id string, status Status) error {
	if p, ok := s.byID[id]; ok {
		p.Status = status
		return nil
	}
	return ErrNotFound
}
func (s *fakePrincipalStore) CountPrincipals(ctx context.Context) (int, error) {
	return len(s.byID), nil
}

type fakePW struct {
	Hash string
	Salt []byte
}

type fakePasswordStore struct {
	byID map[string]fakePW
}

func newFakePasswordStore() *fakePasswordStore {
	return &fakePasswordStore{byID: map[string]fakePW{}}
}

func (s *fakePasswordStore) SetPasswordHash(ctx context.Context, principalID, hash string, salt []byte) error {
	s.byID[principalID] = fakePW{Hash: hash, Salt: salt}
	return nil
}
func (s *fakePasswordStore) PasswordHash(ctx context.Context, principalID string) (string, []byte, error) {
	if p, ok := s.byID[principalID]; ok {
		return p.Hash, p.Salt, nil
	}
	return "", nil, ErrNotFound
}

var _ = testing.Verbose
