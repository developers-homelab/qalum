package application

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	secid "github.com/pangolin-framework/pangolin/security/identity"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
)

// RecordAudit writes a hash-chained audit record inside a ReadWrite UOW.
func (s *Service) RecordAudit(ctx context.Context, subjectID, credentialID, eventType string, detail map[string]any) error {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		return s.recordAuditInUOW(work, subjectID, credentialID, eventType, detail)
	})
}

func (s *Service) recordAuditInUOW(work context.Context, subjectID, credentialID, eventType string, detail map[string]any) error {
	resource := "qalum"
	if subjectID != "" {
		resource = "principal:" + subjectID
	} else if credentialID != "" {
		resource = "credential:" + credentialID
	}
	rec := audit.Record{
		Action:   eventType,
		Resource: resource,
		Result:   "ok",
		Trace:    "qalum",
	}
	if subjectID != "" {
		rec.Extra.Set("subject_id", subjectID)
	}
	if credentialID != "" {
		rec.Extra.Set("credential_id", credentialID)
	}
	for k, v := range detail {
		if k == "" || v == nil {
			continue
		}
		rec.Extra.Set(k, v)
	}
	_, err := s.stack.Audit.Record(work, rec)
	return err
}

// QueryAudit executes a cursor-paginated audit query (requires audit:read).
// panGOlin's audit.Manager handles deduplicated self-auditing automatically.
func (s *Service) QueryAudit(ctx context.Context, actorID string, filter contracts.AuditQueryFilter) (contracts.AuditQueryPage, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermAuditRead)
	if err != nil {
		return contracts.AuditQueryPage{}, err
	}
	return s.queryAuditWithCtx(actorCtx, filter)
}

// ExportAudit executes a cursor-paginated audit export query (requires audit:export).
func (s *Service) ExportAudit(ctx context.Context, actorID string, filter contracts.AuditQueryFilter) (contracts.AuditQueryPage, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermAuditExport)
	if err != nil {
		return contracts.AuditQueryPage{}, err
	}
	return s.queryAuditWithCtx(actorCtx, filter)
}

func expandAuditEventTypes(types []string) []string {
	if len(types) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(types)+1)
	out := make([]string, 0, len(types)+1)
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, t := range types {
		t = strings.TrimSpace(t)
		add(t)
		if t == "audit_read" {
			add("audit.records.read")
		}
	}
	return out
}

