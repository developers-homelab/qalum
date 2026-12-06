package identity

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"
)

// throttle.go is the password throttle of ID-022, with exponential backoff. It
// replaced a token bucket that counted every attempt, successes included,
// refilled at a constant rate, and kept one entry per username anybody ever
// typed, forever.
//
// Every attempt is counted three ways, and each count backs off on its own:
//
//   - the pair, one account from one source. This is where the steep backoff
//     is. Somebody guessing at an account slows down only themselves, so
//     knowing a username is no longer enough to keep its owner waiting by
//     sending a wrong password every quarter of an hour -- which it was while
//     the account was counted across every source.
//   - the source, across every account it tries: one password tried against
//     many accounts.
//   - the account, across every source: guessing spread over many addresses.
//     It allows far more failures than the pair, and a source the account
//     has lately logged in from (a familiar one) does not wait for it, so the
//     spread-out attack that trips it does not lock the owner out of where
//     they usually log in.
//
// An attempt is reserved before the password is checked: in one atomic step
// the throttle checks that nothing has to wait, and counts the attempt as a
// failure. A success then clears the pair, makes it familiar, and gives the
// source and the account their attempt back. Checking first and counting after
// the (deliberately slow) password check would let a burst of parallel
// attempts all see "no wait" before any of them was counted.
//
// A success leaves the source's and the account's earlier failures alone. The
// source's, because an attacker with an account of their own could otherwise
// log into it between guesses at somebody else's and keep their source clean;
// the account's, because they are somebody else's guesses, and wiping them
// whenever the owner logs in would hand the guessers a fresh allowance.
//
// The state lives in the login state cache (§2.3): this process's memory by
// default, Redis with cache.url, so instances sharing the cache share the
// counts and N of them do not mean N times the guesses.

// ThrottlePolicy is how one kind of count backs off.
type ThrottlePolicy struct {
	// Free is how many failures cost nothing.
	Free int
	// Base is the wait after the first failure past Free; each further one
	// doubles it.
	Base time.Duration
	// Max caps the wait, so a targeted account is slowed, not locked out
	// for good by somebody else's guessing.
	Max time.Duration
	// Forget is how long after the last failure the count starts again.
	Forget time.Duration
}

// The shipped policies (ID-022). The pair is the strict one: guessing one
// account's password is the attack, and five is more than a person mistyping
// needs. A source gets more room because one address can be many people. The
// account's allowance is for many sources together; a hundred is the most
// consecutive failures NIST SP 800-63B-4 §3.2.2 allows on one authenticator.
var (
	PairThrottle    = ThrottlePolicy{Free: 5, Base: time.Second, Max: 15 * time.Minute, Forget: time.Hour}
	SourceThrottle  = ThrottlePolicy{Free: 20, Base: time.Second, Max: 15 * time.Minute, Forget: time.Hour}
	AccountThrottle = ThrottlePolicy{Free: 100, Base: time.Second, Max: 15 * time.Minute, Forget: time.Hour}
)

// FamiliarFor is how long a success from a source keeps that source familiar
// to the account.
const FamiliarFor = 30 * 24 * time.Hour

// Delay is the wait after failures failures.
func (p ThrottlePolicy) Delay(failures int) time.Duration {
	over := failures - p.Free
	if over <= 0 {
		return 0
	}
	d := p.Base
	for i := 1; i < over && d < p.Max; i++ {
		d *= 2
	}
	if d > p.Max {
		d = p.Max
	}
	return d
}

// WaitAt is how long is left at now of the wait failures failures imposed,
// the last at last. The Redis throttle computes the same thing inside a
// script; the shared contract tests are what keep the two in step.
func (p ThrottlePolicy) WaitAt(failures int, last, now time.Time) time.Duration {
	if failures == 0 || now.Sub(last) > p.Forget {
		return 0
	}
	if left := last.Add(p.Delay(failures)).Sub(now); left > 0 {
		return left
	}
	return 0
}

// RateLimitedError is a refused attempt and how long until the next one is
// worth making. It is ErrRateLimited.
type RateLimitedError struct{ RetryAfter time.Duration }

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("%v; retry after %s", ErrRateLimited, e.RetryAfter.Round(time.Second))
}

func (e *RateLimitedError) Is(target error) bool { return target == ErrRateLimited }

// RetryAfterOf is how long a rate-limited error says to wait, or zero.
func RetryAfterOf(err error) time.Duration {
	var rl *RateLimitedError
	if errors.As(err, &rl) {
		return rl.RetryAfter
	}
	return 0
}

