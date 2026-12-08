package application

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/remote/contracts"
	remotedb "github.com/developers-homelab/qalum/internal/server/modules/remote/database"
	"github.com/developers-homelab/qalum/internal/server/modules/remote/domain"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

const settingRemoteAccess = "remote.access"

// skipRemoteSweepKey suppresses the synchronous SettingsChangedEvent revocation
// sweep when SetDefaultAccess / SetAccountAccess perform the sweep themselves
// so callers receive the exact revoked pairing slice without double-revoking.
type skipRemoteSweepKey struct{}

// Service implements contracts.RemotePairingService and contracts.RemoteAuthenticator,
// coordinating with the in-memory Hub, access contracts, and EventBus subscriptions.
type Service struct {
	stack    *foundation.Stack
	store    *remotedb.Store
	access   accesscontracts.AccessService
	verifier accesscontracts.TunnelCredentialVerifier
	settings accesscontracts.SettingsService
	hub      *Hub
	audience string
	signKey  ed25519.PrivateKey
	logger   *slog.Logger
}

// NewService constructs the Remote pairing service and its paired live Hub,
// initializes the persistent Ed25519 command-signing key from KeyRing, and
// subscribes to access domain events (RM-002 / RM-013 / RM-071).
func NewService(
	stack *foundation.Stack,
	store *remotedb.Store,
	accessSvc accesscontracts.AccessService,
	verifier accesscontracts.TunnelCredentialVerifier,
	settingsSvc accesscontracts.SettingsService,
) (*Service, *Hub, error) {
	if stack == nil || store == nil {
		return nil, nil, errors.New("remote: stack and store are required")
	}
	sysCtx, err := stack.BindSystem(context.Background())
	if err != nil {
		return nil, nil, fmt.Errorf("remote: bind system: %w", err)
	}
	k, err := stack.KeyRing.EnsureActive(sysCtx, foundation.PurposeRemoteSigning, keyring.AlgEd25519)
	if err != nil {
		return nil, nil, fmt.Errorf("remote: init signing key: %w", err)
	}
	signer, err := k.Signer()
	if err != nil {
		return nil, nil, fmt.Errorf("remote: parse signing key: %w", err)
	}
	priv, ok := signer.(ed25519.PrivateKey)
	if !ok || len(priv) != ed25519.PrivateKeySize {
		return nil, nil, errors.New("remote: keyring returned non-Ed25519 signing key")
	}

	audience := protocol.Audience(stack.Config.Control.Host)
	hub := NewHub(HubOptions{
		SigningKey: priv,
		Audience:   audience,
		Clock:      stack.Clock,
		Events:     stack.Events,
		Access:     accessSvc,
		Logger:     slog.Default(),
	})

	svc := &Service{
		stack:    stack,
		store:    store,
		access:   accessSvc,
		verifier: verifier,
		settings: settingsSvc,
		hub:      hub,
		audience: audience,
		signKey:  priv,
		logger:   slog.Default(),
	}
	svc.subscribeEvents()
	return svc, hub, nil
}

func (s *Service) subscribeEvents() {
	if s.stack == nil || s.stack.Events == nil {
		return
	}
	foundation.Subscribe(s.stack.Events, func(ctx context.Context, ev accesscontracts.PrincipalSuspendedEvent) {
		if _, err := s.RevokeAllOf(ctx, ev.PrincipalID, contracts.RemoteReasonSuspended); err != nil && s.logger != nil {
			s.logger.Error("remote: failed to revoke pairings on principal suspend", "principal_id", ev.PrincipalID, "error", err)
		}
	})
	foundation.Subscribe(s.stack.Events, func(ctx context.Context, ev accesscontracts.PrincipalDeletedEvent) {
		if _, err := s.RevokeAllOf(ctx, ev.PrincipalID, contracts.RemoteReasonDeleted); err != nil && s.logger != nil {
			s.logger.Error("remote: failed to revoke pairings on principal delete", "principal_id", ev.PrincipalID, "error", err)
		}
	})
	foundation.Subscribe(s.stack.Events, func(ctx context.Context, ev accesscontracts.KeyRevokedEvent) {
		if ev.Kind == "device_key" {
			if _, err := s.RevokeForDeviceKey(ctx, ev.KeyID); err != nil && s.logger != nil {
				s.logger.Error("remote: failed to revoke pairing on device key revoke", "key_id", ev.KeyID, "error", err)
			}
		}
	})
	foundation.Subscribe(s.stack.Events, func(ctx context.Context, ev accesscontracts.SettingsChangedEvent) {
		if ev.Key != settingRemoteAccess {
			return
		}
		if ctx != nil && ctx.Value(skipRemoteSweepKey{}) != nil {
			return
		}
		if ev.Scope == secid.PrincipalUser && ev.TargetID != "" {
			if elig, err := s.Eligibility(ctx, ev.TargetID); err == nil && !elig.Allowed() {
				_, _ = s.RevokeAllOf(ctx, ev.TargetID, contracts.RemoteReasonNotAllowed)
			}
			return
		}
		// Global default changed: sweep any active/pending pairings whose owner is now denied (RM-002).
		_, _ = s.sweepDisallowed(ctx)
	})
}

