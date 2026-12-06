// Package redisstore keeps the short-lived login state in Redis when a
// deployment sets cache.url: the challenges a device key signs, the
// registrations waiting for approval, and the password throttle.
//
// Each store is the Redis twin of an in-memory one in package identity, and
// both are held to the same contract (identity/identitytest). Every operation
// that has to be atomic is one Lua script or one optimistic transaction, so
// two server instances sharing the cache cannot interleave inside it.
//
// A Redis failure is returned wrapping identity.ErrUnavailable. The services
// above turn that into a 503, never into "your challenge expired" or "wrong
// password", which would send the caller after a problem it does not have.
package redisstore

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/redis/go-redis/v9"

	"github.com/developers-homelab/qalum/internal/identity"
)

// keyPrefix namespaces everything qalum writes. One Redis database serves
// one deployment; two deployments sharing a server use different database
// numbers in their cache.url.
const keyPrefix = "qalum:"

// unavailable wraps a Redis failure. redis.Nil is not a failure and never
// reaches here: each caller turns it into the answer it means.
func unavailable(what string, err error) error {
	return fmt.Errorf("redis %s: %w: %v", what, identity.ErrUnavailable, err)
}

// isNil reports whether err is Redis saying "no such key".
func isNil(err error) bool { return errors.Is(err, redis.Nil) }

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
