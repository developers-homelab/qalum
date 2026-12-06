package audit

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/auditevent"
)

// retention.go is AUD-013's retention job with ID-064..ID-067.
//
// Records past the window are a prefix of the chain. Before they are deleted
// they are written to the archive directory, read back and compared with the
// database row by row; only then are they deleted, in the same transaction
// that appends a record of the deletion to the chain. A failure anywhere
// before the commit deletes nothing.
//
// The appended record is what lets verify tell the sanctioned boundary from a
// removed record: the first surviving record's prev_hash names a row that no
// longer exists, and the boundary record, itself covered by the chain, says
// which row that was and what its hash was.

// The two boundary events: records deleted after archiving, and records
// deleted with no archive directory configured.
const (
	EventAuditArchived = "audit_archived"
	EventAuditPurged   = "audit_purged"
)

// ErrArchive wraps every failure to write or check an archive. Nothing has
// been deleted when it is returned.
var ErrArchive = errors.New("audit: archive failed")

// RetentionOptions is one application of the retention window.
type RetentionOptions struct {
	// Cutoff: records that occurred before it are past the window.
	Cutoff time.Time
	// ArchiveDir is where the records go first; empty deletes them unarchived.
	ArchiveDir string
	// DryRun reports what would happen and changes nothing.
	DryRun bool
	// Trigger says what ran it, for the boundary record: "startup" for the
	// job at server start, "console" for an administrator's request.
	Trigger string
	// ActorID is the administrator who asked, recorded on the boundary
	// record (ID-058); empty for the startup job.
	ActorID string
}

// RetentionResult is what one application did, or would do when DryRun.
type RetentionResult struct {
	Cutoff time.Time `json:"cutoff"`
	DryRun bool      `json:"dry_run"`
	// Count records are past the window: seqs FirstSeq..LastSeq.
	Count    int   `json:"count"`
	FirstSeq int64 `json:"first_seq,omitempty"`
	LastSeq  int64 `json:"last_seq,omitempty"`
	// HeadPrevHash is the prev_hash of the first of them, TailHash the hash of
	// the last: the two ends that tie an archive to what came before and after.
	HeadPrevHash string `json:"head_prev_hash,omitempty"`
	TailHash     string `json:"tail_hash,omitempty"`
	// File is the archive written, empty when none was.
	File string `json:"file,omitempty"`
	// Deleted is how many records were deleted: Count, or 0.
	Deleted int `json:"deleted"`
}

// Manifest sits beside each archive file and describes it.
type Manifest struct {
	File         string    `json:"file"`
	SHA256       string    `json:"sha256"`
	Count        int       `json:"count"`
	FirstSeq     int64     `json:"first_seq"`
	LastSeq      int64     `json:"last_seq"`
	HeadPrevHash string    `json:"head_prev_hash"`
	TailHash     string    `json:"tail_hash"`
	Cutoff       time.Time `json:"cutoff"`
	CreatedAt    time.Time `json:"created_at"`
}

// archiveRecord is one line of an archive: an export record whose
// occurred_at is the stored string itself, because the hash covers that
// string and a reformatted time would not verify.
type archiveRecord struct {
	Seq          int64  `json:"seq"`
	ID           string `json:"id"`
	OccurredAt   string `json:"occurred_at"`
	PrincipalID  string `json:"principal_id,omitempty"`
	CredentialID string `json:"credential_id,omitempty"`
	EventType    string `json:"event_type"`
	Detail       string `json:"detail"`
	PrevHash     string `json:"prev_hash,omitempty"`
	Hash         string `json:"hash"`
}

func toArchiveRecord(e *ent.AuditEvent) archiveRecord {
	return archiveRecord{
		Seq: e.Seq, ID: e.ID, OccurredAt: e.OccurredAt,
		PrincipalID: deref(e.PrincipalID), CredentialID: deref(e.CredentialID),
		EventType: e.EventType, Detail: e.Detail, PrevHash: deref(e.PrevHash), Hash: e.Hash,
	}
}

// boundaryDetail is the detail of an audit_archived or audit_purged record.
type boundaryDetail struct {
	ThroughSeq   int64  `json:"through_seq"`
	FirstSeq     int64  `json:"first_seq"`
	Count        int    `json:"count"`
	HeadPrevHash string `json:"head_prev_hash"`
	TailHash     string `json:"tail_hash"`
	Cutoff       string `json:"cutoff"`
	File         string `json:"file,omitempty"`
	Trigger      string `json:"trigger,omitempty"`
	ActorID      string `json:"actor_id,omitempty"`
}

// retentionBatch is how many rows the job reads at a time.
const retentionBatch = 1000

