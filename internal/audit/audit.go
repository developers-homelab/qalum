// Package audit implements append-only audit event recording with hash
// chaining (AUD-005..AUD-016). Every authentication success/failure,
// credential lifecycle event, prefix claim/release, principal lifecycle, and
// administrative action is recorded as an immutable, hash-chained row.
//
// AUD-010: append-only — no UPDATE/DELETE outside the retention job.
// AUD-011: each row's hash covers record content + predecessor.
// AUD-012: principal deletion preserves audit records (ID-016 no cascade).
// AUD-016: secrets are never persisted in the audit store.
package audit

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/auditevent"
)

// Event type constants (AUD-005: event categories).
const (
	EventAuthSuccess        = "auth_success"
	EventAuthFailure        = "auth_failure" // AUD-006: failures recorded equally
	EventCredentialIssued   = "credential_issued"
	EventCredentialRevoked  = "credential_revoked"
	EventPrefixClaimed      = "prefix_claimed"
	EventPrefixReleased     = "prefix_released"
	EventDomainVerified     = "domain_verified"
	EventPrincipalCreated   = "principal_created"
	EventPrincipalModified  = "principal_modified"
	EventPrincipalDeleted   = "principal_deleted"
	EventPrincipalSuspended = "principal_suspended"
	EventPrincipalResumed   = "principal_resumed"
	EventAdminAction        = "admin_action" // AUD-006/ID-058: acting principal recorded
	EventAuditRead          = "audit_read"   // AUD-015: audit reads are themselves audited

	// Console session events (CN-020). They are separate from the credential
	// events above because a browser session is not a tunnel credential
	// (CN-002): reading "credential_issued" for a login would misreport what
	// the user actually holds.
	EventConsoleLogin          = "console_login"
	EventConsoleLoginFailure   = "console_login_failure"
	EventConsoleLogout         = "console_logout"
	EventConsoleSessionRevoked = "console_session_revoked"
	// EventConsoleRefreshReuse is a refresh token presented after rotation
	// (CN-014). It is the one console event that may indicate an incident
	// rather than a routine action.
	EventConsoleRefreshReuse = "console_refresh_reuse"
)

// Service records audit events and verifies the hash chain.
type Service struct {
	c *ent.Client

	// appendMu serialises chain appends within this process. The transaction
	// in Record is what makes the append correct; this only keeps concurrent
	// callers from colliding on the write lock and burning the busy timeout.
	appendMu sync.Mutex
}

// New creates an audit Service backed by the given database.
func New(c *ent.Client) *Service {
	return &Service{c: c}
}

// maxAppendAttempts bounds how often Record retries after losing a race for
// the chain head to another process.
const maxAppendAttempts = 8

// Record stores an audit event as an append-only, hash-chained row (AUD-010,
// AUD-011). prev_hash is the previous row's hash; this row's hash covers
// record content + predecessor. AUD-016: secrets MUST NOT be in the detail.
func (s *Service) Record(ctx context.Context, principalID, credentialID, eventType string, detail map[string]interface{}) error {
	if s.c == nil {
		return fmt.Errorf("audit: database not configured")
	}
	detailJSON, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("audit: marshal detail: %w", err)
	}
	// AUD-011: read the current head and append under one transaction.
	//
	// Reading the head and inserting as two separate statements is a race: two
	// events recorded in the same instant -- three tunnels closing together is
	// enough -- both read the same head, and both write it as their prev_hash.
	// The chain forks, and a verifier walking it reports a break that is
	// indistinguishable from tampering.
	//
	// Two things close it. On SQLite the connection is opened with
	// _txlock=immediate, so the write lock is held from BEGIN, before the head
	// is read. On every database seq is UNIQUE: a second writer that read the
	// same head numbers its row the same as the first, and the insert fails
	// instead of forking the chain. The append is then repeated against the new
	// head, which is correct without any lock the database might not offer.
	s.appendMu.Lock()
	defer s.appendMu.Unlock()

	for attempt := 1; ; attempt++ {
		err := s.appendOnce(ctx, principalID, credentialID, eventType, string(detailJSON))
		if err == nil {
			return nil
		}
		if ent.IsConstraintError(err) && attempt < maxAppendAttempts {
			continue
		}
		return err
	}
}

