package redisstore

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/developers-homelab/qalum/internal/identity"
)

// RegistrationStore is identity.DeviceRegistrationStore in Redis: one JSON
// value per handle, expiring RegistrationRetention after the registration
// does. Updates are optimistic transactions (WATCH, read, MULTI/EXEC) retried
// when another instance got there first, so a decision is made exactly once
// across every instance sharing the cache.
type RegistrationStore struct {
	rdb redis.UniversalClient
	// index is a sorted set of the live registrations by when Redis will
	// forget them, which is what makes the bound below countable.
	index string
	max   int
}

// NewRegistrationStore returns a RegistrationStore over rdb, bounded at
// identity.MaxRegistrations like the in-memory one: the register endpoint
// takes no credential, and an unbounded flood would fill the cache that the
// challenges and the password throttle share.
func NewRegistrationStore(rdb redis.UniversalClient) *RegistrationStore {
	return &RegistrationStore{rdb: rdb, index: keyPrefix + "reg-index", max: identity.MaxRegistrations}
}

var _ identity.DeviceRegistrationStore = (*RegistrationStore)(nil)

func registrationKey(handle string) string { return keyPrefix + "reg:" + handle }

// updateAttempts bounds the optimistic retries. Each conflict means another
// update landed, and a registration is decided at most a handful of times, so
// running out says something is wrong rather than busy.
const updateAttempts = 16

