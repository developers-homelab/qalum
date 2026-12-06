//go:build integration

package sqlitestore

import (
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_test.go covers Qalum Remote's identity half against a real
// database: who may use it (RM-001), when pairings are revoked (RM-002,
// RM-013), the pairing flow (RM-010..RM-012), and what a Remote channel has to
// pass to open (RM-020).

const remoteAudience = "control.example.com"

// recordingLink is the hub as the service sees it: which devices it was told
// to close, and why.
type recordingLink struct {
	mu      sync.Mutex
	revoked []string // "device_id/reason"
}

func (l *recordingLink) Revoke(deviceID, reason string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.revoked = append(l.revoked, deviceID+"/"+reason)
}

func (l *recordingLink) got() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.revoked...)
}

type remoteFixture struct {
	t      *testing.T
	ps     *PrincipalStore
	keys   *KeyStore
	store  *RemoteStore
	roles  *RoleStore
	svc    *identity.RemoteService
	link   *recordingLink
	now    time.Time
	server ed25519.PublicKey
}

func newRemoteFixture(t *testing.T) *remoteFixture {
	t.Helper()
	ps, ks, _, db := newStores(t)
	f := &remoteFixture{
		t: t, ps: ps, keys: ks, store: NewRemoteStore(db.Ent), roles: NewRoleStore(db.Ent), link: &recordingLink{},
		now: time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC),
	}
	server, serverPriv := newKeyPair(t)
	f.server = server
	f.svc = &identity.RemoteService{
		Store: f.store, Principals: ps, Keys: ks,
		Challenges: identity.NewMemoryChallengeStore(),
		Audience:   remoteAudience, SigningKey: serverPriv, Link: f.link,
		Permissions: NewPermissions(db.Ent),
		Now:         func() time.Time { return f.now },
	}
	return f
}

// account makes an active account with one device key, and returns the key.
func (f *remoteFixture) account(id string) *identity.DeviceKey {
	f.t.Helper()
	seedPrincipal(f.t, f.ps, id, "local", id)
	pub, _ := newKeyPair(f.t)
	k := &identity.DeviceKey{ID: "dk-" + id, PrincipalID: id, PublicKey: pub, Hostname: id + "-box", CreatedAt: f.now}
	if err := f.keys.CreateDeviceKey(context.Background(), k); err != nil {
		f.t.Fatalf("CreateDeviceKey: %v", err)
	}
	return k
}

func (f *remoteFixture) setDefault(v identity.RemoteAccess) {
	f.t.Helper()
	if _, _, err := f.svc.SetDefault(context.Background(), v, "p-admin"); err != nil {
		f.t.Fatalf("SetDefault(%s): %v", v, err)
	}
}

// pair runs RM-010 and RM-011 for a device key and returns the active
// pairing and its Remote private key.
func (f *remoteFixture) pair(key *identity.DeviceKey) (*identity.RemoteDevice, ed25519.PrivateKey) {
	f.t.Helper()
	pub, priv := newKeyPair(f.t)
	started, err := f.svc.StartPairing(context.Background(), key.PrincipalID, key.ID, pub, "devbox")
	if err != nil {
		f.t.Fatalf("StartPairing: %v", err)
	}
	d, err := f.svc.ConfirmPairing(context.Background(), key.PrincipalID, started.Device.ID, started.Code)
	if err != nil {
		f.t.Fatalf("ConfirmPairing: %v", err)
	}
	return d, priv
}

// connect runs RM-020's handshake the way a device does.
func (f *remoteFixture) connect(d *identity.RemoteDevice, priv ed25519.PrivateKey) (*identity.RemoteDevice, error) {
	f.t.Helper()
	ctx := context.Background()
	nonce, _, err := f.svc.IssueRemoteChallenge(ctx, d.ID)
	if err != nil {
		return nil, err
	}
	return f.svc.AuthenticateRemote(ctx, d.ID, nonce,
		protocol.SignRemoteChallenge(priv, remoteAudience, d.ID, nonce))
}