func (s *Service) queryAuditWithCtx(actorCtx context.Context, filter contracts.AuditQueryFilter) (contracts.AuditQueryPage, error) {
	order := audit.OrderDesc
	if filter.Ascending {
		order = audit.OrderAsc
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	actions := expandAuditEventTypes(filter.EventTypes)
	principal := strings.TrimSpace(filter.PrincipalID)
	credID := strings.TrimSpace(filter.CredentialID)

	if principal == "" {
		var attrs map[string]string
		if credID != "" {
			attrs = map[string]string{"credential_id": credID}
		}
		page, err := s.stack.Audit.Query(actorCtx, audit.QueryFilter{
			Actions:    actions,
			Attributes: attrs,
			From:       filter.From,
			To:         filter.To,
			Limit:      limit,
			Cursor:     filter.Cursor,
			Order:      order,
		})
		if err != nil {
			return contracts.AuditQueryPage{}, err
		}
		events := make([]contracts.AuditEventView, 0, len(page.Records))
		for _, r := range page.Records {
			events = append(events, projectAuditRecord(r))
		}
		return contracts.AuditQueryPage{
			Events:     events,
			NextCursor: page.NextCursor,
			Total:      page.Total,
		}, nil
	}

	// Match both Qalum subject_id attribute records and panGOlin principal_id
	// records (such as self-audited audit.records.read) whose projected
	// PrincipalID equals principal.
	attrsA := map[string]string{"subject_id": principal}
	if credID != "" {
		attrsA["credential_id"] = credID
	}
	pageA, err := s.stack.Audit.Query(actorCtx, audit.QueryFilter{
		Actions:    actions,
		Attributes: attrsA,
		From:       filter.From,
		To:         filter.To,
		Limit:      limit,
		Cursor:     filter.Cursor,
		Order:      order,
	})
	if err != nil {
		return contracts.AuditQueryPage{}, err
	}

	var attrsB map[string]string
	if credID != "" {
		attrsB = map[string]string{"credential_id": credID}
	}
	bFetchLimit := limit
	if bFetchLimit < 100 {
		bFetchLimit = 100
	}
	if bFetchLimit > 500 {
		bFetchLimit = 500
	}
	var bEvents []contracts.AuditEventView
	bCursor := filter.Cursor
	bHasMore := false
	for {
		pageB, err := s.stack.Audit.Query(actorCtx, audit.QueryFilter{
			PrincipalID: principal,
			Actions:     actions,
			Attributes:  attrsB,
			From:        filter.From,
			To:          filter.To,
			Limit:       bFetchLimit,
			Cursor:      bCursor,
			Order:       order,
		})
		if err != nil {
			return contracts.AuditQueryPage{}, err
		}
		for _, r := range pageB.Records {
			ev := projectAuditRecord(r)
			if ev.PrincipalID == principal {
				bEvents = append(bEvents, ev)
			}
		}
		if len(bEvents) > limit {
			bHasMore = true
			break
		}
		if pageB.NextCursor == "" || pageB.NextCursor == bCursor {
			break
		}
		bCursor = pageB.NextCursor
	}

	seenSeq := make(map[int64]bool, len(pageA.Records)+len(bEvents))
	seenID := make(map[string]bool, len(pageA.Records)+len(bEvents))
	merged := make([]contracts.AuditEventView, 0, len(pageA.Records)+len(bEvents))
	addEvent := func(ev contracts.AuditEventView) {
		if ev.Seq > 0 {
			if seenSeq[ev.Seq] {
				return
			}
			seenSeq[ev.Seq] = true
		} else if ev.ID != "" {
			if seenID[ev.ID] {
				return
			}
			seenID[ev.ID] = true
		}
		merged = append(merged, ev)
	}
	for _, r := range pageA.Records {
		addEvent(projectAuditRecord(r))
	}
	for _, ev := range bEvents {
		addEvent(ev)
	}

	sort.Slice(merged, func(i, j int) bool {
		if filter.Ascending {
			if merged[i].Seq != merged[j].Seq {
				return merged[i].Seq < merged[j].Seq
			}
			return merged[i].ID < merged[j].ID
		}
		if merged[i].Seq != merged[j].Seq {
			return merged[i].Seq > merged[j].Seq
		}
		return merged[i].ID > merged[j].ID
	})

	hasMore := pageA.NextCursor != "" || bHasMore
	if len(merged) > limit {
		merged = merged[:limit]
		hasMore = true
	}
	nextCursor := ""
	if hasMore && len(merged) > 0 && merged[len(merged)-1].Seq > 0 {
		nextCursor = strconv.FormatInt(merged[len(merged)-1].Seq, 10)
	}
	return contracts.AuditQueryPage{
		Events:     merged,
		NextCursor: nextCursor,
	}, nil
}

// VerifyAuditChain checks the integrity of the live SHA-256 hash chain
// and—when audit.archive.dir is configured—every archived JSONL bundle and
// its seam into the live chain (requires audit:read).
func (s *Service) VerifyAuditChain(ctx context.Context, actorID string) (contracts.AuditVerifyReport, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermAuditRead)
	if err != nil {
		return contracts.AuditVerifyReport{}, err
	}
	rep, err := s.stack.Audit.VerifyChain(actorCtx, foundation.HostTenantID)
	// ErrTampered is a data finding, not a transport error (ID-061).
	if err != nil && rep.Valid {
		return contracts.AuditVerifyReport{}, err
	}
	out := contracts.AuditVerifyReport{
		Valid:              rep.Valid,
		VerifiedCount:      rep.VerifiedCount,
		StartsAtSeq:        rep.FirstSeq,
		LastSeq:            rep.LastSeq,
		ArchivedThroughSeq: rep.ArchivedThroughSeq,
		ArchivedArchiveID:  rep.ArchivedArchiveID,
		BrokenAtSeq:        rep.BrokenAtSeq,
		Reason:             rep.Reason,
	}
	if !rep.Valid && rep.BrokenAtSeq > 0 {
		cursor := ""
		if rep.BrokenAtSeq > 1 {
			cursor = strconv.FormatInt(rep.BrokenAtSeq-1, 10)
		}
		if page, qerr := s.stack.Audit.Query(actorCtx, audit.QueryFilter{
			Order:  audit.OrderAsc,
			Limit:  1,
			Cursor: cursor,
		}); qerr == nil && len(page.Records) > 0 && page.Records[0].Seq == rep.BrokenAtSeq && page.Records[0].ID != "" {
			out.FirstBrokenID = page.Records[0].ID
		} else {
			out.FirstBrokenID = fmt.Sprintf("seq:%d", rep.BrokenAtSeq)
		}
	}
	if dir := strings.TrimSpace(s.stack.Config.Audit.Archive.Dir); dir != "" {
		archRep, aerr := s.stack.Audit.VerifyArchiveChain(actorCtx, foundation.HostTenantID, &dirArchiveSink{dir: dir}, nil)
		if aerr != nil && archRep.Valid {
			return contracts.AuditVerifyReport{}, aerr
		}
		out.Archives = &contracts.AuditArchiveVerifyReport{
			Intact:          archRep.Valid,
			Files:           int(archRep.ArchiveCount),
			FirstSeq:        archRep.FirstSeq,
			LastSeq:         archRep.LastSeq,
			VerifiedCount:   archRep.VerifiedCount,
			FirstBrokenFile: archRep.BrokenArchiveID,
			Reason:          archRep.Reason,
		}
		out.Valid = out.Valid && archRep.Valid
	}
	return out, nil
}

