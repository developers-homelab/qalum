// Package cache opens the Redis connection that the short-lived login state
// lives in when a deployment configures one (cache.url).
//
// It deliberately offers no key-value abstraction of its own. Each piece of
// state that moves here -- challenges, pending registrations, the password
// throttle -- needs a different atomic operation, and each is written against
// Redis directly in internal/identity/redisstore, next to its in-memory twin.
package cache

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/developers-homelab/qalum/internal/config"
)

// PingTimeout bounds the connectivity check at startup. A cache that does not
// answer within it is treated as absent, and the server refuses to start
// rather than come up with its login state somewhere it cannot reach.
const PingTimeout = 5 * time.Second

// Open connects to the Redis named by rawURL and checks that it answers. The
// returned error names the URL with its password masked.
func Open(ctx context.Context, rawURL string) (*redis.Client, error) {
	shown := config.RedactedCacheURL(rawURL)
	opts, err := redis.ParseURL(rawURL)
	if err != nil {
		// The parser's message can quote the URL it was given, password and
		// all, so it is not passed on.
		return nil, fmt.Errorf("cache.url %s: not a Redis URL", shown)
	}
	budget(opts)
	client := redis.NewClient(opts)
	pctx, cancel := context.WithTimeout(ctx, PingTimeout)
	defer cancel()
	if err := client.Ping(pctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("cache.url %s: the cache did not answer: %w", shown, err)
	}
	if err := checkVersion(pctx, client); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("cache.url %s: %w", shown, err)
	}
	return client, nil
}

// budget gives each cache call a short leash unless the URL set one. A login
// request waits on the cache; with the client's defaults (5 s dials, several
// retries) a cache that drops packets rather than refusing them holds every
// login, challenge and password check for tens of seconds before the 503 it
// should have been. Query parameters in cache.url (dial_timeout, read_timeout,
// write_timeout, max_retries) still win.
func budget(opts *redis.Options) {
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
}

// MinVersion is the oldest Redis the stores work against: SET with PXAT is
// 6.2, and earlier servers answer PING and then refuse every registration.
var MinVersion = [3]int{6, 2, 0}

// checkVersion refuses a server older than MinVersion. Valkey and other
// compatible servers report the Redis version they implement.
func checkVersion(ctx context.Context, client *redis.Client) error {
	info, err := client.Info(ctx, "server").Result()
	if err != nil {
		return fmt.Errorf("could not read the cache's version: %w", err)
	}
	v, ok := ParseRedisVersion(info)
	if !ok {
		return fmt.Errorf("could not read the cache's version from INFO")
	}
	for i := range v {
		if v[i] != MinVersion[i] {
			if v[i] < MinVersion[i] {
				return fmt.Errorf("the cache is Redis %d.%d.%d; at least %d.%d is required",
					v[0], v[1], v[2], MinVersion[0], MinVersion[1])
			}
			break
		}
	}
	return nil
}

// ParseRedisVersion reads redis_version from an INFO server reply.
func ParseRedisVersion(info string) ([3]int, bool) {
	var v [3]int
	for _, line := range strings.Split(info, "\n") {
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, "redis_version:")
		if !ok {
			continue
		}
		parts := strings.SplitN(rest, ".", 3)
		for i, p := range parts {
			// Leading digits only: "0-rc1" is 0.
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
