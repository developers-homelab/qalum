package console

import (
	"sync"
	"time"
)

// foreignreads.go implements the deduplication CN-083 requires around
// "an administrator read somebody else's detail".
//
// The requirement is that the read is audited. The deduplication is part of
// the requirement rather than an optimisation: the console polls its live view
// on an interval (CN-075), so an administrator who leaves a detail screen open
// would otherwise write one audit row every few seconds, and the events that
// matter -- the first time somebody looked, and each fresh visit -- would be
// buried under thousands that say the same thing.

// foreignReadWindow is how long one recorded read covers. Five minutes is
// longer than any polling interval the console offers and short enough that
// coming back to a screen after a break is a new event.
const foreignReadWindow = 5 * time.Minute

// foreignReadLog remembers what has already been recorded.
type foreignReadLog struct {
	mu     sync.Mutex
	window time.Duration
	seen   map[foreignReadKey]time.Time
}

type foreignReadKey struct {
	actor   string
	subject string
	detail  string
}

func newForeignReadLog(window time.Duration) *foreignReadLog {
	if window <= 0 {
		window = foreignReadWindow
	}
	return &foreignReadLog{window: window, seen: map[foreignReadKey]time.Time{}}
}

// shouldRecord reports whether this read is outside the window of one already
// recorded, and marks it if so.
func (l *foreignReadLog) shouldRecord(actor, subject, detail string, now time.Time) bool {
	key := foreignReadKey{actor: actor, subject: subject, detail: detail}

	l.mu.Lock()
	defer l.mu.Unlock()

	if last, ok := l.seen[key]; ok && now.Sub(last) < l.window {
		return false
	}
	l.seen[key] = now

	// Drop what has fallen out of the window. Doing it here rather than on a
	// timer keeps the map bounded by the number of pairs actually in use,
	// with no goroutine to shut down.
	for k, t := range l.seen {
		if now.Sub(t) >= l.window {
			delete(l.seen, k)
		}
	}
	return true
}