// RetryAfterSeconds is the Retry-After value for a rate-limited error: the
// wait rounded up to whole seconds, and at least one, since zero would invite
// the immediate retry the header is there to prevent.
func RetryAfterSeconds(err error) int {
	d := RetryAfterOf(err)
	s := int((d + time.Second - 1) / time.Second)
	if s < 1 {
		s = 1
	}
	return s
}

// LoginThrottle keeps the failure counts. An empty source is an unknown one:
// there is no source count, and every attempt at an account without a source
// shares one pair. Every implementation keeps the contract in
// identitytest.LoginThrottleContract; a failure to reach the store is an error
// wrapping ErrUnavailable, and the caller refuses the attempt.
type LoginThrottle interface {
	// Reserve is one atomic step: if any of the attempt's counts still has
	// to wait at now -- the account's only when the pair is not familiar --
	// it returns the longest wait and records nothing; otherwise it counts
	// this attempt as a failure in every one and returns zero.
	Reserve(ctx context.Context, account, source string, now time.Time) (time.Duration, error)
	// Succeed is the reserved attempt having been right, at now: the pair's
	// failures are cleared and it is familiar for FamiliarFor; the source
	// and the account get this attempt back and keep their earlier failures.
	Succeed(ctx context.Context, account, source string, now time.Time) error
}

// ThrottleCount is one of the counts an attempt is made against.
type ThrottleCount struct {
	// Key names the count in the store.
	Key    string
	Policy ThrottlePolicy
	// SkippedWhenFamiliar: a familiar pair does not wait for this count
	// (it is still counted).
	SkippedWhenFamiliar bool
	// ClearedOnSuccess: a success forgets every failure in this count, not
	// only its own.
	ClearedOnSuccess bool
}

// ThrottleCounts are the counts an attempt at account from source is made
// against: the pair, the account, and the source when there is one. Both
// implementations go through this list, so they agree on what is counted
// where.
func ThrottleCounts(account, source string) []ThrottleCount {
	counts := []ThrottleCount{
		{Key: ThrottlePairKey(account, source), Policy: PairThrottle, ClearedOnSuccess: true},
		{Key: ThrottleAccountKey(account), Policy: AccountThrottle, SkippedWhenFamiliar: true},
	}
	if source != "" {
		counts = append(counts, ThrottleCount{Key: ThrottleSourceKey(source), Policy: SourceThrottle})
	}
	return counts
}

// ThrottleAccountKey is how an account is named in the throttle: a digest of
// the username, which is whatever anybody typed -- up to the size of a login
// body -- and is kept out of key names a monitoring tool would print.
func ThrottleAccountKey(account string) string {
	sum := sha256.Sum256([]byte(account))
	return "a:" + hex.EncodeToString(sum[:])
}

// ThrottleSourceKey is how a source address is named in the throttle. A port
// is dropped -- a caller handing over the transport peer as it stands would
// otherwise make every connection a new source. An IPv6 address is counted by
// its /64: one end user is routinely handed a whole /64, and per-address
// counting would let them change address between guesses.
func ThrottleSourceKey(source string) string {
	addr, err := netip.ParseAddr(source)
	if err != nil {
		if ap, perr := netip.ParseAddrPort(source); perr == nil {
			addr, err = ap.Addr(), nil
		}
	}
	if err != nil {
		return "s:" + source
	}
	addr = addr.Unmap()
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			return "s:" + p.String()
		}
	}
	return "s:" + addr.String()
}

// ThrottlePairKey names the count of one account from one source.
func ThrottlePairKey(account, source string) string { return "p:" + pairDigest(account, source) }

// ThrottleFamiliarKey names the mark that account has lately logged in from
// source.
func ThrottleFamiliarKey(account, source string) string { return "k:" + pairDigest(account, source) }

// pairDigest names a pair by the source's key -- so the port and /64 rules
// apply -- and the username. The source key goes first with its length, so
// the two cannot run into each other.
func pairDigest(account, source string) string {
	src := ThrottleSourceKey(source)
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%s%s", len(src), src, account)))
	return hex.EncodeToString(sum[:])
}

// MaxThrottleEntries bounds each part of the in-memory throttle. Every
// username anybody types gets entries -- unknown ones too, so that a wait does
// not say which accounts exist -- so without a bound an unauthenticated caller
// could grow it without end.
const MaxThrottleEntries = 100_000

