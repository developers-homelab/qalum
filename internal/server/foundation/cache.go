package foundation

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	pgclock "github.com/pangolin-framework/pangolin/kernel/clock"

	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/platform/cache"
	pgredis "github.com/pangolin-framework/pangolin/platform/cache/redis"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	goredis "github.com/redis/go-redis/v9"

	"github.com/developers-homelab/qalum/internal/config"
)

const (
	redisPingTimeout     = 5 * time.Second
	defaultMemoryCacheSz = 4096
	defaultEphemeralSz   = 65536
)

var minRedisVersion = [3]int{6, 2, 0}

// CacheBundle groups the scoped cache, ephemeral state store, rate-limit store,
// login-throttle store, and OIDC state store backed either by in-process memory
// or by Redis when cache.url is configured.
type CacheBundle struct {
	Cache              cache.Store
	Ephemeral          cache.EphemeralStore
	RateLimitStore     ratelimit.Store
	LoginThrottleStore ratelimit.LoginThrottleStore
	OIDCStateStore     oidc.StateStore
	Redis              *goredis.Client
	Close              func() error
}

// OpenCache initializes either in-memory or Redis-backed panGOlin cache and
// rate-limit stores. When cache.url is set, connectivity and minimum Redis 6.2
// version are verified fail-closed (ID-081).
func OpenCache(ctx context.Context, cfg *config.Config, clock func() time.Time) (*CacheBundle, error) {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	rawURL := ""
	if cfg != nil {
		rawURL = strings.TrimSpace(cfg.Cache.URL)
	}
	if rawURL == "" {
		memCache, err := cache.NewMemory("qalum", "v1", defaultMemoryCacheSz)
		if err != nil {
			return nil, fmt.Errorf("foundation: memory cache: %w", err)
		}
		memEph, err := cache.NewMemoryEphemeral(defaultEphemeralSz, cache.WithEphemeralClock(pgclock.Func(clock)))
		if err != nil {
			return nil, fmt.Errorf("foundation: memory ephemeral store: %w", err)
		}
		return &CacheBundle{
			Cache:              memCache,
			Ephemeral:          memEph,
			RateLimitStore:     ratelimit.NewMemoryStore(),
			LoginThrottleStore: ratelimit.NewMemoryLoginThrottleStore(),
			OIDCStateStore:     NewEphemeralOIDCStateStore(memEph, clock),
			Close:              func() error { return nil },
		}, nil
	}

	client, err := openRedisClient(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	redisCache, err := pgredis.NewCache(client, "qalum", "v1", pgredis.WithPrefix("qalum:"))
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("foundation: redis cache: %w", err)
	}
	redisEph, err := pgredis.NewEphemeralStore(client, pgredis.WithPrefix("qalum:"))
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("foundation: redis ephemeral store: %w", err)
	}
	rlStore, err := pgredis.NewRateLimitStore(client, pgredis.WithPrefix("qalum:"))
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("foundation: redis ratelimit store: %w", err)
	}
	ltStore, err := pgredis.NewLoginThrottleStore(client, pgredis.WithPrefix("qalum:"))
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("foundation: redis login throttle store: %w", err)
	}
	return &CacheBundle{
		Cache:              redisCache,
		Ephemeral:          redisEph,
		RateLimitStore:     rlStore,
		LoginThrottleStore: ltStore,
		OIDCStateStore:     NewEphemeralOIDCStateStore(redisEph, clock),
		Redis:              client,
		Close:              client.Close,
	}, nil
}

func openRedisClient(ctx context.Context, rawURL string) (*goredis.Client, error) {
	shown := config.RedactedCacheURL(rawURL)
	opts, err := goredis.ParseURL(rawURL)
	if err != nil {
		return nil, fmt.Errorf("cache.url %s: not a valid Redis URL", shown)
	}
	if opts.DialTimeout == 0 {
		opts.DialTimeout = 2 * time.Second
	}
	if opts.ReadTimeout == 0 {
		opts.ReadTimeout = time.Second
	}
	if opts.WriteTimeout == 0 {
		opts.WriteTimeout = time.Second
	}
	if opts.MaxRetries == 0 {
		opts.MaxRetries = 1
	}
	if opts.DialerRetries == 0 {
		opts.DialerRetries = 1
	}
	client := goredis.NewClient(opts)
	pctx, cancel := context.WithTimeout(ctx, redisPingTimeout)
	defer cancel()
	if err := client.Ping(pctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("cache.url %s: ping failed: %w", shown, err)
	}
	if err := checkRedisVersion(pctx, client); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("cache.url %s: %w", shown, err)
	}
	return client, nil
}

