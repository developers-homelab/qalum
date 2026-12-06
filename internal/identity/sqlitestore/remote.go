package sqlitestore

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/predicate"
	"github.com/developers-homelab/qalum/internal/db/ent/principal"
	"github.com/developers-homelab/qalum/internal/db/ent/remotedevice"
	"github.com/developers-homelab/qalum/internal/db/ent/settingvalue"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/setting"
)

// remote.go persists Qalum Remote (DESIGN.qalum-remote.md): the pairings
// in remote_device, and the Remote setting (RM-001) in setting_value -- the
// global value of remote.access is the system default, an account's own value
// overrides it, and an account with none follows the default.
//
// remote_device has no foreign key onto principal, like every other table: a
// pairing goes with its account because DeletePrincipal removes it (RM-071),
// not because the database cascades.

// RemoteStore is the database-backed identity.RemoteStore.
type RemoteStore struct {
	c *ent.Client
	// Changed, when set, runs after the Remote setting changes, so the
	// setting system's copy of the global value is reread at once.
	Changed func(ctx context.Context)
}

// NewRemoteStore wraps c.
func NewRemoteStore(c *ent.Client) *RemoteStore { return &RemoteStore{c: c} }

var _ identity.RemoteStore = (*RemoteStore)(nil)

// remoteStamp writes a remote_device time at a fixed width, so comparing the
// strings compares the times: the device list pages and filters by them in
// SQL, and RFC3339Nano's dropped zeros would sort "…:54Z" after "…:54.5Z".
func remoteStamp(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

func parseOptRemoteStamp(s *string) *time.Time {
	if s == nil {
		return nil
	}
	t := parseStamp(*s)
	return &t
}

// --- the two settings (RM-001) ---

// RemoteDefault returns the stored system default, and false when an
// administrator never set one (or set it back to the built-in deny, which the
// setting system does not store).
func (s *RemoteStore) RemoteDefault(ctx context.Context) (identity.RemoteAccess, bool, error) {
	row, err := s.c.SettingValue.Query().Where(
		settingvalue.Name(setting.RemoteAccess), settingvalue.Provider(setting.ProviderGlobal), settingvalue.ProviderKey(""),
	).Only(ctx)
	if ent.IsNotFound(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return identity.RemoteAccess(row.Value), true, nil
}

// SetRemoteDefault stores the system default. Deny is the built-in default,
// so it is stored as no value, as ABP's setting manager would. Who changed it
// is in the audit trail.
func (s *RemoteStore) SetRemoteDefault(ctx context.Context, v identity.RemoteAccess, _ string, _ time.Time) error {
	if err := s.putRemoteAccess(ctx, setting.ProviderGlobal, "", v, identity.DefaultRemotePolicy); err != nil {
		return err
	}
	s.changed(ctx)
	return nil
}

func (s *RemoteStore) changed(ctx context.Context) {
	if s.Changed != nil {
		s.Changed(ctx)
	}
}

// putRemoteAccess stores one remote.access value, or removes it when it is
// the value the next provider down gives anyway.
func (s *RemoteStore) putRemoteAccess(ctx context.Context, provider, key string, v, cleared identity.RemoteAccess) error {
	if v == cleared {
		_, err := s.c.SettingValue.Delete().Where(
			settingvalue.Name(setting.RemoteAccess), settingvalue.Provider(provider), settingvalue.ProviderKey(key),
		).Exec(ctx)
		return err
	}
	return s.c.SettingValue.Create().
		SetName(setting.RemoteAccess).SetProvider(provider).SetProviderKey(key).SetValue(string(v)).
		OnConflictColumns(settingvalue.FieldName, settingvalue.FieldProvider, settingvalue.FieldProviderKey).
		UpdateValue().Exec(ctx)
}

// RemoteAccessOf reads the own setting of each principal that exists: allow
// or deny where it has a value of its own, follow where it has none.
func (s *RemoteStore) RemoteAccessOf(ctx context.Context, principalIDs ...string) (map[string]identity.RemoteAccess, error) {
	out := make(map[string]identity.RemoteAccess, len(principalIDs))
	if len(principalIDs) == 0 {
		return out, nil
	}
	ids, err := s.c.Principal.Query().Where(principal.IDIn(principalIDs...)).IDs(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		out[id] = identity.RemoteFollow
	}
	rows, err := s.c.SettingValue.Query().Where(
		settingvalue.Name(setting.RemoteAccess), settingvalue.Provider(setting.ProviderUser),
		settingvalue.ProviderKeyIn(ids...),
	).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ProviderKey] = identity.RemoteAccess(r.Value)
	}
	return out, nil
}