func (f *remoteFixture) status(id string) identity.RemotePairingStatus {
	f.t.Helper()
	d, err := f.store.RemoteDeviceByID(context.Background(), id)
	if err != nil {
		f.t.Fatalf("RemoteDeviceByID: %v", err)
	}
	return d.StatusAt(f.now)
}

// --- RM-001 ---

func TestRemoteEligibilityIsTheAccountsSettingOrTheDefault(t *testing.T) {
	f := newRemoteFixture(t)
	f.account("alice")
	ctx := context.Background()

	// A new installation has stored no default, and the default is deny.
	if e, err := f.svc.Eligibility(ctx, "alice"); err != nil || e.Allowed() || e.Source != "default" {
		t.Fatalf("a new installation: (%+v, %v), want deny from the default", e, err)
	}
	for _, c := range []struct {
		def, access    identity.RemoteAccess
		want           identity.RemoteAccess
		source         string
		allowedPairing bool
	}{
		{identity.RemoteAllow, identity.RemoteFollow, identity.RemoteAllow, "default", true},
		{identity.RemoteAllow, identity.RemoteAllow, identity.RemoteAllow, "account", true},
		{identity.RemoteAllow, identity.RemoteDeny, identity.RemoteDeny, "account", false},
		{identity.RemoteDeny, identity.RemoteFollow, identity.RemoteDeny, "default", false},
		{identity.RemoteDeny, identity.RemoteAllow, identity.RemoteAllow, "account", true},
		{identity.RemoteDeny, identity.RemoteDeny, identity.RemoteDeny, "account", false},
	} {
		f.setDefault(c.def)
		if _, _, _, err := f.svc.SetAccess(ctx, "alice", c.access); err != nil {
			t.Fatalf("SetAccess: %v", err)
		}
		e, err := f.svc.Eligibility(ctx, "alice")
		if err != nil {
			t.Fatal(err)
		}
		if e.Effective != c.want || e.Source != c.source || e.Access != c.access || e.Default != c.def {
			t.Errorf("default %s, account %s: %+v, want %s from %s", c.def, c.access, e, c.want, c.source)
		}
		pub, _ := newKeyPair(t)
		_, err = f.svc.StartPairing(ctx, "alice", "dk-alice", pub, "devbox")
		if c.allowedPairing && err != nil {
			t.Errorf("default %s, account %s: pairing refused: %v", c.def, c.access, err)
		}
		if !c.allowedPairing && !errors.Is(err, identity.ErrRemoteNotAllowed) {
			t.Errorf("default %s, account %s: pairing = %v, want ErrRemoteNotAllowed", c.def, c.access, err)
		}
	}
}

// --- RM-002 ---

func TestTurningTheDefaultToDenyRevokesTheFollowersAtOnce(t *testing.T) {
	f := newRemoteFixture(t)
	ctx := context.Background()
	f.setDefault(identity.RemoteAllow)
	alice, bob := f.account("alice"), f.account("bob")
	if _, _, _, err := f.svc.SetAccess(ctx, "bob", identity.RemoteAllow); err != nil {
		t.Fatal(err)
	}
	da, _ := f.pair(alice)
	db, _ := f.pair(bob)

	prev, revoked, err := f.svc.SetDefault(ctx, identity.RemoteDeny, "p-admin")
	if err != nil || prev != identity.RemoteAllow {
		t.Fatalf("SetDefault = (%s, %v)", prev, err)
	}
	if len(revoked) != 1 || revoked[0].ID != da.ID || revoked[0].RevokeReason != identity.RemoteReasonNotAllowed {
		t.Fatalf("revoked = %+v, want only alice's, for not_allowed", revoked)
	}
	if got := f.status(da.ID); got != identity.RemoteRevoked {
		t.Errorf("alice follows the default and her pairing is %s", got)
	}
	if got := f.status(db.ID); got != identity.RemoteActive {
		t.Errorf("bob allows himself and his pairing is %s", got)
	}
	if got := f.link.got(); !slices.Equal(got, []string{da.ID + "/not_allowed"}) {
		t.Errorf("devices told = %v, want alice's", got)
	}
	// Allowing again does not bring the pairing back (RM-002).
	f.setDefault(identity.RemoteAllow)
	if got := f.status(da.ID); got != identity.RemoteRevoked {
		t.Errorf("after allow again, alice's pairing is %s; she has to pair again", got)
	}
}