func (s *Service) now() time.Time {
	return s.stack.Clock().UTC()
}

func (s *Service) newDeviceID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return contracts.RemoteDeviceIDPrefix + hex.EncodeToString(b[:])
}

func (s *Service) kick(devices []*contracts.RemoteDevice, reason string) {
	if s.hub == nil {
		return
	}
	for _, d := range devices {
		s.hub.RevokeChannel(d.ID, reason)
	}
}

// ServerPublicKey returns the persistent Ed25519 public key paired devices verify commands with (RM-040).
func (s *Service) ServerPublicKey() ed25519.PublicKey {
	if len(s.signKey) != ed25519.PrivateKeySize {
		return nil
	}
	return s.signKey.Public().(ed25519.PublicKey)
}

// --- Eligibility (RM-001 / RM-002) ---

func eligibilityFromView(view accesscontracts.SettingValueView) contracts.RemoteEligibility {
	defVal := contracts.DefaultRemotePolicy
	accVal := contracts.RemoteFollow
	for _, layer := range view.Chain {
		switch layer.Provider {
		case "global":
			if layer.Has {
				if parsed, ok := domain.ParseRemoteDefault(layer.Value); ok {
					defVal = parsed
				}
			}
		case "user":
			if layer.Has {
				if parsed, ok := domain.ParseRemoteDefault(layer.Value); ok {
					accVal = parsed
				}
			}
		}
	}
	return domain.EffectiveRemoteAccess(defVal, accVal)
}

// DefaultAccess reads the system-wide default Remote policy.
func (s *Service) DefaultAccess(ctx context.Context) (contracts.RemoteAccess, error) {
	v, err := s.settings.Get(ctx, settingRemoteAccess, "")
	if err != nil {
		return "", err
	}
	return eligibilityFromView(v).Default, nil
}

// Eligibility resolves RM-001 for one existing account.
func (s *Service) Eligibility(ctx context.Context, principalID string) (contracts.RemoteEligibility, error) {
	if _, err := s.access.GetAccount(ctx, principalID); err != nil {
		if errors.Is(err, accesscontracts.ErrNotFound) {
			def, _ := s.DefaultAccess(ctx)
			return contracts.RemoteEligibility{Default: def}, contracts.ErrNotFound
		}
		return contracts.RemoteEligibility{}, err
	}
	v, err := s.settings.Get(ctx, settingRemoteAccess, principalID)
	if err != nil {
		return contracts.RemoteEligibility{}, err
	}
	return eligibilityFromView(v), nil
}

// EligibilityOf resolves RM-001 for a batch of accounts.
func (s *Service) EligibilityOf(ctx context.Context, principalIDs ...string) (contracts.RemoteAccess, map[string]contracts.RemoteEligibility, error) {
	def, err := s.DefaultAccess(ctx)
	if err != nil {
		return "", nil, err
	}
	out := make(map[string]contracts.RemoteEligibility, len(principalIDs))
	for _, id := range principalIDs {
		elig, err := s.Eligibility(ctx, id)
		if err != nil {
			if errors.Is(err, contracts.ErrNotFound) {
				continue
			}
			return "", nil, err
		}
		out[id] = elig
	}
	return def, out, nil
}

