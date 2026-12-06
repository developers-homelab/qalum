package inspect

import (
	"errors"
	"io"
	"sync"
	"time"
)

// Limits bound what one tunnel's store keeps (CD-102).
type Limits struct {
	// MaxEntries is how many exchanges are kept; the oldest goes first.
	MaxEntries int
	// MaxBytes is how many payload bytes are kept across all of them.
	// Whichever limit is reached first decides.
	MaxBytes int64
	// BodyLimit is how much of one body, in one direction, is kept. The rest
	// is counted and marked as cut off.
	BodyLimit int64
}

// DefaultLimits is what a connection gets when it does not say (CD-102).
var DefaultLimits = Limits{MaxEntries: 100, MaxBytes: 32 << 20, BodyLimit: 1 << 20}

// normalized fills in what l leaves at zero.
func (l Limits) normalized() Limits {
	if l.MaxEntries <= 0 {
		l.MaxEntries = DefaultLimits.MaxEntries
	}
	if l.MaxBytes <= 0 {
		l.MaxBytes = DefaultLimits.MaxBytes
	}
	if l.BodyLimit <= 0 {
		l.BodyLimit = DefaultLimits.BodyLimit
	}
	if l.BodyLimit > l.MaxBytes {
		l.BodyLimit = l.MaxBytes
	}
	return l
}

// recordOverhead is what an exchange costs beyond its payloads, roughly: the
// headers and the bookkeeping. It keeps a flood of empty requests from being
// free under MaxBytes.
const recordOverhead = 512

// EventKind is what happened to a store.
type EventKind string

const (
	// EventBegin is a new exchange.
	EventBegin EventKind = "begin"
	// EventEnd is an exchange that finished.
	EventEnd EventKind = "end"
	// EventClear is the store emptied.
	EventClear EventKind = "clear"
)

// Event is one change a follower is told about.
type Event struct {
	Kind    EventKind `json:"kind"`
	Summary *Summary  `json:"summary,omitempty"`
}

// Store keeps one tunnel's recent exchanges in memory. It outlives the tunnel
// that filled it, so a request is still there to look at after the tunnel it
// came through was closed (CD-103).
type Store struct {
	mu      sync.Mutex
	enabled bool
	limits  Limits
	next    int64
	entries []*record // oldest first
	bytes   int64
	subs    map[chan Event]struct{}
}

type record struct {
	ex      Exchange
	size    int64
	evicted bool
}

// NewStore returns an empty store.
func NewStore(l Limits) *Store {
	return &Store{limits: l.normalized(), subs: map[chan Event]struct{}{}}
}

// SetEnabled turns recording on or off. Off keeps what was recorded.
func (s *Store) SetEnabled(on bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.enabled = on
	s.mu.Unlock()
}

// Enabled reports whether new exchanges are recorded.
func (s *Store) Enabled() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

// SetLimits changes the bounds, dropping the oldest exchanges at once if the
// new ones are tighter.
func (s *Store) SetLimits(l Limits) {
	s.mu.Lock()
	s.limits = l.normalized()
	s.evictLocked()
	s.mu.Unlock()
}

// Limits reports the bounds in force.
func (s *Store) Limits() Limits {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.limits
}

// Stats is how full a store is.
type Stats struct {
	Enabled bool   `json:"enabled"`
	Entries int    `json:"entries"`
	Bytes   int64  `json:"bytes"`
	Limits  Limits `json:"limits"`
}

// Stats reports how full the store is.
func (s *Store) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Stats{Enabled: s.enabled, Entries: len(s.entries), Bytes: s.bytes, Limits: s.limits}
}

// Clear forgets every exchange. Numbering carries on, so an id the user saw
// before the clear never comes to mean another request.
func (s *Store) Clear() {
	s.mu.Lock()
	for _, r := range s.entries {
		r.evicted = true
	}
	s.entries, s.bytes = nil, 0
	s.mu.Unlock()
	s.publish(Event{Kind: EventClear})
}