func TestDenyingAnAccountRevokesItsPairings(t *testing.T) {
	f := newRemoteFixture(t)
	ctx := context.Background()
	f.setDefault(identity.RemoteAllow)
	d, _ := f.pair(f.account("alice"))
	_, now, revoked, err := f.svc.SetAccess(ctx, "alice", identity.RemoteDeny)
	if err != nil || now.Allowed() || len(revoked) != 1 {
		t.Fatalf("SetAccess deny = (%+v, %d revoked, %v)", now, len(revoked), err)
	}
	if got := f.status(d.ID); got != identity.RemoteRevoked {
		t.Fatalf("pairing = %s after the account was denied", got)
	}
	if _, _, _, err := f.svc.SetAccess(ctx, "nobody", identity.RemoteAllow); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("SetAccess on a missing account = %v, want ErrNotFound", err)
	}
}

func TestASuspendedOrDeletedAccountsPairingIsRefused(t *testing.T) {
	f := newRemoteFixture(t)
	ctx := context.Background()
	f.setDefault(identity.RemoteAllow)
	d, priv := f.pair(f.account("alice"))
	if _, err := f.connect(d, priv); err != nil {
		t.Fatalf("an active pairing could not connect: %v", err)
	}

	// The backstop: even without the console's revocation, a suspended
	// account does not get through, and an open channel is told why.
	if err := f.ps.SetPrincipalStatus(ctx, "alice", identity.StatusSuspended); err != nil {
		t.Fatal(err)
	}
	var refusal *identity.RemoteRefusal
	err := f.svc.ValidateRemote(ctx, d.ID, d.PairingVersion)
	if !errors.As(err, &refusal) || !errors.Is(err, identity.ErrRemoteNotAllowed) || refusal.Reason != identity.RemoteReasonSuspended {
		t.Fatalf("ValidateRemote for a suspended account = %v", err)
	}
	if _, err := f.connect(d, priv); !errors.Is(err, identity.ErrRemoteNotAllowed) {
		t.Errorf("a suspended account connected: %v", err)
	}
	// What the console does on suspension.
	revoked, err := f.svc.RevokeAllOf(ctx, "alice", identity.RemoteReasonSuspended)
	if err != nil || len(revoked) != 1 {
		t.Fatalf("RevokeAllOf = (%d, %v)", len(revoked), err)
	}
	if _, err := f.connect(d, priv); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("a revoked pairing was issued a challenge: %v", err)
	}

	// RM-071: deleting the account deletes its pairings.
	if err := f.ps.DeletePrincipal(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.RemoteDeviceByID(ctx, d.ID); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("the pairing outlived its account: %v", err)
	}
	if err := f.svc.ValidateRemote(ctx, d.ID, d.PairingVersion); !errors.Is(err, identity.ErrRemotePairingRevoked) {
		t.Errorf("ValidateRemote for a deleted device = %v", err)
	}
}