func checkRedisVersion(ctx context.Context, client *goredis.Client) error {
	info, err := client.Info(ctx, "server").Result()
	if err != nil {
		return fmt.Errorf("read server version: %w", err)
	}
	v, ok := parseRedisVersion(info)
	if !ok {
		return fmt.Errorf("could not parse redis_version from INFO")
	}
	for i := range v {
		if v[i] != minRedisVersion[i] {
			if v[i] < minRedisVersion[i] {
				return fmt.Errorf("Redis %d.%d.%d is older than required %d.%d",
					v[0], v[1], v[2], minRedisVersion[0], minRedisVersion[1])
			}
			break
		}
	}
	return nil
}

func parseRedisVersion(info string) ([3]int, bool) {
	var v [3]int
	for _, line := range strings.Split(info, "\n") {
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, "redis_version:")
		if !ok {
			continue
		}
		parts := strings.SplitN(rest, ".", 3)
		for i, p := range parts {
			end := 0
			for end < len(p) && p[end] >= '0' && p[end] <= '9' {
				end++
			}
			n, err := strconv.Atoi(p[:end])
			if err != nil {
				return v, false
			}
			v[i] = n
		}
		return v, true
	}
	return v, false
}

// EphemeralOIDCStateStore adapts panGOlin's cache.EphemeralStore (in-memory or
// Redis Lua) to oidc.StateStore so CSRF states and link tickets are atomic and
// multi-replica safe.
type EphemeralOIDCStateStore struct {
	store cache.EphemeralStore
	clock func() time.Time
}

// NewEphemeralOIDCStateStore constructs an oidc.StateStore backed by store.
func NewEphemeralOIDCStateStore(store cache.EphemeralStore, clock func() time.Time) *EphemeralOIDCStateStore {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &EphemeralOIDCStateStore{store: store, clock: clock}
}

func (s *EphemeralOIDCStateStore) ttlFor(expiresAt time.Time) time.Duration {
	ttl := expiresAt.Sub(s.clock().UTC())
	if ttl <= 0 {
		return time.Second
	}
	return ttl
}

func (s *EphemeralOIDCStateStore) PutState(ctx context.Context, state string, val oidc.AuthState) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	ok, err := s.store.SetNX(ctx, "oidc:state:"+state, raw, s.ttlFor(val.ExpiresAt))
	if err != nil {
		return err
	}
	if !ok {
		return oidc.ErrConflict
	}
	return nil
}

func (s *EphemeralOIDCStateStore) TakeState(ctx context.Context, state string) (oidc.AuthState, bool, error) {
	raw, found, err := s.store.GetAndDelete(ctx, "oidc:state:"+state)
	if err != nil || !found {
		return oidc.AuthState{}, false, err
	}
	var val oidc.AuthState
	if err := json.Unmarshal(raw, &val); err != nil {
		return oidc.AuthState{}, false, err
	}
	return val, true, nil
}

func (s *EphemeralOIDCStateStore) PutTicket(ctx context.Context, ticket string, val oidc.LinkTicket) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	ok, err := s.store.SetNX(ctx, "oidc:ticket:"+ticket, raw, s.ttlFor(val.ExpiresAt))
	if err != nil {
		return err
	}
	if !ok {
		return oidc.ErrConflict
	}
	return nil
}

func (s *EphemeralOIDCStateStore) PeekTicket(ctx context.Context, ticket string) (oidc.LinkTicket, bool, error) {
	raw, found, err := s.store.Get(ctx, "oidc:ticket:"+ticket)
	if err != nil || !found {
		return oidc.LinkTicket{}, false, err
	}
	var val oidc.LinkTicket
	if err := json.Unmarshal(raw, &val); err != nil {
		return oidc.LinkTicket{}, false, err
	}
	return val, true, nil
}

func (s *EphemeralOIDCStateStore) TakeTicket(ctx context.Context, ticket string) (oidc.LinkTicket, bool, error) {
	raw, found, err := s.store.GetAndDelete(ctx, "oidc:ticket:"+ticket)
	if err != nil || !found {
		return oidc.LinkTicket{}, false, err
	}
	var val oidc.LinkTicket
	if err := json.Unmarshal(raw, &val); err != nil {
		return oidc.LinkTicket{}, false, err
	}
	return val, true, nil
}

var _ oidc.StateStore = (*EphemeralOIDCStateStore)(nil)
