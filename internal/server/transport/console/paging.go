package console

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
)

const (
	defaultPageSize   = 50
	maxPageSize       = 200
	foreignReadWindow = 30 * time.Second
)

var errInvalidCursor = errors.New("console: invalid cursor")

type pageRequest struct {
	cursor string
	limit  int
}

func onlyKnownParams(w http.ResponseWriter, r *http.Request, known ...string) bool {
	allowed := make(map[string]bool, len(known))
	for _, k := range known {
		allowed[k] = true
	}
	for name := range r.URL.Query() {
		if !allowed[name] {
			badParam(w, r, name, fmt.Sprintf("not a parameter of this endpoint (it has %s)", strings.Join(known, ", ")))
			return false
		}
	}
	return true
}

func pageLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return 0, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		badParam(w, r, "limit", "expected a positive integer")
		return 0, false
	}
	return n, true
}

func listParams(w http.ResponseWriter, r *http.Request, known ...string) (pageRequest, bool) {
	if !onlyKnownParams(w, r, append(append([]string{}, known...), "cursor", "limit")...) {
		return pageRequest{}, false
	}
	limit, ok := pageLimit(w, r)
	if !ok {
		return pageRequest{}, false
	}
	if limit == 0 {
		limit = defaultPageSize
	}
	if limit > maxPageSize {
		limit = maxPageSize
	}
	return pageRequest{cursor: r.URL.Query().Get("cursor"), limit: limit}, true
}

func badParam(w http.ResponseWriter, r *http.Request, name, why string) {
	srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "query parameter "+name+": "+why)
}

func badCursor(w http.ResponseWriter, r *http.Request) {
	badParam(w, r, "cursor", "not a cursor this server issued")
}

type sortKey struct {
	at string
	id string
}

func (k sortKey) less(o sortKey) bool {
	if k.at != o.at {
		return k.at < o.at
	}
	return k.id < o.id
}

func stampKey(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

func encodePageCursor(k sortKey) string {
	return base64.RawURLEncoding.EncodeToString([]byte(k.at + "\x00" + k.id))
}

func decodePageCursor(cursor string) (sortKey, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return sortKey{}, errInvalidCursor
	}
	at, id, ok := strings.Cut(string(raw), "\x00")
	if !ok || id == "" {
		return sortKey{}, errInvalidCursor
	}
	return sortKey{at: at, id: id}, nil
}

func pageOf[T any](items []T, keyOf func(T) sortKey, desc bool, req pageRequest) ([]T, string, error) {
	sorted := make([]T, len(items))
	copy(sorted, items)
	sort.SliceStable(sorted, func(i, j int) bool {
		if desc {
			return keyOf(sorted[j]).less(keyOf(sorted[i]))
		}
		return keyOf(sorted[i]).less(keyOf(sorted[j]))
	})
	start := 0
	if req.cursor != "" {
		after, err := decodePageCursor(req.cursor)
		if err != nil {
			return nil, "", err
		}
		start = sort.Search(len(sorted), func(i int) bool {
			k := keyOf(sorted[i])
			if desc {
				return k.less(after)
			}
			return after.less(k)
		})
	}
	end := start + req.limit
	if end >= len(sorted) {
		return sorted[start:], "", nil
	}
	return sorted[start:end], encodePageCursor(keyOf(sorted[end-1])), nil
}

type foreignReadKey struct {
	actor   string
	subject string
	what    string
}

type foreignReadLog struct {
	window time.Duration
	mu     sync.Mutex
	seen   map[foreignReadKey]time.Time
}

func newForeignReadLog(window time.Duration) *foreignReadLog {
	return &foreignReadLog{window: window, seen: map[foreignReadKey]time.Time{}}
}

func (l *foreignReadLog) shouldRecord(actor, subject, what string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := foreignReadKey{actor: actor, subject: subject, what: what}
	if prev, ok := l.seen[k]; ok && now.Sub(prev) < l.window {
		return false
	}
	if len(l.seen) > 4096 {
		for ek, t := range l.seen {
			if now.Sub(t) >= l.window {
				delete(l.seen, ek)
			}
		}
	}
	l.seen[k] = now
	return true
}
