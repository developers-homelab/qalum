package console

import (
	"encoding/base64"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"
)

// paging.go is CN-042 for every listing: a bounded page and a stable keyset
// cursor.
//
// Users, pending registrations, session history and the audit trail page in
// the database, because they grow with the deployment. The rest -- one
// account's keys and identities, the roles, the providers, this node's live
// tunnels -- are read whole from a source that is small or already in memory,
// and are paged here, so that every list endpoint answers the same way: at
// most one page, `next_cursor` empty on the last one, and a cursor that keeps
// its place when rows are added or removed between requests.

const (
	// defaultPageSize and maxPageSize are CN-042's bounds, the same the stores
	// apply to the listings they page themselves.
	defaultPageSize = 50
	maxPageSize     = 200
)

// errInvalidCursor is a cursor this server did not issue.
var errInvalidCursor = errors.New("console: invalid cursor")

// pageRequest is where a page starts and how long it is.
type pageRequest struct {
	cursor string
	limit  int
}

// listParams reads cursor and limit, and refuses a parameter the endpoint
// does not have -- a misspelled `limt` silently answering the default page
// fails in the direction that looks like it worked, which onlyKnownParams
// exists to stop.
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

// sortKey orders a listing: by `at`, then by `id`, which is unique, so two
// rows created in the same instant still have a fixed order.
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

// stampKey renders a time so that comparing the strings compares the times:
// fixed width, nanoseconds always written. RFC3339Nano drops trailing zeros,
// so "…:54Z" would sort after "…:54.5Z".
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

// pageOf returns the page of items that follows req.cursor, ordered by keyOf
// (newest first when desc), and the cursor of the page after it -- empty when
// this is the last.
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
		// The first row past the cursor's key. Searching by key rather than
		// by position is what keeps the place when rows come and go.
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

// badCursor answers a cursor this server did not issue.
func badCursor(w http.ResponseWriter, r *http.Request) {
	badParam(w, r, "cursor", "not a cursor this server issued")
}