// ArchiveAuditBefore runs either a dry-run count preview (PreviewArchiveBefore)
// or a verify-before-delete retention archive (ArchiveBefore) into audit.archive.dir.
func (s *Service) ArchiveAuditBefore(ctx context.Context, actorID string, cutoff time.Time, dryRun bool) (contracts.AuditArchiveResult, error) {
	var actorCtx context.Context
	var err error
	if actorID == foundation.SystemPrincipalID {
		actorCtx, err = s.bindSystem(ctx)
	} else {
		actorCtx, err = s.requirePerm(ctx, actorID, foundation.PermAuditExport)
	}
	if err != nil {
		return contracts.AuditArchiveResult{}, err
	}
	if dryRun {
		count, err := s.stack.Audit.PreviewArchiveBefore(actorCtx, foundation.HostTenantID, cutoff)
		if err != nil {
			return contracts.AuditArchiveResult{}, err
		}
		return contracts.AuditArchiveResult{
			DryRun:        true,
			ArchivedCount: count,
			Cutoff:        cutoff.UTC(),
		}, nil
	}
	dir := strings.TrimSpace(s.stack.Config.Audit.Archive.Dir)
	if dir == "" {
		return contracts.AuditArchiveResult{}, fmt.Errorf("%w: audit.archive.dir is not set on the server", contracts.ErrConflict)
	}
	sink := &dirArchiveSink{dir: dir}
	res, err := s.stack.Audit.ArchiveBefore(actorCtx, foundation.HostTenantID, cutoff, sink)
	if err != nil {
		return contracts.AuditArchiveResult{}, err
	}
	return contracts.AuditArchiveResult{
		DryRun:        false,
		ArchiveID:     res.ArchiveID,
		ArchivedCount: res.ArchivedCount,
		FirstSeq:      res.FirstSeq,
		LastSeq:       res.LastSeq,
		ArchiveSHA256: res.ArchiveSHA256,
		Cutoff:        res.Cutoff,
	}, nil
}

// ApplyStartupAuditRetention applies AUD-013 / ID-064 at server startup using
// the system principal when audit.retention > 0 and audit.archive.dir is set.
func (s *Service) ApplyStartupAuditRetention(ctx context.Context) (contracts.AuditArchiveResult, error) {
	retention := s.settings.Duration(ctx, "audit.retention")
	if retention <= 0 {
		return contracts.AuditArchiveResult{}, nil
	}
	dir := strings.TrimSpace(s.stack.Config.Audit.Archive.Dir)
	if dir == "" {
		return contracts.AuditArchiveResult{}, nil
	}
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.AuditArchiveResult{}, err
	}
	cutoff := s.stack.Clock().UTC().Add(-retention)
	res, err := s.stack.Audit.ArchiveBefore(sysCtx, foundation.HostTenantID, cutoff, &dirArchiveSink{dir: dir})
	if err != nil {
		return contracts.AuditArchiveResult{}, err
	}
	return contracts.AuditArchiveResult{
		ArchiveID:     res.ArchiveID,
		ArchivedCount: res.ArchivedCount,
		FirstSeq:      res.FirstSeq,
		LastSeq:       res.LastSeq,
		ArchiveSHA256: res.ArchiveSHA256,
		Cutoff:        res.Cutoff,
	}, nil
}

func projectAuditRecord(r audit.StoredRecord) contracts.AuditEventView {
	detail := map[string]any{}
	var subjectID, credentialID string
	for _, k := range r.Extra.Keys() {
		v, ok := r.Extra.Get(k)
		if !ok {
			continue
		}
		switch k {
		case "subject_id":
			if s, ok := v.(string); ok {
				subjectID = s
			}
		case "credential_id":
			if s, ok := v.(string); ok {
				credentialID = s
			}
		default:
			detail[k] = v
		}
	}
	if r.IsBoundary && strings.TrimSpace(r.BoundaryMeta) != "" {
		var bm map[string]any
		if err := json.Unmarshal([]byte(r.BoundaryMeta), &bm); err == nil {
			for k, v := range bm {
				if k != "" && v != nil {
					detail[k] = v
				}
			}
		}
	}
	if subjectID == "" && r.PrincipalKind == secid.PrincipalUser {
		subjectID = r.PrincipalID
	}
	eventType := r.Action
	if eventType == "audit.records.read" {
		eventType = "audit_read"
	}
	return contracts.AuditEventView{
		Seq:          r.Seq,
		ID:           r.ID,
		OccurredAt:   r.At,
		PrincipalID:  subjectID,
		CredentialID: credentialID,
		EventType:    eventType,
		Detail:       detail,
		PrevHash:     r.PrevHash,
		Hash:         r.EntryHash,
	}
}

type dirArchiveSink struct {
	dir string
}

func (d *dirArchiveSink) pathFor(archiveID string) (string, error) {
	clean := filepath.Base(strings.TrimSpace(archiveID))
	if clean == "" || clean == "." || clean == ".." {
		return "", fmt.Errorf("invalid archive id %q", archiveID)
	}
	return filepath.Join(d.dir, clean+".jsonl"), nil
}

func (d *dirArchiveSink) Write(_ context.Context, archiveID string, data []byte) error {
	if err := os.MkdirAll(d.dir, 0o750); err != nil {
		return err
	}
	p, err := d.pathFor(archiveID)
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o600)
}

func (d *dirArchiveSink) Read(_ context.Context, archiveID string) ([]byte, error) {
	p, err := d.pathFor(archiveID)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}