// SetDefaultAccess updates the system default and revokes affected followers if denied (RM-002).
func (s *Service) SetDefaultAccess(ctx context.Context, actorID string, v contracts.RemoteAccess) (contracts.RemoteAccess, []*contracts.RemoteDevice, error) {
	if v != contracts.RemoteAllow && v != contracts.RemoteDeny {
		return "", nil, fmt.Errorf("%w: remote default must be allow or deny", contracts.ErrInvalid)
	}
	prev, err := s.DefaultAccess(ctx)
	if err != nil {
		return "", nil, err
	}
	noSweepCtx := context.WithValue(ctx, skipRemoteSweepKey{}, true)
	if err := s.settings.SetRemoteAccess(noSweepCtx, actorID, "", string(v)); err != nil {
		return "", nil, mapAccessErr(err)
	}
	var revoked []*contracts.RemoteDevice
	if v == contracts.RemoteDeny {
		revoked, err = s.sweepDisallowed(ctx)
		if err != nil {
			return prev, nil, err
		}
	}
	return prev, revoked, nil
}

// SetAccountAccess sets one account's remote access ("follow", "allow", or "deny")
// and revokes its pairings immediately if effective access becomes deny (RM-002).
func (s *Service) SetAccountAccess(ctx context.Context, actorID, principalID string, v contracts.RemoteAccess) (contracts.RemoteAccess, contracts.RemoteEligibility, []*contracts.RemoteDevice, error) {
	if _, ok := domain.ParseRemoteAccess(string(v)); !ok {
		return "", contracts.RemoteEligibility{}, nil, fmt.Errorf("%w: remote access must be follow, allow or deny", contracts.ErrInvalid)
	}
	before, err := s.Eligibility(ctx, principalID)
	if err != nil {
		return "", contracts.RemoteEligibility{}, nil, err
	}
	noSweepCtx := context.WithValue(ctx, skipRemoteSweepKey{}, true)
	if v == contracts.RemoteFollow {
		err = s.settings.ResetRemoteAccess(noSweepCtx, actorID, principalID)
	} else {
		err = s.settings.SetRemoteAccess(noSweepCtx, actorID, principalID, string(v))
	}
	if err != nil {
		return "", contracts.RemoteEligibility{}, nil, mapAccessErr(err)
	}
	nowElig, err := s.Eligibility(ctx, principalID)
	if err != nil {
		return before.Access, contracts.RemoteEligibility{}, nil, err
	}
	var revoked []*contracts.RemoteDevice
	if !nowElig.Allowed() {
		revoked, err = s.RevokeAllOf(ctx, principalID, contracts.RemoteReasonNotAllowed)
		if err != nil {
			return before.Access, nowElig, nil, err
		}
	}
	return before.Access, nowElig, revoked, nil
}

func (s *Service) sweepDisallowed(ctx context.Context) ([]*contracts.RemoteDevice, error) {
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var candidates []*contracts.RemoteDevice
	if err := s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var e error
		candidates, e = s.store.ListActiveOrPending(work)
		return e
	}); err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	allowedByPrincipal := map[string]bool{}
	var deniedPrincipals []string
	for _, d := range candidates {
		if _, seen := allowedByPrincipal[d.PrincipalID]; seen {
			continue
		}
		ok, err := s.settings.RemoteAccessAllowed(ctx, d.PrincipalID)
		if err != nil {
			ok = false
		}
		allowedByPrincipal[d.PrincipalID] = ok
		if !ok {
			deniedPrincipals = append(deniedPrincipals, d.PrincipalID)
		}
	}
	var revoked []*contracts.RemoteDevice
	for _, pid := range deniedPrincipals {
		list, err := s.RevokeAllOf(ctx, pid, contracts.RemoteReasonNotAllowed)
		if err != nil {
			return revoked, err
		}
		revoked = append(revoked, list...)
	}
	return revoked, nil
}

// --- Pairing lifecycle (RM-010..RM-013) ---