// eachInRange calls fn for every row with first <= seq <= last, in seq order.
func (s *Service) eachInRange(ctx context.Context, first, last int64, fn func(*ent.AuditEvent) error) error {
	after := first - 1
	for {
		rows, err := s.c.AuditEvent.Query().
			Where(auditevent.SeqGT(after), auditevent.SeqLTE(last)).
			Order(ent.Asc(auditevent.FieldSeq)).Limit(retentionBatch).All(ctx)
		if err != nil {
			return err
		}
		for _, e := range rows {
			if err := fn(e); err != nil {
				return err
			}
			after = e.Seq
		}
		if len(rows) < retentionBatch {
			return nil
		}
	}
}

// expiredPrefix finds the records past the window: the longest run from the
// start of the chain whose every record occurred before cutoff. A record
// after it that is also old waits for a later run, so what is removed is
// always a prefix and the chain stays one piece.
func (s *Service) expiredPrefix(ctx context.Context, cutoff time.Time) (*RetentionResult, error) {
	res := &RetentionResult{Cutoff: cutoff}
	after := int64(-1)
	for {
		rows, err := s.c.AuditEvent.Query().
			Where(auditevent.SeqGT(after)).
			Order(ent.Asc(auditevent.FieldSeq)).Limit(retentionBatch).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("audit: retention scan: %w", err)
		}
		for _, e := range rows {
			t, err := time.Parse(time.RFC3339Nano, e.OccurredAt)
			if err != nil {
				return nil, fmt.Errorf("audit: record %s has an unreadable time %q: %w", e.ID, e.OccurredAt, err)
			}
			if !t.Before(cutoff) {
				return res, nil
			}
			if res.Count == 0 {
				res.FirstSeq, res.HeadPrevHash = e.Seq, deref(e.PrevHash)
			}
			res.Count++
			res.LastSeq, res.TailHash = e.Seq, e.Hash
			after = e.Seq
		}
		if len(rows) < retentionBatch {
			return res, nil
		}
	}
}

// ApplyRetention archives (when opt.ArchiveDir is set) and deletes the records
// past opt.Cutoff (AUD-013, ID-064). With DryRun it only reports.
func (s *Service) ApplyRetention(ctx context.Context, opt RetentionOptions) (*RetentionResult, error) {
	if s.c == nil {
		return nil, fmt.Errorf("audit: database not configured")
	}
	// Serialised with this process's appends: the boundary record takes the
	// head like any other record.
	s.appendMu.Lock()
	defer s.appendMu.Unlock()

	res, err := s.expiredPrefix(ctx, opt.Cutoff)
	if err != nil {
		return nil, err
	}
	res.DryRun = opt.DryRun
	if res.Count == 0 || opt.DryRun {
		return res, nil
	}
	if opt.ArchiveDir != "" {
		file, err := s.writeArchive(ctx, opt.ArchiveDir, res)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrArchive, err)
		}
		res.File = file
	}
	if err := s.deleteAndRecord(ctx, res, opt); err != nil {
		return nil, err
	}
	res.Deleted = res.Count
	return res, nil
}

// archiveName is the file for a range: fixed width, so a listing sorts in
// chain order.
func archiveName(first, last int64) string {
	return fmt.Sprintf("audit-%012d-%012d.jsonl", first, last)
}

func manifestName(file string) string { return strings.TrimSuffix(file, ".jsonl") + ".manifest.json" }

