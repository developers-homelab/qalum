//go:build integration

package sqlitestore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// brokenChallenges is a challenge store that cannot be reached, the way a
// Redis that has gone away cannot.
type brokenChallenges struct{}

var errCacheDown = errors.New("dial tcp 127.0.0.1:6379: connect: connection refused")

func (brokenChallenges) Issue(context.Context, string, []byte, time.Time) error { return errCacheDown }
func (brokenChallenges) Consume(context.Context, string, []byte, time.Time) (bool, error) {
	return false, errCacheDown
}

func TestAChallengeStoreThatCannotBeReachedIsNotReportedAsAnExpiredChallenge(t *testing.T) {
	ps, ks := newKeyStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, priv := newKeyPair(t)
	if err := ks.CreateDeviceKey(ctx, &identity.DeviceKey{
		ID: "dk-1", PrincipalID: "p1", PublicKey: pub, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("CreateDeviceKey: %v", err)
	}
	svc := &identity.TunnelAuthService{
		Keys: ks, APIKeys: ks, Principals: ps,
		Challenges: brokenChallenges{},
		Channels:   identity.NewMemoryChannelMap(),
		Audience:   "control.example.test",
	}

	if _, _, err := svc.IssueChallenge(ctx, "dk-1"); !errors.Is(err, identity.ErrUnavailable) {
		t.Errorf("IssueChallenge err = %v, want ErrUnavailable", err)
	}

	nonce, _ := identity.NewChallenge()
	sig := identity.SignChallenge(svc.Audience, "dk-1", priv, nonce)
	_, err := svc.AuthenticateDeviceKey(ctx, "dk-1", nonce, sig)
	if !errors.Is(err, identity.ErrUnavailable) {
		t.Errorf("AuthenticateDeviceKey err = %v, want ErrUnavailable", err)
	}
	if errors.Is(err, identity.ErrUnknownChallenge) {
		t.Error("a store failure was reported as an expired challenge; the client would fetch another and fail again for a reason that is not true")
	}
}
