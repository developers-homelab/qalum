package redisstore

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/developers-homelab/qalum/internal/identity"
)

// Throttle is identity.LoginThrottle in Redis. Each count is a hash holding
// the failure count (f) and the time of the last failure in unix ms (l),
// expiring when its policy would forget it; each familiar mark is a string
// holding until when (unix ms) the pair is familiar. Reserve is one script
// over every key an attempt touches, so instances sharing the cache cannot
// interleave inside it and a parallel burst is counted one attempt at a time.
//
// Which counts there are comes from identity.ThrottleCounts, as it does for
// the in-memory throttle. The backoff arithmetic is repeated in the script
// (identity.ThrottlePolicy is the reference); the shared contract tests run
// against both implementations, which is what keeps the two from drifting.
type Throttle struct {
	rdb redis.UniversalClient
}

// NewThrottle returns a Throttle over rdb.
func NewThrottle(rdb redis.UniversalClient) *Throttle { return &Throttle{rdb: rdb} }

var _ identity.LoginThrottle = (*Throttle)(nil)

// reserveScript: KEYS[1] is the pair's familiar mark, KEYS[2..] the counts.
// ARGV[1] is now (ms); then, per count, five values -- free, base (ms), max
// (ms), forget (ms), and 1 if a familiar pair does not wait for it. If any
// count still has to wait it returns the longest wait in ms and writes
// nothing; otherwise it counts one failure in every count and returns 0.
var reserveScript = redis.NewScript(`
local now = tonumber(ARGV[1])
local familiar = tonumber(redis.call('GET', KEYS[1]) or '0') >= now
local function policy(i)
  local o = 1 + (i - 2) * 5
  return tonumber(ARGV[o + 1]), tonumber(ARGV[o + 2]), tonumber(ARGV[o + 3]), tonumber(ARGV[o + 4]), ARGV[o + 5] == '1'
end
local counts = {}
local wait = 0
for i = 2, #KEYS do
  local free, base, maxd, forget, skippable = policy(i)
  local f = tonumber(redis.call('HGET', KEYS[i], 'f') or '0')
  local l = tonumber(redis.call('HGET', KEYS[i], 'l') or '0')
  if f > 0 and now - l > forget then f = 0 end
  counts[i] = f
  local over = f - free
  if over > 0 and not (skippable and familiar) then
    local d = base
    local n = 1
    while n < over and d < maxd do
      d = d * 2
      n = n + 1
    end
    if d > maxd then d = maxd end
    local left = l + d - now
    if left > wait then wait = left end
  end
end
if wait > 0 then return wait end
for i = 2, #KEYS do
  local _, _, _, forget = policy(i)
  redis.call('HSET', KEYS[i], 'f', counts[i] + 1, 'l', now)
  redis.call('PEXPIRE', KEYS[i], forget)
end
return 0
`)

// succeedScript: KEYS[1] is the pair's familiar mark, KEYS[2..] the counts.
// ARGV[1] is until when (ms) the pair is familiar and ARGV[2] how long the mark
// is kept (ms); then per count 1 to clear it, or 0 to give it one failure back.
var succeedScript = redis.NewScript(`
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
for i = 2, #KEYS do
  local f = tonumber(redis.call('HGET', KEYS[i], 'f') or '0')
  if ARGV[i + 1] == '1' or f <= 1 then
    redis.call('DEL', KEYS[i])
  else
    redis.call('HSET', KEYS[i], 'f', f - 1)
  end
end
return 1
`)

func throttleKeys(account, source string, counts []identity.ThrottleCount) []string {
	keys := []string{keyPrefix + "thr:" + identity.ThrottleFamiliarKey(account, source)}
	for _, c := range counts {
		keys = append(keys, keyPrefix+"thr:"+c.Key)
	}
	return keys
}

func flag(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (t *Throttle) Reserve(ctx context.Context, account, source string, now time.Time) (time.Duration, error) {
	counts := identity.ThrottleCounts(account, source)
	args := []any{now.UnixMilli()}
	for _, c := range counts {
		p := c.Policy
		args = append(args, p.Free, p.Base.Milliseconds(), p.Max.Milliseconds(), p.Forget.Milliseconds(), flag(c.SkippedWhenFamiliar))
	}
	ms, err := reserveScript.Run(ctx, t.rdb, throttleKeys(account, source, counts), args...).Int64()
	if err != nil {
		return 0, unavailable("reserve attempt", err)
	}
	return time.Duration(ms) * time.Millisecond, nil
}

func (t *Throttle) Succeed(ctx context.Context, account, source string, now time.Time) error {
	counts := identity.ThrottleCounts(account, source)
	args := []any{now.Add(identity.FamiliarFor).UnixMilli(), identity.FamiliarFor.Milliseconds()}
	for _, c := range counts {
		args = append(args, flag(c.ClearedOnSuccess))
	}
	if err := succeedScript.Run(ctx, t.rdb, throttleKeys(account, source, counts), args...).Err(); err != nil {
		return unavailable("clear throttle", err)
	}
	return nil
}