// StartPairing initiates a pending Remote pairing for deviceKeyID, replacing any
// earlier pairing for that device key (incrementing PairingVersion and kicking
// any previously active channel).
func (s *Service) StartPairing(ctx context.Context, principalID, deviceKeyID string, remoteKey ed25519.PublicKey, hostname string) (*contracts.RemotePairing, error) {
	if err := domain.ValidateRemotePublicKey(remoteKey); err != nil {
		return nil, err
	}
	normHost, err := domain.NormalizeHostname(hostname)
	if err != nil {
		return nil, err
	}
	elig, err := s.Eligibility(ctx, principalID)
	if err != nil {
		return nil, err
	}
	if !elig.Allowed() {
		return nil, contracts.ErrRemoteNotAllowed
	}
	dk, err := s.verifier.GetDeviceKey(ctx, deviceKeyID)
	if err != nil {
		return nil, mapAccessErr(err)
	}
	if dk.PrincipalID != principalID {
		return nil, contracts.ErrNotFound
	}
	if dk.Revoked {
		return nil, contracts.ErrRemoteDeviceKeyRevoked
	}
	code, err := domain.NewConfirmationCode()
	if err != nil {
		return nil, err
	}
	now := s.now()
	d := &contracts.RemoteDevice{
		ID:              s.newDeviceID(),
		PrincipalID:     principalID,
		DeviceKeyID:     deviceKeyID,
		RemotePublicKey: append(ed25519.PublicKey(nil), remoteKey...),
		Hostname:        normHost,
		Status:          contracts.RemotePending,
		PairingVersion:  1,
		CodeDigest:      domain.ConfirmationDigest(code),
		CodeExpiresAt:   now.Add(contracts.RemoteCodeTTL),
		CreatedAt:       now,
	}

	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var prev *contracts.RemoteDevice
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		var e error
		prev, e = s.store.PutPairing(work, d)
		return e
	})
	if err != nil {
		return nil, err
	}
	if prev != nil && prev.Status == contracts.RemoteActive {
		s.kick([]*contracts.RemoteDevice{prev}, contracts.RemoteReasonReplaced)
	}
	return &contracts.RemotePairing{Device: d.Clone(), Code: code, Replaced: prev}, nil
}

// Pairing returns one pairing belonging to principalID (hiding other users' IDs as ErrNotFound).
func (s *Service) Pairing(ctx context.Context, principalID, deviceID string) (*contracts.RemoteDevice, error) {
	d, err := s.Device(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if d.PrincipalID != principalID {
		return nil, contracts.ErrNotFound
	}
	return d, nil
}

// Device loads any pairing by deviceID (for admin views).
func (s *Service) Device(ctx context.Context, deviceID string) (*contracts.RemoteDevice, error) {
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var d *contracts.RemoteDevice
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var e error
		d, e = s.store.ByID(work, deviceID)
		return e
	})
	return d, err
}

// Devices lists principalID's pairings newest first.
func (s *Service) Devices(ctx context.Context, principalID string) ([]*contracts.RemoteDevice, error) {
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var out []*contracts.RemoteDevice
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var e error
		out, e = s.store.ByPrincipal(work, principalID)
		return e
	})
	return out, err
}

// ListDevices pages all pairings for administrators (RM-060).
func (s *Service) ListDevices(ctx context.Context, f contracts.RemoteDeviceFilter) (*contracts.RemoteDevicePage, error) {
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var page *contracts.RemoteDevicePage
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var e error
		page, e = s.store.ListPage(work, f)
		return e
	})
	return page, err
}

// ConfirmPairing verifies the one-time pairing code (RM-011), persisting failed
// attempt increments even on mismatch.
func (s *Service) ConfirmPairing(ctx context.Context, principalID, deviceID, code string) (*contracts.RemoteDevice, error) {
	d, err := s.Pairing(ctx, principalID, deviceID)
	if err != nil {
		return nil, err
	}
	elig, err := s.Eligibility(ctx, principalID)
	if err != nil {
		return nil, err
	}
	if !elig.Allowed() {
		return nil, contracts.ErrRemoteNotAllowed
	}
	dk, err := s.verifier.GetDeviceKey(ctx, d.DeviceKeyID)
	if err != nil {
		if errors.Is(err, accesscontracts.ErrNotFound) {
			return nil, contracts.ErrRemoteDeviceKeyRevoked
		}
		return nil, err
	}
	if dk.Revoked {
		return nil, contracts.ErrRemoteDeviceKeyRevoked
	}

	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	var updated *contracts.RemoteDevice
	var domainErr error
	txErr := s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		cur, err := s.store.ByID(work, deviceID)
		if err != nil {
			return err
		}
		if cur.PrincipalID != principalID {
			return contracts.ErrNotFound
		}
		mutate, applyErr := domain.ApplyConfirmAttempt(cur, code, now)
		if mutate {
			if err := s.store.Update(work, cur); err != nil {
				return err
			}
		}
		domainErr = applyErr
		updated = cur.Clone()
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	if domainErr != nil {
		return nil, domainErr
	}
	return updated, nil
}