// writeArchive writes res's records to dir, reads the file back against the
// database, and writes the manifest. It returns the file's base name.
func (s *Service) writeArchive(ctx context.Context, dir string, res *RetentionResult) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := archiveName(res.FirstSeq, res.LastSeq)
	final := filepath.Join(dir, name)

	tmp, err := os.CreateTemp(dir, name+".tmp-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	sum := sha256.New()
	w := bufio.NewWriter(io.MultiWriter(tmp, sum))
	count := 0
	err = s.eachInRange(ctx, res.FirstSeq, res.LastSeq, func(e *ent.AuditEvent) error {
		line, err := json.Marshal(toArchiveRecord(e))
		if err != nil {
			return err
		}
		count++
		if _, err := w.Write(append(line, '\n')); err != nil {
			return err
		}
		return nil
	})
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	if count != res.Count {
		return "", fmt.Errorf("wrote %d records, expected %d", count, res.Count)
	}
	digest := hex.EncodeToString(sum.Sum(nil))

	// A file already there is the same range written by an earlier run that
	// stopped before deleting. It is kept only if it is the same bytes.
	if existing, err := fileSHA256(final); err == nil {
		if existing != digest {
			return "", fmt.Errorf("%s already exists with different content; it is left as it is", final)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	} else if err := os.Rename(tmp.Name(), final); err != nil {
		return "", err
	}

	// Read back what is on disk and compare it with the database, row by row.
	if err := s.checkArchiveAgainstDB(ctx, final, res); err != nil {
		return "", fmt.Errorf("%s does not match the database: %v", final, err)
	}

	m := Manifest{
		File: name, SHA256: digest, Count: res.Count, FirstSeq: res.FirstSeq, LastSeq: res.LastSeq,
		HeadPrevHash: res.HeadPrevHash, TailHash: res.TailHash, Cutoff: res.Cutoff.UTC(), CreatedAt: time.Now().UTC(),
	}
	if err := writeFileAtomic(filepath.Join(dir, manifestName(name)), m); err != nil {
		return "", err
	}
	return name, nil
}

func (s *Service) checkArchiveAgainstDB(ctx context.Context, path string, res *RetentionResult) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	n := 0
	err = s.eachInRange(ctx, res.FirstSeq, res.LastSeq, func(e *ent.AuditEvent) error {
		if !sc.Scan() {
			return fmt.Errorf("the file ends after %d records", n)
		}
		var rec archiveRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			return fmt.Errorf("line %d: %v", n+1, err)
		}
		if rec != toArchiveRecord(e) {
			return fmt.Errorf("line %d differs from record %s", n+1, e.ID)
		}
		n++
		return nil
	})
	if err != nil {
		return err
	}
	if sc.Scan() {
		return fmt.Errorf("the file has more than the %d records", n)
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if n != res.Count {
		return fmt.Errorf("%d records, expected %d", n, res.Count)
	}
	return nil
}