// SetRemoteAccess stores one account's own setting; follow removes it.
func (s *RemoteStore) SetRemoteAccess(ctx context.Context, principalID string, v identity.RemoteAccess) error {
	ok, err := s.c.Principal.Query().Where(principal.ID(principalID)).Exist(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return identity.ErrNotFound
	}
	if err := s.putRemoteAccess(ctx, setting.ProviderUser, principalID, v, identity.RemoteFollow); err != nil {
		return err
	}
	s.changed(ctx)
	return nil
}

// --- pairings (RM-010..RM-013) ---

// PutRemotePairing stores a pending pairing for d's device key, replacing the
// one the key already has. The account has to exist: there is no foreign key
// to say so, so the check is here, in the same transaction as the write.
func (s *RemoteStore) PutRemotePairing(ctx context.Context, d *identity.RemoteDevice) (*identity.RemoteDevice, error) {
	var prev *identity.RemoteDevice
	err := withTx(ctx, s.c, func(tx *ent.Tx) error {
		prev = nil
		exists, err := tx.Principal.Query().Where(principal.ID(d.PrincipalID)).Exist(ctx)
		if err != nil {
			return err
		}
		if !exists {
			return identity.ErrNotFound
		}
		row, err := tx.RemoteDevice.Query().Where(remotedevice.DeviceKeyID(d.DeviceKeyID)).Only(ctx)
		if ent.IsNotFound(err) {
			d.PairingVersion = 1
			return tx.RemoteDevice.Create().
				SetID(d.ID).
				SetPrincipalID(d.PrincipalID).
				SetDeviceKeyID(d.DeviceKeyID).
				SetRemotePublicKey([]byte(d.RemotePublicKey)).
				SetHostname(d.Hostname).
				SetStatus(string(identity.RemotePending)).
				SetPairingVersion(d.PairingVersion).
				SetCodeHash(hex.EncodeToString(d.CodeDigest)).
				SetCodeExpiresAt(remoteStamp(d.CodeExpiresAt)).
				SetFailedAttempts(0).
				SetCreatedAt(remoteStamp(d.CreatedAt)).
				Exec(ctx)
		}
		if err != nil {
			return err
		}
		// The device key's row is the machine's: it keeps its id, and the
		// version says this is a different pairing from the one before.
		prev = toRemoteDevice(row)
		d.ID = row.ID
		d.PairingVersion = row.PairingVersion + 1
		return tx.RemoteDevice.UpdateOneID(row.ID).
			SetPrincipalID(d.PrincipalID).
			SetRemotePublicKey([]byte(d.RemotePublicKey)).
			SetHostname(d.Hostname).
			SetStatus(string(identity.RemotePending)).
			SetPairingVersion(d.PairingVersion).
			SetCodeHash(hex.EncodeToString(d.CodeDigest)).
			SetCodeExpiresAt(remoteStamp(d.CodeExpiresAt)).
			SetFailedAttempts(0).
			SetCreatedAt(remoteStamp(d.CreatedAt)).
			ClearConfirmedAt().
			ClearRevokedAt().
			SetRevokeReason("").
			Exec(ctx)
	})
	if err != nil {
		return nil, normalizeUniqueErr(err, identity.ErrAlreadyExists)
	}
	return prev, nil
}