// RM-002 and RM-003: an account that no longer holds remote:enable is refused
// at the handshake and on every re-check, but the pairing is not revoked --
// it opens again once the permission is back. Effective permissions are the
// union of the roles held, so the account here holds the user role only.
func TestAPairingWhoseAccountLosesRemoteEnableIsRefusedButKept(t *testing.T) {
	f := newRemoteFixture(t)
	ctx := context.Background()
	f.setDefault(identity.RemoteAllow)
	d, priv := f.pair(f.account("alice"))
	if roles, _ := f.roles.RolesOf(ctx, "alice"); len(roles) != 1 || roles[0] != identity.RoleUser {
		t.Fatalf("alice holds %v, want only the user role", roles)
	}
	if _, err := f.connect(d, priv); err != nil {
		t.Fatalf("an active pairing could not connect: %v", err)
	}

	if err := f.roles.RevokeRole(ctx, "alice", identity.RoleUser); err != nil {
		t.Fatal(err)
	}
	var refusal *identity.RemoteRefusal
	err := f.svc.ValidateRemote(ctx, d.ID, d.PairingVersion)
	if !errors.As(err, &refusal) || !errors.Is(err, identity.ErrRemoteNotAllowed) ||
		refusal.Reason != identity.RemoteReasonPermissionMissing || !refusal.PairingKept {
		t.Fatalf("ValidateRemote without remote:enable = %#v", err)
	}
	if _, err := f.connect(d, priv); !errors.Is(err, identity.ErrRemoteNotAllowed) {
		t.Fatalf("connect without remote:enable = %v, want ErrRemoteNotAllowed", err)
	}
	if got := f.status(d.ID); got != identity.RemoteActive {
		t.Errorf("the pairing is %s, want it kept active", got)
	}
	if got := f.link.got(); len(got) != 0 {
		t.Errorf("a missing permission revoked the online device: %v", got)
	}

	if err := f.roles.GrantRole(ctx, "alice", identity.RoleUser, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.connect(d, priv); err != nil {
		t.Errorf("with remote:enable back the pairing still cannot connect: %v", err)
	}
}

// --- RM-013 ---

func TestRevokingTheOriginalDeviceKeyRefusesTheRemoteChannel(t *testing.T) {
	f := newRemoteFixture(t)
	ctx := context.Background()
	f.setDefault(identity.RemoteAllow)
	key := f.account("alice")
	d, priv := f.pair(key)

	// Revoked in the key table alone, as a path without the hook would: the
	// channel's own check refuses it.
	if err := f.keys.RevokeDeviceKey(ctx, key.ID, "lost", f.now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.connect(d, priv); !errors.Is(err, identity.ErrRemoteDeviceKeyRevoked) {
		t.Fatalf("connect with the device key revoked = %v, want ErrRemoteDeviceKeyRevoked", err)
	}
	var refusal *identity.RemoteRefusal
	if err := f.svc.ValidateRemote(ctx, d.ID, d.PairingVersion); !errors.As(err, &refusal) ||
		refusal.Reason != identity.RemoteReasonDeviceKeyRevoked {
		t.Errorf("ValidateRemote = %v", err)
	}
	// The hook the console runs ends the pairing itself.
	revoked, err := f.svc.RevokeForDeviceKey(ctx, key.ID)
	if err != nil || len(revoked) != 1 || revoked[0].RevokeReason != identity.RemoteReasonDeviceKeyRevoked {
		t.Fatalf("RevokeForDeviceKey = (%+v, %v)", revoked, err)
	}
	if got := f.link.got(); !slices.Contains(got, d.ID+"/device_key_revoked") {
		t.Errorf("the online device was not told: %v", got)
	}
	// And a revoked key cannot start a new pairing either.
	pub, _ := newKeyPair(t)
	if _, err := f.svc.StartPairing(ctx, "alice", key.ID, pub, "devbox"); !errors.Is(err, identity.ErrRemoteDeviceKeyRevoked) {
		t.Errorf("a revoked device key started a pairing: %v", err)
	}
}

// --- RM-010..RM-012 ---

func TestFiveWrongCodesVoidThePairing(t *testing.T) {
	f := newRemoteFixture(t)
	ctx := context.Background()
	f.setDefault(identity.RemoteAllow)
	key := f.account("alice")
	pub, _ := newKeyPair(t)
	started, err := f.svc.StartPairing(ctx, "alice", key.ID, pub, "devbox")
	if err != nil {
		t.Fatal(err)
	}
	if len(started.Code) != 9 || started.Code[4] != '-' {
		t.Errorf("code %q is not XXXX-XXXX", started.Code)
	}
	if stored, _ := f.store.RemoteDeviceByID(ctx, started.Device.ID); string(stored.CodeDigest) == started.Code {
		t.Fatal("the code itself was stored")
	}
	for left := identity.RemoteCodeAttempts - 1; left >= 1; left-- {
		_, err := f.svc.ConfirmPairing(ctx, "alice", started.Device.ID, "AAAA-AAAA")
		var mismatch *identity.RemoteCodeMismatchError
		if !errors.As(err, &mismatch) || mismatch.Remaining != left {
			t.Fatalf("wrong code with %d left = %v", left, err)
		}
	}
	if _, err := f.svc.ConfirmPairing(ctx, "alice", started.Device.ID, "AAAA-AAAA"); !errors.Is(err, identity.ErrRemotePairingExpired) {
		t.Fatalf("the fifth wrong code = %v, want the pairing voided", err)
	}
	if _, err := f.svc.ConfirmPairing(ctx, "alice", started.Device.ID, started.Code); !errors.Is(err, identity.ErrRemotePairingExpired) {
		t.Fatalf("the right code after five wrong ones = %v, want expired", err)
	}
	if got := f.status(started.Device.ID); got != identity.RemoteExpired {
		t.Errorf("status = %s, want expired", got)
	}
}

func TestAPairingCodeExpiresAfterTenMinutes(t *testing.T) {
	f := newRemoteFixture(t)
	ctx := context.Background()
	f.setDefault(identity.RemoteAllow)
	key := f.account("alice")
	pub, _ := newKeyPair(t)
	started, err := f.svc.StartPairing(ctx, "alice", key.ID, pub, "devbox")
	if err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(identity.RemoteCodeTTL + time.Second)
	if _, err := f.svc.ConfirmPairing(ctx, "alice", started.Device.ID, started.Code); !errors.Is(err, identity.ErrRemotePairingExpired) {
		t.Fatalf("confirming after ten minutes = %v, want expired", err)
	}
	if got := f.status(started.Device.ID); got != identity.RemoteExpired {
		t.Errorf("status = %s, want expired", got)
	}
}

func TestACodeIsTakenAsTypedLoosely(t *testing.T) {
	f := newRemoteFixture(t)
	ctx := context.Background()
	f.setDefault(identity.RemoteAllow)
	key := f.account("alice")
	pub, _ := newKeyPair(t)
	started, err := f.svc.StartPairing(ctx, "alice", key.ID, pub, "devbox")
	if err != nil {
		t.Fatal(err)
	}
	typed := started.Code[:4] + " " + started.Code[5:]
	d, err := f.svc.ConfirmPairing(ctx, "alice", started.Device.ID, typed)
	if err != nil || d.Status != identity.RemoteActive || d.ConfirmedAt == nil {
		t.Fatalf("ConfirmPairing(%q) = (%+v, %v)", typed, d, err)
	}
	if _, err := f.svc.ConfirmPairing(ctx, "alice", started.Device.ID, started.Code); !errors.Is(err, identity.ErrRemotePairingConfirmed) {
		t.Errorf("confirming twice = %v", err)
	}
}

func TestPairingAgainReplacesThePairingOfThatDeviceKey(t *testing.T) {
	f := newRemoteFixture(t)
	ctx := context.Background()
	f.setDefault(identity.RemoteAllow)
	key := f.account("alice")
	first, priv := f.pair(key)

	pub, _ := newKeyPair(t)
	again, err := f.svc.StartPairing(ctx, "alice", key.ID, pub, "devbox")
	if err != nil {
		t.Fatal(err)
	}
	if again.Device.ID != first.ID || again.Device.PairingVersion != first.PairingVersion+1 {
		t.Fatalf("again = %s v%d, want %s v%d", again.Device.ID, again.Device.PairingVersion, first.ID, first.PairingVersion+1)
	}
	if again.Replaced == nil || again.Replaced.Status != identity.RemoteActive {
		t.Fatalf("Replaced = %+v", again.Replaced)
	}
	if got := f.link.got(); !slices.Contains(got, first.ID+"/pairing_replaced") {
		t.Errorf("the replaced pairing's device was not told: %v", got)
	}
	// The old Remote key opens nothing now, and a command signed for the old
	// version is for a pairing that no longer is.
	if _, err := f.connect(first, priv); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("the replaced key got a challenge: %v", err)
	}
	if err := f.svc.ValidateRemote(ctx, first.ID, first.PairingVersion); !errors.Is(err, identity.ErrRemotePairingRevoked) {
		t.Errorf("ValidateRemote for the old version = %v", err)
	}
	n, _ := f.store.RemoteDevicesByPrincipal(ctx, "alice")
	if len(n) != 1 {
		t.Errorf("alice has %d pairings, want the one", len(n))
	}
}

func TestAnotherAccountsPairingIsNotFound(t *testing.T) {
	f := newRemoteFixture(t)
	ctx := context.Background()
	f.setDefault(identity.RemoteAllow)
	alice := f.account("alice")
	f.account("bob")
	pub, _ := newKeyPair(t)
	started, err := f.svc.StartPairing(ctx, "alice", alice.ID, pub, "devbox")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Pairing(ctx, "bob", started.Device.ID); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("bob read alice's pairing: %v", err)
	}
	if _, err := f.svc.ConfirmPairing(ctx, "bob", started.Device.ID, started.Code); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("bob confirmed alice's pairing: %v", err)
	}
	if _, _, err := f.svc.RevokeDevice(ctx, "bob", started.Device.ID, identity.RemoteReasonRevokedByOwner); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("bob revoked alice's pairing: %v", err)
	}
	// Nor can bob start one with alice's device key.
	if _, err := f.svc.StartPairing(ctx, "bob", alice.ID, pub, "devbox"); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("bob paired alice's device key: %v", err)
	}
	if got := f.status(started.Device.ID); got != identity.RemotePending {
		t.Errorf("alice's pairing is %s after bob's attempts", got)
	}
}

