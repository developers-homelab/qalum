package application

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
	order := audit.OrderDesc
	if filter.Ascending {
		order = audit.OrderAsc
	}
	attrs := map[string]string{}
	if strings.TrimSpace(filter.PrincipalID) != "" {
		attrs["subject_id"] = strings.TrimSpace(filter.PrincipalID)
	}
	if strings.TrimSpace(filter.CredentialID) != "" {
		attrs["credential_id"] = strings.TrimSpace(filter.CredentialID)
	}
	if len(attrs) == 0 {
		attrs = nil
	}
	page, err := s.stack.Audit.Query(actorCtx, audit.QueryFilter{
		Actions:    filter.EventTypes,
		Attributes: attrs,
		From:       filter.From,
		To:         filter.To,
		Limit:      filter.Limit,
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