func (s *Service) appendOnce(ctx context.Context, principalID, credentialID, eventType, detail string) error {
	tx, err := s.c.Tx(ctx)
	if err != nil {
		return fmt.Errorf("audit: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	prevHash, seq := "", int64(1)
	head, err := tx.AuditEvent.Query().Order(ent.Desc(auditevent.FieldSeq)).First(ctx)
	switch {
	case err == nil:
		prevHash, seq = head.Hash, head.Seq+1
	case !ent.IsNotFound(err):
		return fmt.Errorf("audit: last hash: %w", err)
	}

	id := newID()
	occurred := time.Now().UTC().Format(time.RFC3339Nano)
	hash := computeHash(id, occurred, principalID, credentialID, eventType, detail, prevHash)

	if err := tx.AuditEvent.Create().
		SetID(id).SetOccurredAt(occurred).
		SetPrincipalID(principalID).SetCredentialID(credentialID).
		SetEventType(eventType).SetDetail(detail).
		SetPrevHash(prevHash).SetHash(hash).SetSeq(seq).
		Exec(ctx); err != nil {
		if ent.IsConstraintError(err) {
			return err
		}
		return fmt.Errorf("audit: insert event: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("audit: commit: %w", err)
	}
	return nil
}

// verifyBatch is how many rows VerifyChain reads at a time.
const verifyBatch = 500

// ErrChainBroken is what VerifyChain wraps when the chain does not verify. It
// is a finding about the data, not a failure to look: a caller tells the two
// apart with errors.Is, and answers a broken chain as an answer rather than as
// a fault (ID-061).
var ErrChainBroken = errors.New("audit: chain broken")

// Verification is what VerifyChain found about the trail's start: StartsAtSeq
// is its first record, and ArchivedThroughSeq the last record retention
// removed before it, when that is what the start is (ID-066).
type Verification struct {
	StartsAtSeq        int64 `json:"starts_at_seq,omitempty"`
	ArchivedThroughSeq int64 `json:"archived_through_seq,omitempty"`
	// StartsAfterHash is the hash the trail's first record continues, and
	// ArchivedFile the archive the boundary record names (empty for a purge):
	// what the last archive must end with for the two to join.
	StartsAfterHash string `json:"-"`
	ArchivedFile    string `json:"-"`
}

// VerifyChain walks the audit_event table and reports the first row whose hash
// does not match the recomputed value (AUD-011, ID-061: admin audit verify).
// Returns nil if the chain is intact. Rows are walked in seq order, the
// insertion order, which stays stable when timestamps collide.
func (s *Service) VerifyChain(ctx context.Context) (firstBrokenID string, err error) {
	_, firstBrokenID, err = s.Verify(ctx)
	return firstBrokenID, err
}

// Verify is VerifyChain with what it found about where the trail starts.
//
// A trail retention has shortened starts with a record whose prev_hash names
// a record that is gone. That is accepted only when a boundary record in the
// chain says exactly that -- these seqs were archived or purged, ending in
// this hash (ID-066). Without one, the missing start is a removed record like
// any other.
func (s *Service) Verify(ctx context.Context) (*Verification, string, error) {
	v := &Verification{}
	if s.c == nil {
		return v, "", fmt.Errorf("audit: database not configured")
	}
	expectedPrev := ""
	after := int64(0)
	first := true
	for {
		batch, err := s.c.AuditEvent.Query().
			Where(auditevent.SeqGT(after)).
			Order(ent.Asc(auditevent.FieldSeq)).
			Limit(verifyBatch).All(ctx)
		if err != nil {
			return v, "", fmt.Errorf("audit: verify query: %w", err)
		}
		if len(batch) == 0 {
			return v, "", nil
		}
		for _, e := range batch {
			if first {
				first = false
				v.StartsAtSeq = e.Seq
				if prev := deref(e.PrevHash); prev != "" {
					boundary, err := s.boundaryFor(ctx, e.Seq, prev)
					if err != nil {
						return v, "", fmt.Errorf("audit: verify boundary: %w", err)
					}
					if boundary != nil {
						expectedPrev, v.ArchivedThroughSeq = prev, e.Seq-1
						v.StartsAfterHash, v.ArchivedFile = prev, boundary.File
					}
				}
			}
			// Verify the chain: prev_hash must match the expected (previous row's hash).
			if deref(e.PrevHash) != expectedPrev {
				return v, e.ID, fmt.Errorf("%w at %s: prev_hash mismatch", ErrChainBroken, e.ID)
			}
			// Verify the hash content.
			recomputed := computeHash(e.ID, e.OccurredAt, deref(e.PrincipalID), deref(e.CredentialID),
				e.EventType, e.Detail, deref(e.PrevHash))
			if recomputed != e.Hash {
				return v, e.ID, fmt.Errorf("%w at %s: hash mismatch", ErrChainBroken, e.ID)
			}
			expectedPrev = e.Hash
			after = e.Seq
		}
	}
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// ExportFilter is used by Export to filter records (AUD-014).
type ExportFilter struct {
	StartTime   time.Time
	EndTime     time.Time
	PrincipalID string
	// EventTypes matches a record of any of these types. Empty means any.
	EventTypes []string
}

// Record is the full audit row for export (AUD-014: JSON Lines export). Seq is
// the row's place in the chain: a gap in it is a removed record, and the
// order a verifier walks.
type Record struct {
	Seq          int64     `json:"seq"`
	ID           string    `json:"id"`
	OccurredAt   time.Time `json:"occurred_at"`
	PrincipalID  string    `json:"principal_id,omitempty"`
	CredentialID string    `json:"credential_id,omitempty"`
	EventType    string    `json:"event_type"`
	Detail       string    `json:"detail"`
	PrevHash     string    `json:"prev_hash,omitempty"`
	Hash         string    `json:"hash"`
}

// Query selects one page of the trail (AUD-014, ID-063). The order is the
// chain's, by seq: oldest first for an export, newest first when NewestFirst
// is set, which is how a person reads it.
type Query struct {
	Filter      ExportFilter
	NewestFirst bool
	// Cursor continues a previous page; it comes from Page.NextCursor.
	Cursor string
	// Limit is the page size. Zero takes DefaultPageSize; more than
	// MaxPageSize is cut to it.
	Limit int
}

// Page is one page of the trail. NextCursor is empty on the last.
type Page struct {
	Records    []Record
	NextCursor string
}

const (
	// DefaultPageSize is a page when the caller does not say.
	DefaultPageSize = 50
	// MaxPageSize bounds one read: the export's page. A caller wanting more
	// follows the cursor rather than asking for the whole table at once.
	MaxPageSize = 10000
)

// ErrInvalidCursor is a cursor this package did not issue.
var ErrInvalidCursor = errors.New("audit: invalid cursor")

// secondPrefix is the part of a stored occurred_at that compares correctly as
// a string. The stored value is RFC3339Nano, which drops trailing zeros, so
// "…:54Z" sorts after "…:54.5Z" although it is earlier: comparing whole
// strings against a bound put every record of the bound's own second on the
// wrong side of it. Up to the second the width is fixed and the order right.
func secondPrefix(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05") }

// Read returns one page of the filtered trail. The database narrows by whole
// seconds, which it can compare correctly; the bounds themselves are applied
// here, to the parsed time, so a record is in or out by its actual instant.
// Read records nothing: the caller, who knows who is reading, does that
// (AUD-015).
func (s *Service) Read(ctx context.Context, q Query) (*Page, error) {
	if s.c == nil {
		return nil, fmt.Errorf("audit: database not configured")
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultPageSize
	}
	if limit > MaxPageSize {
		limit = MaxPageSize
	}
	f := q.Filter
	base := s.c.AuditEvent.Query()
	if !f.StartTime.IsZero() {
		base = base.Where(auditevent.OccurredAtGTE(secondPrefix(f.StartTime)))
	}
	if !f.EndTime.IsZero() {
		// Strictly before the second after the bound's: every record of the
		// bound's own second is kept for the exact check below.
		base = base.Where(auditevent.OccurredAtLT(secondPrefix(f.EndTime.Truncate(time.Second).Add(time.Second))))
	}
	if f.PrincipalID != "" {
		base = base.Where(auditevent.PrincipalIDEQ(f.PrincipalID))
	}
	if len(f.EventTypes) > 0 {
		base = base.Where(auditevent.EventTypeIn(f.EventTypes...))
	}
	after := int64(-1)
	if q.Cursor != "" {
		seq, err := decodeSeqCursor(q.Cursor)
		if err != nil {
			return nil, err
		}
		after = seq
	}

	var out []Record
	for len(out) <= limit {
		batch := base.Clone()
		switch {
		case after >= 0 && q.NewestFirst:
			batch = batch.Where(auditevent.SeqLT(after))
		case after >= 0:
			batch = batch.Where(auditevent.SeqGT(after))
		}
		order := ent.Asc(auditevent.FieldSeq)
		if q.NewestFirst {
			order = ent.Desc(auditevent.FieldSeq)
		}
		rows, err := batch.Order(order).Limit(limit + 1).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("audit: read: %w", err)
		}
		for _, e := range rows {
			after = e.Seq
			t, err := time.Parse(time.RFC3339Nano, e.OccurredAt)
			if err != nil {
				return nil, fmt.Errorf("audit: record %s has an unreadable time %q: %w", e.ID, e.OccurredAt, err)
			}
			if (!f.StartTime.IsZero() && t.Before(f.StartTime)) || (!f.EndTime.IsZero() && t.After(f.EndTime)) {
				continue
			}
			out = append(out, Record{
				Seq: e.Seq, ID: e.ID, OccurredAt: t,
				PrincipalID: deref(e.PrincipalID), CredentialID: deref(e.CredentialID),
				EventType: e.EventType, Detail: e.Detail,
				PrevHash: deref(e.PrevHash), Hash: e.Hash,
			})
		}
		if len(rows) <= limit {
			break
		}
	}
	page := &Page{Records: out}
	if len(out) > limit {
		page.Records = out[:limit]
		page.NextCursor = encodeSeqCursor(out[limit-1].Seq)
	}
	return page, nil
}

func encodeSeqCursor(seq int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte("seq:" + strconv.FormatInt(seq, 10)))
}

func decodeSeqCursor(cursor string) (int64, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, ErrInvalidCursor
	}
	n, ok := strings.CutPrefix(string(raw), "seq:")
	if !ok {
		return 0, ErrInvalidCursor
	}
	seq, err := strconv.ParseInt(n, 10, 64)
	if err != nil || seq < 0 {
		return 0, ErrInvalidCursor
	}
	return seq, nil
}

// Export returns the whole filtered trail as JSON Lines (AUD-014), oldest
// first, reading it a page at a time. The read is audited once (AUD-015). It
// is for callers that bound what they ask for themselves; a request from
// outside goes through Read a page at a time.
func (s *Service) Export(ctx context.Context, filter ExportFilter, actorPrincipalID string) ([][]byte, error) {
	if s.c == nil {
		return nil, fmt.Errorf("audit: database not configured")
	}
	// AUD-015: audit reads are themselves audited.
	_ = s.Record(ctx, actorPrincipalID, "", EventAuditRead, map[string]interface{}{
		"filter_start": filter.StartTime.Format(time.RFC3339),
		"filter_end":   filter.EndTime.Format(time.RFC3339),
		"principal":    filter.PrincipalID,
		"event_type":   strings.Join(filter.EventTypes, ","),
	})
	var lines [][]byte
	cursor := ""
	for {
		page, err := s.Read(ctx, Query{Filter: filter, Cursor: cursor, Limit: MaxPageSize})
		if err != nil {
			return nil, err
		}
		for _, rec := range page.Records {
			line, err := json.Marshal(rec)
			if err != nil {
				return nil, err
			}
			lines = append(lines, line)
		}
		if page.NextCursor == "" {
			return lines, nil
		}
		cursor = page.NextCursor
	}
}

// computeHash computes the SHA-256 hash of the record content + predecessor
// (AUD-011: hash over record content and predecessor).
func computeHash(id, occurredAt, principalID, credentialID, eventType, detail, prevHash string) string {
	h := sha256.New()
	// Each field is length-prefixed. Concatenating them directly would let
	// content move across a field boundary without changing the digest --
	// ("p1","c1") and ("p1c1","") hash the same -- so a record's attribution
	// could be rewritten and the chain would still verify. detail is arbitrary
	// JSON, so no separator byte is safe; the length is.
	for _, field := range []string{id, occurredAt, principalID, credentialID, eventType, detail, prevHash} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(field)))
		h.Write(n[:])
		h.Write([]byte(field))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// newID generates a unique audit event id. Uses crypto/rand for uniqueness
// (time.Now().UnixNano() can collide on fast machines).
func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "evt_" + hex.EncodeToString(b)
}