// List returns every kept exchange in full, oldest first.
func (s *Store) List() []Exchange {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Exchange, 0, len(s.entries))
	for _, r := range s.entries {
		out = append(out, s.snapshotLocked(r))
	}
	return out
}

// Summaries returns what a listing shows, oldest first.
func (s *Store) Summaries() []Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Summary, 0, len(s.entries))
	for _, r := range s.entries {
		ex := s.snapshotLocked(r)
		out = append(out, ex.Summary())
	}
	return out
}

// ErrNotFound is an id the store does not hold: never recorded, or since
// dropped to make room.
var ErrNotFound = errors.New("inspect: no such exchange")

// Get returns one exchange in full.
func (s *Store) Get(id int64) (Exchange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.entries {
		if r.ex.ID == id {
			return s.snapshotLocked(r), nil
		}
	}
	return Exchange{}, ErrNotFound
}

// Subscribe registers a follower. The returned function unregisters it. A
// follower that cannot keep up misses events rather than holding up the
// forward path.
func (s *Store) Subscribe() (<-chan Event, func()) {
	c := make(chan Event, 256)
	s.mu.Lock()
	s.subs[c] = struct{}{}
	s.mu.Unlock()
	return c, func() {
		s.mu.Lock()
		delete(s.subs, c)
		s.mu.Unlock()
	}
}

// snapshotLocked copies r for a reader. Byte slices are shared: what is
// within their length is never written again, only appended past.
func (s *Store) snapshotLocked(r *record) Exchange {
	ex := r.ex
	if !ex.Outcome.Done() {
		ex.DurationMs = time.Since(ex.Start).Milliseconds()
	}
	if ex.WebSocket != nil {
		ws := *ex.WebSocket
		ws.Messages = append([]Message(nil), ws.Messages...)
		ex.WebSocket = &ws
	}
	return ex
}

func (s *Store) publish(e Event) {
	s.mu.Lock()
	subs := make([]chan Event, 0, len(s.subs))
	for c := range s.subs {
		subs = append(subs, c)
	}
	s.mu.Unlock()
	for _, c := range subs {
		select {
		case c <- e:
		default:
		}
	}
}

// evictLocked drops the oldest exchanges until both limits hold. The newest
// one always stays, however large: it is the one most likely to be looked at.
func (s *Store) evictLocked() {
	for len(s.entries) > 1 && (len(s.entries) > s.limits.MaxEntries || s.bytes > s.limits.MaxBytes) {
		r := s.entries[0]
		r.evicted = true
		s.bytes -= r.size
		s.entries[0] = nil
		s.entries = s.entries[1:]
	}
}

// grow accounts n more bytes to r.
func (s *Store) growLocked(r *record, n int64) {
	if r.evicted || n == 0 {
		return
	}
	r.size += n
	s.bytes += n
	s.evictLocked()
}

// Request describes an exchange as it starts.
type Request struct {
	Method   string
	Path     string
	Query    string
	Remote   string
	Target   string
	Header   map[string][]string
	ReplayOf int64
}

// Begin records a new exchange and returns the handle the forwarder fills it
// in through. It returns nil when the store is nil or recording is off; every
// Capture method accepts a nil receiver, so the forwarder never has to ask.
func (s *Store) Begin(req Request) *Capture {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if !s.enabled && req.ReplayOf == 0 {
		s.mu.Unlock()
		return nil
	}
	s.next++
	r := &record{ex: Exchange{
		ID: s.next, ReplayOf: req.ReplayOf, Start: time.Now(), Outcome: OutcomeInFlight,
		Method: req.Method, Path: req.Path, Query: req.Query, Remote: req.Remote,
		Target: req.Target, RequestHeader: cloneHeader(req.Header),
	}}
	s.entries = append(s.entries, r)
	s.growLocked(r, recordOverhead)
	sum := s.snapshotLocked(r).Summary()
	limit := s.limits.BodyLimit
	s.mu.Unlock()
	s.publish(Event{Kind: EventBegin, Summary: &sum})
	return &Capture{s: s, r: r, limit: limit}
}