// RevokeDevice revokes one of principalID's pairings and disconnects its Remote channel.
func (s *Service) RevokeDevice(ctx context.Context, principalID, deviceID, reason string) (*contracts.RemoteDevice, bool, error) {
	d, err := s.Pairing(ctx, principalID, deviceID)
	if err != nil {
		return nil, false, err
	}
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return nil, false, err
	}
	var revoked []*contracts.RemoteDevice
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		var e error
		revoked, e = s.store.RevokeMatching(work, "id", d.ID, reason, s.now())
		return e
	})
	if err != nil {
		return nil, false, err
	}
	s.kick(revoked, reason)
	if len(revoked) == 0 {
		return d, false, nil
	}
	return revoked[0], true, nil
}

// DeleteDevice removes a device pairing (requires remote:manage) and kicks its channel (RM-060).
func (s *Service) DeleteDevice(ctx context.Context, actorID, deviceID string) (*contracts.RemoteDevice, error) {
	if actorID != "" {
		perms, err := s.verifier.PermissionsOf(ctx, actorID)
		if err != nil {
			return nil, mapAccessErr(err)
		}
		if !perms[foundation.PermRemoteManage] {
			return nil, contracts.ErrForbidden
		}
	}
	d, err := s.Device(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		return s.store.Delete(work, deviceID)
	}); err != nil {
		return nil, err
	}
	s.kick([]*contracts.RemoteDevice{d}, contracts.RemoteReasonDeviceDeleted)
	return d, nil
}

// RevokeAllOf revokes all pending/active pairings of principalID (RM-002).
func (s *Service) RevokeAllOf(ctx context.Context, principalID, reason string) ([]*contracts.RemoteDevice, error) {
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var revoked []*contracts.RemoteDevice
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		var e error
		revoked, e = s.store.RevokeMatching(work, "principal_id", principalID, reason, s.now())
		return e
	})
	if err != nil {
		return nil, err
	}
	s.kick(revoked, reason)
	return revoked, nil
}

// RevokeForDeviceKey revokes the pairing created under deviceKeyID (RM-013).
func (s *Service) RevokeForDeviceKey(ctx context.Context, deviceKeyID string) ([]*contracts.RemoteDevice, error) {
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var revoked []*contracts.RemoteDevice
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		var e error
		revoked, e = s.store.RevokeMatching(work, "device_key_id", deviceKeyID, contracts.RemoteReasonDeviceKeyRevoked, s.now())
		return e
	})
	if err != nil {
		return nil, err
	}
	s.kick(revoked, contracts.RemoteReasonDeviceKeyRevoked)
	return revoked, nil
}

// --- Remote channel authentication & live validation (RM-020 / RM-002 / RM-003) ---

func remoteChallengeKey(deviceID string, nonce []byte) string {
	return "remote:challenge:" + deviceID + ":" + hex.EncodeToString(nonce)
}

// IssueRemoteChallenge issues a single-use 32-byte nonce for an active pairing (RM-020).
func (s *Service) IssueRemoteChallenge(ctx context.Context, deviceID string) ([]byte, time.Duration, error) {
	d, err := s.Device(ctx, deviceID)
	if err != nil {
		return nil, 0, err
	}
	if d.Status != contracts.RemoteActive {
		return nil, 0, contracts.ErrNotFound
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, 0, fmt.Errorf("remote: generate challenge: %w", err)
	}
	ok, err := s.stack.Cache.Ephemeral.SetNX(ctx, remoteChallengeKey(deviceID, nonce), []byte("1"), contracts.RemoteChallengeTTL)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: remote: store challenge: %w", accesscontracts.ErrUnavailable, err)
	}
	if !ok {
		return nil, 0, errors.New("remote: duplicate challenge nonce")
	}
	return nonce, contracts.RemoteChallengeTTL, nil
}