// registrationRecord is the stored shape. It is spelled out rather than
// marshalling identity.DeviceRegistration directly, so a renamed Go field
// cannot silently change what an instance on the previous build reads.
type registrationRecord struct {
	Handle               string     `json:"handle"`
	PublicKey            []byte     `json:"public_key"`
	Hostname             string     `json:"hostname,omitempty"`
	Label                string     `json:"label,omitempty"`
	ClientAddress        string     `json:"client_address,omitempty"`
	ClientAddressTrusted bool       `json:"client_address_trusted,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	ExpiresAt            time.Time  `json:"expires_at"`
	Status               string     `json:"status"`
	DecidedAt            *time.Time `json:"decided_at,omitempty"`
	DecidedBy            string     `json:"decided_by,omitempty"`
	DeviceKeyID          string     `json:"device_key_id,omitempty"`
	ConfirmationDigest   []byte     `json:"confirmation_digest,omitempty"`
	ConfirmationAttempts int        `json:"confirmation_attempts,omitempty"`
}

func toRecord(r *identity.DeviceRegistration) registrationRecord {
	return registrationRecord{
		Handle: r.Handle, PublicKey: r.PublicKey, Hostname: r.Hostname, Label: r.Label,
		ClientAddress: r.ClientAddress, ClientAddressTrusted: r.ClientAddressTrusted,
		CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, Status: string(r.Status),
		DecidedAt: r.DecidedAt, DecidedBy: r.DecidedBy, DeviceKeyID: r.DeviceKeyID,
		ConfirmationDigest: r.ConfirmationDigest, ConfirmationAttempts: r.ConfirmationAttempts,
	}
}

func fromRecord(rec registrationRecord) *identity.DeviceRegistration {
	return &identity.DeviceRegistration{
		Handle: rec.Handle, PublicKey: ed25519.PublicKey(rec.PublicKey), Hostname: rec.Hostname, Label: rec.Label,
		ClientAddress: rec.ClientAddress, ClientAddressTrusted: rec.ClientAddressTrusted,
		CreatedAt: rec.CreatedAt, ExpiresAt: rec.ExpiresAt, Status: identity.RegistrationStatus(rec.Status),
		DecidedAt: rec.DecidedAt, DecidedBy: rec.DecidedBy, DeviceKeyID: rec.DeviceKeyID,
		ConfirmationDigest: rec.ConfirmationDigest, ConfirmationAttempts: rec.ConfirmationAttempts,
	}
}

func encodeRegistration(r *identity.DeviceRegistration) ([]byte, error) {
	return json.Marshal(toRecord(r))
}

func decodeRegistration(raw []byte) (*identity.DeviceRegistration, error) {
	var rec registrationRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("redis registration: %w", err)
	}
	return fromRecord(rec), nil
}

// createScript forgets index entries that have lapsed, refuses when the
// store is full (-1), writes the registration only if its handle is new (0 if
// it is not), and indexes it (1). KEYS: registration, index. ARGV: record,
// forget-at (unix ms), now (unix ms), bound.
var createScript = redis.NewScript(`
redis.call('ZREMRANGEBYSCORE', KEYS[2], '-inf', ARGV[3])
if redis.call('ZCARD', KEYS[2]) >= tonumber(ARGV[4]) then return -1 end
if not redis.call('SET', KEYS[1], ARGV[1], 'NX', 'PXAT', ARGV[2]) then return 0 end
redis.call('ZADD', KEYS[2], ARGV[2], KEYS[1])
redis.call('PEXPIREAT', KEYS[2], ARGV[2])
return 1
`)

func (s *RegistrationStore) CreateRegistration(ctx context.Context, r *identity.DeviceRegistration) error {
	raw, err := encodeRegistration(r)
	if err != nil {
		return err
	}
	forgetAt := r.ExpiresAt.Add(identity.RegistrationRetention).UnixMilli()
	res, err := createScript.Run(ctx, s.rdb, []string{registrationKey(r.Handle), s.index},
		raw, forgetAt, r.CreatedAt.UnixMilli(), s.max).Int()
	switch {
	case err != nil:
		return unavailable("create registration", err)
	case res == -1:
		return fmt.Errorf("%w: %d registrations are already waiting", identity.ErrUnavailable, s.max)
	case res == 0:
		return identity.ErrAlreadyExists
	}
	return nil
}

func (s *RegistrationStore) RegistrationByHandle(ctx context.Context, handle string) (*identity.DeviceRegistration, error) {
	raw, err := s.rdb.Get(ctx, registrationKey(handle)).Bytes()
	if isNil(err) {
		return nil, identity.ErrNotFound
	}
	if err != nil {
		return nil, unavailable("read registration", err)
	}
	return decodeRegistration(raw)
}

// errNotFoundInTx carries "no such key" out of the transaction function
// without being mistaken for a Redis failure.
var errNotFoundInTx = errors.New("not found")

func (s *RegistrationStore) UpdateRegistration(
	ctx context.Context, handle string, fn func(*identity.DeviceRegistration) error,
) (*identity.DeviceRegistration, error) {
	key := registrationKey(handle)
	var result *identity.DeviceRegistration
	var fnErr error
	txf := func(tx *redis.Tx) error {
		fnErr, result = nil, nil
		raw, err := tx.Get(ctx, key).Bytes()
		if isNil(err) {
			return errNotFoundInTx
		}
		if err != nil {
			return err
		}
		reg, err := decodeRegistration(raw)
		if err != nil {
			return err
		}
		if err := fn(reg); err != nil {
			fnErr = err
			return nil // nothing to write; not a transaction failure
		}
		out, err := encodeRegistration(reg)
		if err != nil {
			return err
		}
		_, err = tx.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.SetArgs(ctx, key, out, redis.SetArgs{KeepTTL: true})
			return nil
		})
		if err == nil {
			result = reg
		}
		return err
	}
	for i := 0; i < updateAttempts; i++ {
		err := s.rdb.Watch(ctx, txf, key)
		switch {
		case errors.Is(err, redis.TxFailedErr):
			continue // another update landed between our read and write
		case errors.Is(err, errNotFoundInTx):
			return nil, identity.ErrNotFound
		case err != nil:
			return nil, unavailable("update registration", err)
		case fnErr != nil:
			return nil, fnErr
		default:
			return result, nil
		}
	}
	return nil, unavailable("update registration", fmt.Errorf("%d conflicting updates in a row", updateAttempts))
}