// RemoteDeviceByID fetches one pairing.
func (s *RemoteStore) RemoteDeviceByID(ctx context.Context, id string) (*identity.RemoteDevice, error) {
	row, err := s.c.RemoteDevice.Get(ctx, id)
	if ent.IsNotFound(err) {
		return nil, identity.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return toRemoteDevice(row), nil
}

// RemoteDevicesByPrincipal lists an account's pairings, newest first.
func (s *RemoteStore) RemoteDevicesByPrincipal(ctx context.Context, principalID string) ([]*identity.RemoteDevice, error) {
	rows, err := s.c.RemoteDevice.Query().
		Where(remotedevice.PrincipalID(principalID)).
		Order(ent.Desc(remotedevice.FieldCreatedAt), ent.Asc(remotedevice.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*identity.RemoteDevice, 0, len(rows))
	for _, r := range rows {
		out = append(out, toRemoteDevice(r))
	}
	return out, nil
}

// UpdateRemoteDevice applies fn to one pairing inside a transaction and writes
// back what fn left. fn must not touch the store: the SQLite handle has one
// connection, held by the transaction.
func (s *RemoteStore) UpdateRemoteDevice(ctx context.Context, id string, fn func(*identity.RemoteDevice) error) (*identity.RemoteDevice, error) {
	var out *identity.RemoteDevice
	err := withTx(ctx, s.c, func(tx *ent.Tx) error {
		row, err := tx.RemoteDevice.Get(ctx, id)
		if ent.IsNotFound(err) {
			return identity.ErrNotFound
		}
		if err != nil {
			return err
		}
		d := toRemoteDevice(row)
		if err := fn(d); err != nil {
			return err
		}
		upd := tx.RemoteDevice.UpdateOneID(id).
			SetHostname(d.Hostname).
			SetStatus(string(d.Status)).
			SetCodeHash(hex.EncodeToString(d.CodeDigest)).
			SetCodeExpiresAt(remoteStamp(d.CodeExpiresAt)).
			SetFailedAttempts(d.FailedAttempts).
			SetRevokeReason(d.RevokeReason)
		for _, col := range []struct {
			v     *time.Time
			set   func(string) *ent.RemoteDeviceUpdateOne
			clear func() *ent.RemoteDeviceUpdateOne
		}{
			{d.ConfirmedAt, upd.SetConfirmedAt, upd.ClearConfirmedAt},
			{d.LastSeenAt, upd.SetLastSeenAt, upd.ClearLastSeenAt},
			{d.RevokedAt, upd.SetRevokedAt, upd.ClearRevokedAt},
		} {
			if col.v != nil {
				col.set(remoteStamp(*col.v))
			} else {
				col.clear()
			}
		}
		if err := upd.Exec(ctx); err != nil {
			return err
		}
		out = d
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// followers matches pairings whose account follows the system default: it has
// no remote.access value of its own. The subquery keeps it one statement, so a
// policy change sees every follower as they stand at that moment.
func followers() predicate.RemoteDevice {
	return func(s *entsql.Selector) {
		t := entsql.Table(settingvalue.Table)
		s.Where(entsql.NotIn(s.C(remotedevice.FieldPrincipalID),
			entsql.Select(t.C(settingvalue.FieldProviderKey)).From(t).
				Where(entsql.And(
					entsql.EQ(t.C(settingvalue.FieldName), setting.RemoteAccess),
					entsql.EQ(t.C(settingvalue.FieldProvider), setting.ProviderUser),
				))))
	}
}

// errRemoteScope is a revocation that names no scope, or more than one. A
// scope that silently meant "everything" would be the worst way to be wrong.
var errRemoteScope = errors.New("sqlitestore: a Remote revocation needs exactly one scope")

// RevokeRemoteDevices revokes the pending and active pairings in scope. A
// revoked one keeps the reason and time it was first revoked with.
func (s *RemoteStore) RevokeRemoteDevices(ctx context.Context, scope identity.RemoteRevokeScope, reason string, at time.Time) ([]*identity.RemoteDevice, error) {
	var where predicate.RemoteDevice
	set := 0
	if scope.DeviceID != "" {
		where, set = remotedevice.ID(scope.DeviceID), set+1
	}
	if scope.PrincipalID != "" {
		where, set = remotedevice.PrincipalID(scope.PrincipalID), set+1
	}
	if scope.DeviceKeyID != "" {
		where, set = remotedevice.DeviceKeyID(scope.DeviceKeyID), set+1
	}
	if scope.Followers {
		where, set = followers(), set+1
	}
	if set != 1 {
		return nil, errRemoteScope
	}
	live := remotedevice.StatusIn(string(identity.RemotePending), string(identity.RemoteActive))
	var out []*identity.RemoteDevice
	err := withTx(ctx, s.c, func(tx *ent.Tx) error {
		out = nil
		rows, err := tx.RemoteDevice.Query().Where(where, live).All(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		ids := make([]string, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		stamp := remoteStamp(at)
		if _, err := tx.RemoteDevice.Update().
			Where(remotedevice.IDIn(ids...), live).
			SetStatus(string(identity.RemoteRevoked)).
			SetRevokedAt(stamp).
			SetRevokeReason(reason).
			Save(ctx); err != nil {
			return err
		}
		revokedAt := parseStamp(stamp)
		for _, r := range rows {
			d := toRemoteDevice(r)
			d.Status = identity.RemoteRevoked
			d.RevokedAt = &revokedAt
			d.RevokeReason = reason
			out = append(out, d)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteRemoteDevice removes a pairing.
func (s *RemoteStore) DeleteRemoteDevice(ctx context.Context, id string) error {
	n, err := s.c.RemoteDevice.Delete().Where(remotedevice.ID(id)).Exec(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return identity.ErrNotFound
	}
	return nil
}

// TouchRemoteDevice records when a device was last online.
func (s *RemoteStore) TouchRemoteDevice(ctx context.Context, id string, at time.Time) error {
	_, err := s.c.RemoteDevice.Update().Where(remotedevice.ID(id)).SetLastSeenAt(remoteStamp(at)).Save(ctx)
	return err
}

// ListRemoteDevices pages every pairing, newest first, keyset on
// (created_at, id) like the principal list and for the same reason: deleting
// devices while paging through them must not make the page skip one.
func (s *RemoteStore) ListRemoteDevices(ctx context.Context, f identity.RemoteDeviceFilter) (*identity.RemoteDevicePage, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = DefaultPageSize
	}
	if limit > MaxPageSize {
		limit = MaxPageSize
	}
	q := s.c.RemoteDevice.Query()
	if !f.SeenBefore.IsZero() {
		before := remoteStamp(f.SeenBefore)
		// Never seen counts as not seen since it was paired: a device paired
		// a year ago that never came online is exactly what this filter is
		// for.
		q.Where(remotedevice.Or(
			remotedevice.LastSeenAtLT(before),
			remotedevice.And(remotedevice.LastSeenAtIsNil(), remotedevice.CreatedAtLT(before)),
		))
	}
	if f.Cursor != "" {
		createdAt, id, err := decodeCursor(f.Cursor)
		if err != nil {
			return nil, err
		}
		q.Where(remotedevice.Or(
			remotedevice.CreatedAtLT(createdAt),
			remotedevice.And(remotedevice.CreatedAtEQ(createdAt), remotedevice.IDLT(id)),
		))
	}
	rows, err := q.
		Order(ent.Desc(remotedevice.FieldCreatedAt), ent.Desc(remotedevice.FieldID)).
		Limit(limit + 1).
		All(ctx)
	if err != nil {
		return nil, err
	}
	page := &identity.RemoteDevicePage{}
	for _, r := range rows {
		page.Devices = append(page.Devices, toRemoteDevice(r))
	}
	if len(rows) > limit {
		last := rows[limit-1]
		page.Devices = page.Devices[:limit]
		page.NextCursor = encodeCursor(last.CreatedAt, last.ID)
	}
	return page, nil
}

func toRemoteDevice(e *ent.RemoteDevice) *identity.RemoteDevice {
	d := &identity.RemoteDevice{
		ID:              e.ID,
		PrincipalID:     e.PrincipalID,
		DeviceKeyID:     e.DeviceKeyID,
		RemotePublicKey: ed25519.PublicKey(append([]byte(nil), e.RemotePublicKey...)),
		Hostname:        e.Hostname,
		Status:          identity.RemotePairingStatus(e.Status),
		PairingVersion:  e.PairingVersion,
		CodeExpiresAt:   parseStamp(e.CodeExpiresAt),
		FailedAttempts:  e.FailedAttempts,
		CreatedAt:       parseStamp(e.CreatedAt),
		ConfirmedAt:     parseOptRemoteStamp(e.ConfirmedAt),
		LastSeenAt:      parseOptRemoteStamp(e.LastSeenAt),
		RevokedAt:       parseOptRemoteStamp(e.RevokedAt),
		RevokeReason:    e.RevokeReason,
	}
	if e.CodeHash != "" {
		if raw, err := hex.DecodeString(e.CodeHash); err == nil {
			d.CodeDigest = raw
		}
	}
	return d
}