type throttleEntry struct {
	key      string
	failures int
	// last is the last failure, or for a familiar mark the success.
	last time.Time
	// keep is how long after last the entry is forgotten.
	keep time.Duration
}

// throttleEntries holds entries in the order they were last touched. Every
// entry in one set is kept equally long, so the one to forget first -- lapsed,
// or the least recently touched when the set is full -- is always at the
// front, and making room costs nothing more than taking it.
type throttleEntries struct {
	byKey map[string]*list.Element
	order *list.List // of *throttleEntry, least recently touched first
	max   int
}

func newThrottleEntries() *throttleEntries {
	return &throttleEntries{byKey: map[string]*list.Element{}, order: list.New(), max: MaxThrottleEntries}
}

func (s *throttleEntries) get(key string) *throttleEntry {
	if el, ok := s.byKey[key]; ok {
		return el.Value.(*throttleEntry)
	}
	return nil
}

// touch returns key's entry, moved to the back, adding an empty one if there
// is none. Full: the least recently touched is dropped. That forgets one count
// early, which is the price of a bound; it takes more distinct names than one
// source is allowed to try to force it.
func (s *throttleEntries) touch(key string, keep time.Duration) *throttleEntry {
	if el, ok := s.byKey[key]; ok {
		s.order.MoveToBack(el)
		return el.Value.(*throttleEntry)
	}
	for len(s.byKey) >= s.max {
		s.remove(s.order.Front().Value.(*throttleEntry).key)
	}
	e := &throttleEntry{key: key, keep: keep}
	s.byKey[key] = s.order.PushBack(e)
	return e
}

func (s *throttleEntries) remove(key string) {
	if el, ok := s.byKey[key]; ok {
		s.order.Remove(el)
		delete(s.byKey, key)
	}
}

// forgetLapsed drops entries from the front while they have lapsed. Each entry
// is touched at most as often as it is reserved, so this is amortised constant
// time.
func (s *throttleEntries) forgetLapsed(now time.Time) {
	for el := s.order.Front(); el != nil; el = s.order.Front() {
		e := el.Value.(*throttleEntry)
		if now.Sub(e.last) <= e.keep {
			return
		}
		s.remove(e.key)
	}
}

// MemoryThrottle is the in-memory LoginThrottle: the failure counts, and
// apart from them -- they are kept for a month, not an hour -- the familiar
// marks.
type MemoryThrottle struct {
	mu       sync.Mutex
	counts   *throttleEntries
	familiar *throttleEntries
}

// NewMemoryThrottle returns an empty throttle bounded at MaxThrottleEntries.
func NewMemoryThrottle() *MemoryThrottle {
	return &MemoryThrottle{counts: newThrottleEntries(), familiar: newThrottleEntries()}
}

var _ LoginThrottle = (*MemoryThrottle)(nil)

func (m *MemoryThrottle) Reserve(_ context.Context, account, source string, now time.Time) (time.Duration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts.forgetLapsed(now)
	m.familiar.forgetLapsed(now)
	mark := m.familiar.get(ThrottleFamiliarKey(account, source))
	familiar := mark != nil && now.Sub(mark.last) <= mark.keep
	counts := ThrottleCounts(account, source)
	var wait time.Duration
	for _, c := range counts {
		if c.SkippedWhenFamiliar && familiar {
			continue
		}
		if e := m.counts.get(c.Key); e != nil {
			if w := c.Policy.WaitAt(e.failures, e.last, now); w > wait {
				wait = w
			}
		}
	}
	if wait > 0 {
		return wait, nil
	}
	for _, c := range counts {
		e := m.counts.touch(c.Key, c.Policy.Forget)
		if now.Sub(e.last) > c.Policy.Forget {
			e.failures = 0
		}
		e.failures++
		e.last = now
	}
	return 0, nil
}

func (m *MemoryThrottle) Succeed(_ context.Context, account, source string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range ThrottleCounts(account, source) {
		e := m.counts.get(c.Key)
		if e == nil {
			continue
		}
		if e.failures--; c.ClearedOnSuccess || e.failures <= 0 {
			m.counts.remove(c.Key)
		}
	}
	m.familiar.touch(ThrottleFamiliarKey(account, source), FamiliarFor).last = now
	return nil
}

// Len is how many entries are held, counts and familiar marks together.
func (m *MemoryThrottle) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.counts.byKey) + len(m.familiar.byKey)
}

// setMax lowers the bound, for tests that need to fill the throttle.
func (m *MemoryThrottle) setMax(n int) {
	m.counts.max = n
	m.familiar.max = n
}
