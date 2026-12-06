package redisstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/developers-homelab/qalum/internal/identity"
)

// ChallengeStore is identity.ChallengeStore in Redis.
//
// One list per key id. Each element is "<expiry in unix ms>:<sha256 of the
// nonce in hex>". The nonce itself is not stored: the comparison inside the
// script is then between two digests, which tells a timing observer nothing
// about the nonce (the in-memory store compares in constant time for the same
// reason).
type ChallengeStore struct {
	rdb redis.UniversalClient
}

// NewChallengeStore returns a ChallengeStore over rdb.
func NewChallengeStore(rdb redis.UniversalClient) *ChallengeStore {
	return &ChallengeStore{rdb: rdb}
}

var _ identity.ChallengeStore = (*ChallengeStore)(nil)

func challengeKey(keyID string) string { return keyPrefix + "chal:" + keyID }

func challengeElement(nonce []byte, expires time.Time) string {
	sum := sha256.Sum256(nonce)
	return itoa(expires.UnixMilli()) + ":" + hex.EncodeToString(sum[:])
}

// issueScript pushes the newest challenge, keeps only the newest ARGV[2], and
// lets the whole list lapse once its newest member has (ARGV[3] ms from now).
var issueScript = redis.NewScript(`
redis.call('LPUSH', KEYS[1], ARGV[1])
redis.call('LTRIM', KEYS[1], 0, tonumber(ARGV[2]) - 1)
redis.call('PEXPIRE', KEYS[1], ARGV[3])
return 1
`)

// consumeScript removes expired members, and the first unexpired member whose
// digest is ARGV[1]. It returns 1 when that member existed.
var consumeScript = redis.NewScript(`
local items = redis.call('LRANGE', KEYS[1], 0, -1)
local now = tonumber(ARGV[2])
local found = 0
for _, item in ipairs(items) do
  local sep = string.find(item, ':', 1, true)
  local exp = tonumber(string.sub(item, 1, sep - 1))
  local digest = string.sub(item, sep + 1)
  if exp < now then
    redis.call('LREM', KEYS[1], 0, item)
  elseif found == 0 and digest == ARGV[1] then
    redis.call('LREM', KEYS[1], 1, item)
    found = 1
  end
end
return found
`)

// challengeLinger keeps a list a little past the expiry of its newest member,
// so Redis forgets it on its own once nothing in it could be spent. The
// logical expiry is the one in each element, checked against the caller's
// clock.
const challengeLinger = time.Minute

func (s *ChallengeStore) Issue(ctx context.Context, keyID string, nonce []byte, expires time.Time) error {
	ttl := time.Until(expires) + challengeLinger
	if ttl < challengeLinger {
		ttl = challengeLinger
	}
	err := issueScript.Run(ctx, s.rdb, []string{challengeKey(keyID)},
		challengeElement(nonce, expires), identity.MaxOutstandingChallenges, ttl.Milliseconds()).Err()
	if err != nil {
		return unavailable("issue challenge", err)
	}
	return nil
}

func (s *ChallengeStore) Consume(ctx context.Context, keyID string, nonce []byte, now time.Time) (bool, error) {
	sum := sha256.Sum256(nonce)
	found, err := consumeScript.Run(ctx, s.rdb, []string{challengeKey(keyID)},
		hex.EncodeToString(sum[:]), now.UnixMilli()).Int()
	if err != nil {
		return false, unavailable("consume challenge", err)
	}
	return found == 1, nil
}