// --- RM-020 ---

func TestOnlyTheRemoteKeyOfAnActivePairingOpensTheChannel(t *testing.T) {
	f := newRemoteFixture(t)
	ctx := context.Background()
	f.setDefault(identity.RemoteAllow)
	key := f.account("alice")

	pub, priv := newKeyPair(t)
	started, err := f.svc.StartPairing(ctx, "alice", key.ID, pub, "devbox")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.IssueRemoteChallenge(ctx, started.Device.ID); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("a pending pairing got a challenge: %v", err)
	}
	d, err := f.svc.ConfirmPairing(ctx, "alice", started.Device.ID, started.Code)
	if err != nil {
		t.Fatal(err)
	}
	nonce, _, err := f.svc.IssueRemoteChallenge(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, wrong := newKeyPair(t)
	if _, err := f.svc.AuthenticateRemote(ctx, d.ID, nonce, protocol.SignRemoteChallenge(wrong, remoteAudience, d.ID, nonce)); !errors.Is(err, identity.ErrBadSignature) {
		t.Errorf("another key = %v", err)
	}
	// The nonce was spent by that attempt.
	if _, err := f.svc.AuthenticateRemote(ctx, d.ID, nonce, protocol.SignRemoteChallenge(priv, remoteAudience, d.ID, nonce)); !errors.Is(err, identity.ErrUnknownChallenge) {
		t.Errorf("a spent nonce = %v", err)
	}
	nonce, _, _ = f.svc.IssueRemoteChallenge(ctx, d.ID)
	if _, err := f.svc.AuthenticateRemote(ctx, d.ID, nonce, protocol.SignRemoteChallenge(priv, "other.example.com", d.ID, nonce)); !errors.Is(err, identity.ErrBadSignature) {
		t.Errorf("a signature for another server = %v", err)
	}
	got, err := f.connect(d, priv)
	if err != nil || got.ID != d.ID || got.PrincipalID != "alice" {
		t.Fatalf("the pairing's own key = (%+v, %v)", got, err)
	}
	if stored, _ := f.store.RemoteDeviceByID(ctx, d.ID); stored.LastSeenAt == nil {
		t.Error("connecting did not record last_seen_at")
	}
	// A nonce issued for the device key does not open the Remote channel.
	keyNonce, _, err := (&identity.TunnelAuthService{Keys: f.keys, Challenges: f.svc.Challenges, Audience: remoteAudience}).
		IssueChallenge(ctx, key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AuthenticateRemote(ctx, d.ID, keyNonce, protocol.SignRemoteChallenge(priv, remoteAudience, d.ID, keyNonce)); !errors.Is(err, identity.ErrUnknownChallenge) {
		t.Errorf("a device-key nonce opened the Remote channel: %v", err)
	}
	if _, err := f.svc.AuthenticateRemote(ctx, "rd_nobody", nonce, "x"); !errors.Is(err, identity.ErrInvalidToken) {
		t.Errorf("an unknown device = %v", err)
	}
}

func TestTheServerKeySignsCommandsTheDeviceCanVerify(t *testing.T) {
	f := newRemoteFixture(t)
	pub := f.svc.ServerPublicKey()
	if !pub.Equal(f.server) {
		t.Fatal("ServerPublicKey is not the signing key's public half")
	}
	cmd := protocol.RemoteMessage{T: protocol.RemoteCmd, OpID: "op", Action: protocol.RemoteOpen,
		DeviceID: "rd_x", PairingVersion: 1, ConnectionID: "c", ConfigVersion: "v", ExpiresAt: "2026-11-22T12:00:30Z"}
	protocol.SignCommand(f.svc.SigningKey, remoteAudience, &cmd)
	if !protocol.VerifyCommand(pub, remoteAudience, cmd) {
		t.Fatal("a command signed with the service key does not verify with its public key")
	}
}

// --- the administrator's list ---

func TestTheDeviceListPagesAndFiltersByLastSeen(t *testing.T) {
	f := newRemoteFixture(t)
	ctx := context.Background()
	f.setDefault(identity.RemoteAllow)
	var ids []string
	for i, name := range []string{"a", "b", "c"} {
		f.now = f.now.Add(time.Minute)
		d, _ := f.pair(f.account(name))
		ids = append(ids, d.ID)
		if i < 2 {
			if err := f.store.TouchRemoteDevice(ctx, d.ID, f.now); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Newest first, one at a time, to the end.
	var seen []string
	cursor := ""
	for {
		page, err := f.svc.ListDevices(ctx, identity.RemoteDeviceFilter{Cursor: cursor, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range page.Devices {
			seen = append(seen, d.ID)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if !slices.Equal(seen, []string{ids[2], ids[1], ids[0]}) {
		t.Fatalf("pages = %v, want %v newest first", seen, ids)
	}
	// Seen before the second device's touch: the first, and the third which
	// was never seen but paired after -- so not it.
	cut := f.now.Add(-time.Minute)
	page, err := f.svc.ListDevices(ctx, identity.RemoteDeviceFilter{SeenBefore: cut})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range page.Devices {
		got = append(got, d.ID)
	}
	if !slices.Equal(got, []string{ids[0]}) {
		t.Errorf("seen before %s = %v, want only %s", cut, got, ids[0])
	}
	// Never seen and paired before the cut counts as not seen since.
	page, _ = f.svc.ListDevices(ctx, identity.RemoteDeviceFilter{SeenBefore: f.now.Add(time.Hour)})
	if len(page.Devices) != 3 {
		t.Errorf("seen before an hour from now = %d devices, want all 3", len(page.Devices))
	}
	if _, err := f.svc.ListDevices(ctx, identity.RemoteDeviceFilter{Cursor: "not-a-cursor"}); !errors.Is(err, identity.ErrInvalidCursor) {
		t.Errorf("a made-up cursor = %v", err)
	}
	if _, err := f.svc.DeleteDevice(ctx, ids[0]); err != nil {
		t.Fatal(err)
	}
	if got := f.link.got(); !slices.Contains(got, ids[0]+"/device_deleted") {
		t.Errorf("the deleted device was not told: %v", got)
	}
	if _, err := f.svc.DeleteDevice(ctx, ids[0]); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("deleting twice = %v", err)
	}
}

func TestARevocationNeedsExactlyOneScope(t *testing.T) {
	f := newRemoteFixture(t)
	if _, err := f.store.RevokeRemoteDevices(context.Background(), identity.RemoteRevokeScope{}, "x", f.now); err == nil {
		t.Error("a revocation with no scope was accepted")
	}
	if _, err := f.store.RevokeRemoteDevices(context.Background(),
		identity.RemoteRevokeScope{PrincipalID: "a", Followers: true}, "x", f.now); err == nil {
		t.Error("a revocation with two scopes was accepted")
	}
}