// AuthenticateRemote verifies a Remote channel upgrade handshake (RM-020).
func (s *Service) AuthenticateRemote(ctx context.Context, deviceID string, nonce []byte, sig string) (*contracts.RemoteDevice, error) {
	if s.audience == "" {
		return nil, contracts.ErrNoAudience
	}
	d, err := s.Device(ctx, deviceID)
	if err != nil {
		if errors.Is(err, contracts.ErrNotFound) {
			return nil, contracts.ErrInvalidToken
		}
		return nil, err
	}
	_, found, err := s.stack.Cache.Ephemeral.GetAndDelete(ctx, remoteChallengeKey(deviceID, nonce))
	if err != nil {
		return nil, fmt.Errorf("%w: remote: consume challenge: %w", accesscontracts.ErrUnavailable, err)
	}
	if !found {
		return nil, contracts.ErrUnknownChallenge
	}
	if !protocol.VerifyRemoteChallenge(d.RemotePublicKey, s.audience, d.ID, nonce, sig) {
		return nil, contracts.ErrBadSignature
	}
	if err := s.checkDevice(ctx, d); err != nil {
		return nil, err
	}
	_ = s.TouchRemote(ctx, d.ID, s.now())
	return d, nil
}

// ValidateRemote re-checks an already-open Remote channel on pings/commands (RM-002).
func (s *Service) ValidateRemote(ctx context.Context, deviceID string, pairingVersion int) error {
	d, err := s.Device(ctx, deviceID)
	if errors.Is(err, contracts.ErrNotFound) {
		return &contracts.RemoteRefusal{Err: contracts.ErrRemotePairingRevoked, Reason: contracts.RemoteReasonDeviceDeleted}
	}
	if err != nil {
		return err
	}
	if d.PairingVersion != pairingVersion {
		return &contracts.RemoteRefusal{Err: contracts.ErrRemotePairingRevoked, Reason: contracts.RemoteReasonReplaced}
	}
	return s.checkDevice(ctx, d)
}

// TouchRemote stamps last_seen_at for an online device.
func (s *Service) TouchRemote(ctx context.Context, deviceID string, at time.Time) error {
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		return s.store.Touch(work, deviceID, at)
	})
}

func (s *Service) checkDevice(ctx context.Context, d *contracts.RemoteDevice) error {
	if d.Status != contracts.RemoteActive {
		reason := d.RevokeReason
		if reason == "" {
			reason = contracts.RemoteReasonNotActive
		}
		return &contracts.RemoteRefusal{Err: contracts.ErrRemotePairingRevoked, Reason: reason}
	}
	acc, err := s.access.GetAccount(ctx, d.PrincipalID)
	if errors.Is(err, accesscontracts.ErrNotFound) {
		return &contracts.RemoteRefusal{Err: contracts.ErrRemotePairingRevoked, Reason: contracts.RemoteReasonDeleted}
	}
	if err != nil {
		return err
	}
	if acc.Status != accesscontracts.StatusActive {
		return &contracts.RemoteRefusal{Err: contracts.ErrRemoteNotAllowed, Reason: contracts.RemoteReasonSuspended}
	}
	elig, err := s.Eligibility(ctx, d.PrincipalID)
	if err != nil {
		return err
	}
	if !elig.Allowed() {
		return &contracts.RemoteRefusal{Err: contracts.ErrRemoteNotAllowed, Reason: contracts.RemoteReasonNotAllowed}
	}
	dk, err := s.verifier.GetDeviceKey(ctx, d.DeviceKeyID)
	if err != nil && !errors.Is(err, accesscontracts.ErrNotFound) {
		return err
	}
	if err != nil || dk.Revoked {
		return &contracts.RemoteRefusal{Err: contracts.ErrRemoteDeviceKeyRevoked, Reason: contracts.RemoteReasonDeviceKeyRevoked}
	}
	perms, err := s.verifier.PermissionsOf(ctx, d.PrincipalID)
	if err != nil {
		return err
	}
	if !perms[foundation.PermRemoteEnable] {
		return &contracts.RemoteRefusal{
			Err:         contracts.ErrRemoteNotAllowed,
			Reason:      contracts.RemoteReasonPermissionMissing,
			PairingKept: true,
		}
	}
	return nil
}

func mapAccessErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, accesscontracts.ErrNotFound):
		return contracts.ErrNotFound
	case errors.Is(err, accesscontracts.ErrForbidden):
		return contracts.ErrForbidden
	case errors.Is(err, accesscontracts.ErrInvalid):
		return fmt.Errorf("%w: %s", contracts.ErrInvalid, strings.TrimSpace(err.Error()))
	default:
		return err
	}
}

var (
	_ contracts.RemotePairingService = (*Service)(nil)
	_ contracts.RemoteAuthenticator  = (*Service)(nil)
)