// Capture fills in one exchange as the forwarder learns about it.
type Capture struct {
	s     *Store
	r     *record
	limit int64

	reqErr   error
	finished bool

	// The two directions of an upgraded connection (ws.go).
	wsIn, wsOut *wsParser
}

// ID is the exchange's number, 0 for a nil capture.
func (c *Capture) ID() int64 {
	if c == nil {
		return 0
	}
	return c.r.ex.ID
}

// appendBody adds p to b within the body limit, returning how many bytes
// were kept.
func (c *Capture) appendBody(b *Body, p []byte) int64 {
	b.Size += int64(len(p))
	room := c.limit - int64(len(b.Data))
	if room <= 0 {
		if len(p) > 0 {
			b.Truncated = true
		}
		return 0
	}
	keep := p
	if int64(len(keep)) > room {
		keep = keep[:room]
		b.Truncated = true
	}
	b.Data = append(b.Data, keep...)
	return int64(len(keep))
}

// TeeRequest returns r with every byte read through it also recorded as the
// request body. A nil capture returns r unchanged.
func (c *Capture) TeeRequest(r io.Reader) io.Reader {
	if c == nil || r == nil {
		return r
	}
	return &teeReader{c: c, r: r}
}

type teeReader struct {
	c *Capture
	r io.Reader
}

func (t *teeReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	c := t.c
	if n > 0 {
		c.s.mu.Lock()
		kept := c.appendBody(&c.r.ex.RequestBody, p[:n])
		c.s.growLocked(c.r, kept)
		c.s.mu.Unlock()
	}
	if err != nil && !errors.Is(err, io.EOF) {
		c.s.mu.Lock()
		c.reqErr = err
		c.s.mu.Unlock()
	}
	return n, err
}

// SetRequestBody records a whole request body at once, for a replay.
func (c *Capture) SetRequestBody(p []byte) {
	if c == nil {
		return
	}
	c.s.mu.Lock()
	kept := c.appendBody(&c.r.ex.RequestBody, p)
	c.s.growLocked(c.r, kept)
	c.s.mu.Unlock()
}

// Response records the status and headers the application answered with,
// and those the caller was sent (nil when nothing was rewritten).
func (c *Capture) Response(status int, upstream, sent map[string][]string) {
	if c == nil {
		return
	}
	c.s.mu.Lock()
	c.r.ex.Status = status
	c.r.ex.ResponseHeader = cloneHeader(upstream)
	if sent != nil && !sameHeader(upstream, sent) {
		c.r.ex.SentHeader = cloneHeader(sent)
	}
	c.s.mu.Unlock()
}

// ResponseData records a piece of the response body.
func (c *Capture) ResponseData(p []byte) {
	if c == nil || len(p) == 0 {
		return
	}
	c.s.mu.Lock()
	kept := c.appendBody(&c.r.ex.ResponseBody, p)
	c.s.growLocked(c.r, kept)
	c.s.mu.Unlock()
}

// Finish records how the exchange ended. A request body that broke off turns
// an otherwise clean ending into OutcomeAborted. Only the first call counts.
func (c *Capture) Finish(o Outcome, errText string) {
	if c == nil {
		return
	}
	c.s.mu.Lock()
	if c.finished {
		c.s.mu.Unlock()
		return
	}
	c.finished = true
	if o == OutcomeOK && c.reqErr != nil {
		o, errText = OutcomeAborted, "request body: "+c.reqErr.Error()
	}
	c.r.ex.Outcome = o
	c.r.ex.Error = errText
	c.r.ex.DurationMs = time.Since(c.r.ex.Start).Milliseconds()
	sum := c.r.ex.Summary()
	c.s.mu.Unlock()
	c.s.publish(Event{Kind: EventEnd, Summary: &sum})
}

func cloneHeader(h map[string][]string) map[string][]string {
	if h == nil {
		return nil
	}
	out := make(map[string][]string, len(h))
	for k, vs := range h {
		out[k] = append([]string(nil), vs...)
	}
	return out
}

func sameHeader(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, av := range a {
		bv, ok := b[k]
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if av[i] != bv[i] {
				return false
			}
		}
	}
	return true
}