// deleteAndRecord deletes the range and appends the boundary record in one
// transaction (ID-018: the retention job is the one place a delete may run).
func (s *Service) deleteAndRecord(ctx context.Context, res *RetentionResult, opt RetentionOptions) error {
	tx, err := s.c.Tx(ctx)
	if err != nil {
		return fmt.Errorf("audit: retention: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	n, err := tx.AuditEvent.Delete().
		Where(auditevent.SeqGTE(res.FirstSeq), auditevent.SeqLTE(res.LastSeq)).
		Exec(db.AllowAuditRetention(ctx))
	if err != nil {
		return fmt.Errorf("audit: retention: delete: %w", err)
	}
	if n != res.Count {
		return fmt.Errorf("audit: retention: %d records in the range, expected %d; nothing was deleted", n, res.Count)
	}

	event := EventAuditPurged
	if res.File != "" {
		event = EventAuditArchived
	}
	detail, err := json.Marshal(boundaryDetail{
		ThroughSeq: res.LastSeq, FirstSeq: res.FirstSeq, Count: res.Count,
		HeadPrevHash: res.HeadPrevHash, TailHash: res.TailHash,
		Cutoff: res.Cutoff.UTC().Format(time.RFC3339Nano), File: res.File,
		Trigger: opt.Trigger, ActorID: opt.ActorID,
	})
	if err != nil {
		return err
	}
	// The record goes on the head. When nothing is left, it continues the
	// chain from the last deleted record rather than starting a new one, so
	// the archive and the trail still join.
	prevHash, seq := res.TailHash, res.LastSeq+1
	head, err := tx.AuditEvent.Query().Order(ent.Desc(auditevent.FieldSeq)).First(ctx)
	switch {
	case err == nil:
		prevHash, seq = head.Hash, head.Seq+1
	case !ent.IsNotFound(err):
		return fmt.Errorf("audit: retention: head: %w", err)
	}
	id := newID()
	occurred := time.Now().UTC().Format(time.RFC3339Nano)
	hash := computeHash(id, occurred, "", "", event, string(detail), prevHash)
	if err := tx.AuditEvent.Create().
		SetID(id).SetOccurredAt(occurred).SetPrincipalID("").SetCredentialID("").
		SetEventType(event).SetDetail(string(detail)).
		SetPrevHash(prevHash).SetHash(hash).SetSeq(seq).
		Exec(ctx); err != nil {
		return fmt.Errorf("audit: retention: record the boundary: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("audit: retention: commit: %w", err)
	}
	return nil
}

// boundaryFor returns the boundary record in the chain that says the records
// before firstSeq were removed by retention, ending with prevHash; nil when
// none does.
func (s *Service) boundaryFor(ctx context.Context, firstSeq int64, prevHash string) (*boundaryDetail, error) {
	rows, err := s.c.AuditEvent.Query().
		Where(auditevent.EventTypeIn(EventAuditArchived, EventAuditPurged)).
		Order(ent.Desc(auditevent.FieldSeq)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range rows {
		var d boundaryDetail
		if json.Unmarshal([]byte(e.Detail), &d) != nil {
			continue
		}
		if d.ThroughSeq == firstSeq-1 && d.TailHash == prevHash {
			return &d, nil
		}
	}
	return nil, nil
}

// JoinsTrail reports whether the archives end where the trail begins: when
// the trail's start was archived (v.ArchivedFile), the last archive must be
// that file and end with the hash the trail's first record continues.
func (c *ArchiveCheck) JoinsTrail(v *Verification) bool {
	if v == nil || v.ArchivedFile == "" {
		return true
	}
	return c.LastFile == v.ArchivedFile && c.LastSeq == v.ArchivedThroughSeq && c.TailHash == v.StartsAfterHash
}

// ArchiveCheck is what VerifyArchives found.
type ArchiveCheck struct {
	Files  int  `json:"files"`
	Intact bool `json:"intact"`
	// FirstBrokenFile and Reason say where and why, when not intact.
	FirstBrokenFile string `json:"first_broken_file,omitempty"`
	Reason          string `json:"reason,omitempty"`
	// LastFile, LastSeq and TailHash are where the archives end, which is
	// where the trail should begin.
	LastFile string `json:"last_file,omitempty"`
	LastSeq  int64  `json:"last_seq,omitempty"`
	TailHash string `json:"tail_hash,omitempty"`
}

// VerifyArchives checks every archive in dir (ID-066): each file against its
// manifest, the chain inside each file, and each file's join to the one before.
func VerifyArchives(dir string) (*ArchiveCheck, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "audit-*.manifest.json"))
	if err != nil {
		return nil, err
	}
	var manifests []Manifest
	for _, path := range matches {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var m Manifest
		if err := json.Unmarshal(raw, &m); err != nil {
			return &ArchiveCheck{Files: len(matches), FirstBrokenFile: filepath.Base(path), Reason: "the manifest is not readable JSON"}, nil
		}
		manifests = append(manifests, m)
	}
	sort.Slice(manifests, func(i, j int) bool { return manifests[i].FirstSeq < manifests[j].FirstSeq })
	check := &ArchiveCheck{Files: len(manifests), Intact: true}
	for i, m := range manifests {
		fail := func(reason string) (*ArchiveCheck, error) {
			check.Intact, check.FirstBrokenFile, check.Reason = false, m.File, reason
			return check, nil
		}
		if i > 0 {
			prev := manifests[i-1]
			if m.FirstSeq != prev.LastSeq+1 || m.HeadPrevHash != prev.TailHash {
				return fail(fmt.Sprintf("does not continue %s", prev.File))
			}
		}
		digest, err := fileSHA256(filepath.Join(dir, m.File))
		if err != nil {
			return fail("the file cannot be read: " + err.Error())
		}
		if digest != m.SHA256 {
			return fail("the file's SHA-256 is not the manifest's")
		}
		if reason := verifyArchiveChain(filepath.Join(dir, m.File), m); reason != "" {
			return fail(reason)
		}
		check.LastFile, check.LastSeq, check.TailHash = m.File, m.LastSeq, m.TailHash
	}
	return check, nil
}

func verifyArchiveChain(path string, m Manifest) string {
	f, err := os.Open(path)
	if err != nil {
		return err.Error()
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	expectedPrev, expectedSeq, n := m.HeadPrevHash, m.FirstSeq, 0
	last := ""
	for sc.Scan() {
		var rec archiveRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			return fmt.Sprintf("line %d is not a record", n+1)
		}
		if rec.Seq != expectedSeq {
			return fmt.Sprintf("record %s has seq %d, expected %d", rec.ID, rec.Seq, expectedSeq)
		}
		if rec.PrevHash != expectedPrev {
			return fmt.Sprintf("record %s: prev_hash mismatch", rec.ID)
		}
		if computeHash(rec.ID, rec.OccurredAt, rec.PrincipalID, rec.CredentialID, rec.EventType, rec.Detail, rec.PrevHash) != rec.Hash {
			return fmt.Sprintf("record %s: hash mismatch", rec.ID)
		}
		expectedPrev, expectedSeq, last = rec.Hash, rec.Seq+1, rec.Hash
		n++
	}
	if err := sc.Err(); err != nil {
		return err.Error()
	}
	if n != m.Count || last != m.TailHash {
		return fmt.Sprintf("%d records ending in %q, the manifest says %d ending in %q", n, last, m.Count, m.TailHash)
	}
	return ""
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeFileAtomic(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
