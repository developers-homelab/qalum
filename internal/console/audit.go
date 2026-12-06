package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/audit"
	"github.com/developers-homelab/qalum/internal/identity"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
)

// audit.go exposes §13 to administrators: the JSON Lines export (AUD-014,
// ID-063), the trail as the console's audit page reads it (CN-084, CN-085),
// and the hash-chain verification (AUD-011, ID-061).
//
// Every read here is itself audited (AUD-015): one audit_read row per
// request, naming who read and with which filter.

// AuditAccess is the console's view of the audit service.
type AuditAccess interface {
	Read(ctx context.Context, q audit.Query) (*audit.Page, error)
	Verify(ctx context.Context) (*audit.Verification, string, error)
	ApplyRetention(ctx context.Context, opt audit.RetentionOptions) (*audit.RetentionResult, error)
}

// Headers of the export. The body is records and nothing else -- a note mixed
// into it would be parsed as one -- so whether another page follows is said
// beside it. X-Qalum-Truncated is what a client from before the cursor
// knows to look for.
const (
	headerNextCursor = "X-Qalum-Next-Cursor"
	headerTruncated  = "X-Qalum-Truncated"
)

// maxEventsPage is the audit page's CN-042 bound; the export's page is
// audit.MaxPageSize.
const maxEventsPage = maxPageSize

func (h *Handler) handleAuditExport(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Audit == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	if !onlyKnownParams(w, r, "since", "until", "principal", "type", "cursor", "limit") {
		return
	}
	filter, ok := h.exportFilter(w, r)
	if !ok {
		return
	}
	limit, ok := pageLimit(w, r)
	if !ok {
		return
	}
	if limit == 0 {
		limit = audit.MaxPageSize
	}
	cursor := r.URL.Query().Get("cursor")
	page, err := h.Audit.Read(r.Context(), audit.Query{Filter: filter, Cursor: cursor, Limit: limit})
	if err != nil {
		if errors.Is(err, audit.ErrInvalidCursor) {
			badCursor(w, r)
			return
		}
		h.internal(w, r, "export audit", err)
		return
	}
	h.auditRead(r.Context(), actor, "export", filter, cursor != "")

	// JSON Lines, which is what AUD-014 names: one record per line, so a
	// consumer can stream it rather than hold the whole export in memory.
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	if page.NextCursor != "" {
		w.Header().Set(headerNextCursor, page.NextCursor)
		w.Header().Set(headerTruncated, "true")
	}
	w.WriteHeader(http.StatusOK)
	for _, rec := range page.Records {
		line, err := json.Marshal(rec)
		if err != nil {
			h.logger().Error("audit export: record not encoded", "id", rec.ID, "error", err)
			return
		}
		_, _ = w.Write(line)
		_, _ = w.Write([]byte("\n"))
	}
}

// auditEventView is one row of the audit page (CN-085). detail is the stored
// JSON object itself, so the page can show its fields rather than a string.
type auditEventView struct {
	Seq          int64           `json:"seq"`
	ID           string          `json:"id"`
	OccurredAt   string          `json:"occurred_at"`
	EventType    string          `json:"event_type"`
	PrincipalID  string          `json:"principal_id,omitempty"`
	CredentialID string          `json:"credential_id,omitempty"`
	Detail       json.RawMessage `json:"detail"`
}

// handleAuditEvents is the trail as the console's audit page reads it:
// newest first, one page at a time, the export's filters (CN-085).
func (h *Handler) handleAuditEvents(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Audit == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	req, ok := listParams(w, r, "since", "until", "principal", "type")
	if !ok {
		return
	}
	filter, ok := h.exportFilter(w, r)
	if !ok {
		return
	}
	limit := req.limit
	if limit > maxEventsPage {
		limit = maxEventsPage
	}
	page, err := h.Audit.Read(r.Context(), audit.Query{Filter: filter, NewestFirst: true, Cursor: req.cursor, Limit: limit})
	if err != nil {
		if errors.Is(err, audit.ErrInvalidCursor) {
			badCursor(w, r)
			return
		}
		h.internal(w, r, "list audit events", err)
		return
	}
	h.auditRead(r.Context(), actor, "list", filter, req.cursor != "")

	events := make([]auditEventView, 0, len(page.Records))
	ids := map[string]bool{}
	for _, rec := range page.Records {
		detail := json.RawMessage(rec.Detail)
		if !json.Valid(detail) {
			// A detail that is not JSON is shown as the string it is, not
			// dropped: the page is where somebody goes to see what was stored.
			detail, _ = json.Marshal(rec.Detail)
		}
		events = append(events, auditEventView{
			Seq: rec.Seq, ID: rec.ID, OccurredAt: rec.OccurredAt.UTC().Format(time.RFC3339Nano),
			EventType: rec.EventType, PrincipalID: rec.PrincipalID, CredentialID: rec.CredentialID,
			Detail: detail,
		})
		ids[rec.PrincipalID] = true
		var d struct {
			ActorID string `json:"actor_id"`
		}
		if json.Unmarshal(detail, &d) == nil {
			ids[d.ActorID] = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"events": events,
		// Display names of the accounts the page mentions, as subjects or as
		// actors, so the page reads as people rather than ids. An account
		// deleted since (AUD-012) has no entry and is shown by its id.
		"names":       h.namesOf(r.Context(), ids),
		"next_cursor": page.NextCursor,
	})
}

// namesOf resolves display names for a set of principal ids, once each.
func (h *Handler) namesOf(ctx context.Context, ids map[string]bool) map[string]string {
	names := map[string]string{}
	if h.Sessions == nil {
		return names
	}
	for id := range ids {
		if id == "" || id == "*" {
			continue
		}
		if p, err := h.Sessions.principals.PrincipalByID(ctx, id); err == nil {
			names[id] = displayName(p)
		}
	}
	return names
}

// auditRead records a read of the trail (AUD-015, ID-062): who, which
// operation, with which filter, and whether it continued an earlier page.
func (h *Handler) auditRead(ctx context.Context, actor *Actor, operation string, f audit.ExportFilter, continued bool) {
	detail := map[string]interface{}{"operation": operation, "continued": continued}
	if !f.StartTime.IsZero() {
		detail["since"] = f.StartTime.UTC().Format(time.RFC3339Nano)
	}
	if !f.EndTime.IsZero() {
		detail["until"] = f.EndTime.UTC().Format(time.RFC3339Nano)
	}
	if f.PrincipalID != "" {
		detail["principal"] = f.PrincipalID
	}
	if len(f.EventTypes) > 0 {
		detail["event_type"] = strings.Join(f.EventTypes, ",")
	}
	h.auditAction(ctx, actor, actor.Principal, string(audit.EventAuditRead), detail)
}

func (h *Handler) exportFilter(w http.ResponseWriter, r *http.Request) (audit.ExportFilter, bool) {
	q := r.URL.Query()
	f := audit.ExportFilter{PrincipalID: q.Get("principal")}
	// type may repeat: a record of any of them matches (type=role_granted&type=role_revoked).
	for _, t := range q["type"] {
		if t = strings.TrimSpace(t); t != "" {
			f.EventTypes = append(f.EventTypes, t)
		}
	}
	for name, dst := range map[string]*time.Time{"since": &f.StartTime, "until": &f.EndTime} {
		raw := q.Get(name)
		if raw == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			badParam(w, r, name, "not an RFC3339 timestamp")
			return f, false
		}
		*dst = t
	}
	if !f.StartTime.IsZero() && !f.EndTime.IsZero() && f.EndTime.Before(f.StartTime) {
		badParam(w, r, "until", "is before since")
		return f, false
	}
	return f, true
}

func (h *Handler) handleAuditVerify(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Audit == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	v, broken, err := h.Audit.Verify(r.Context())
	// A chain that does not verify comes back as an error wrapping
	// ErrChainBroken. It used to fall through to the 500 below, so the one
	// finding this endpoint exists to make was reported as "internal error",
	// with the broken record named only in the server log.
	if err != nil && !errors.Is(err, audit.ErrChainBroken) {
		h.internal(w, r, "verify audit chain", err)
		return
	}
	intact := broken == ""
	body := map[string]interface{}{}
	if broken != "" {
		body["first_broken_id"] = broken
	}
	if v.StartsAtSeq > 0 {
		body["starts_at_seq"] = v.StartsAtSeq
	}
	if v.ArchivedThroughSeq > 0 {
		body["archived_through_seq"] = v.ArchivedThroughSeq
	}
	// ID-066: with an archive directory, the archives are checked too --
	// each file against its manifest and its own chain, each file's join to
	// the one before -- so the check spans the boundary rather than stopping
	// at it.
	if h.AuditArchiveDir != "" {
		check, err := audit.VerifyArchives(h.AuditArchiveDir)
		if err != nil {
			h.internal(w, r, "verify audit archives", err)
			return
		}
		// The archives must also end where the trail begins: the file the
		// trail's boundary record names, with the hash its first record
		// continues. A missing or swapped last archive is otherwise invisible.
		if check.Intact && !check.JoinsTrail(v) {
			check.Intact = false
			check.FirstBrokenFile = v.ArchivedFile
			check.Reason = "the trail does not continue the last archive"
		}
		body["archives"] = check
		intact = intact && check.Intact
	}
	body["intact"] = intact
	// The check is recorded like any other audit read (AUD-015). Somebody
	// verifying the chain is itself something the trail should show.
	h.auditAction(r.Context(), actor, actor.Principal, string(audit.EventAuditRead), map[string]interface{}{
		"operation": "verify_chain",
		"intact":    intact,
	})

	// 200 either way. A broken chain is a true answer to the question that was
	// asked, not a failure of the request -- answering 500 would make "the
	// trail was tampered with" indistinguishable from "the server is unwell".
	writeJSON(w, http.StatusOK, body)
}

type archiveRequest struct {
	// Before archives the records that occurred before it; empty takes the
	// retention window's cutoff.
	Before string `json:"before"`
	DryRun bool   `json:"dry_run"`
}

// handleAuditArchive archives the records before a date on demand (ID-067):
// the retention job's archive, written, read back and checked, then moved out
// of the trail, with the boundary recorded in the chain. A dry run says what
// it would do. Without an archive directory it refuses rather than deleting
// what it cannot keep.
func (h *Handler) handleAuditArchive(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Audit == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	var req archiveRequest
	if !decodeBody(w, r, &req) {
		return
	}
	now := time.Now()
	var cutoff time.Time
	switch {
	case req.Before != "":
		t, err := time.Parse(time.RFC3339, req.Before)
		if err != nil {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "before: not an RFC3339 timestamp")
			return
		}
		if t.After(now) {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "before: is in the future")
			return
		}
		cutoff = t
	case h.auditRetention() > 0:
		cutoff = now.Add(-h.auditRetention())
	default:
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"before: required, because audit.retention is 0 and gives no cutoff")
		return
	}
	if !req.DryRun && h.AuditArchiveDir == "" {
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"audit.archive.dir is not set on the server; there is nowhere to archive to, and nothing was changed")
		return
	}
	res, err := h.Audit.ApplyRetention(r.Context(), audit.RetentionOptions{
		Cutoff: cutoff, ArchiveDir: h.AuditArchiveDir, DryRun: req.DryRun,
		Trigger: "console", ActorID: actor.Principal.ID,
	})
	if err != nil {
		h.logger().Error("audit archive failed; nothing was deleted", "error", err)
		srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal,
			"the archive failed and nothing was deleted: "+err.Error())
		return
	}
	if req.DryRun {
		// A dry run reads the trail (AUD-015); a real run is recorded by the
		// boundary record it appends, which names the actor.
		h.auditAction(r.Context(), actor, actor.Principal, string(audit.EventAuditRead), map[string]interface{}{
			"operation": "archive_dry_run", "before": cutoff.UTC().Format(time.RFC3339Nano), "count": res.Count,
		})
	}
	writeJSON(w, http.StatusOK, res)
}

// auditPermissions names what the two endpoints need, so a reader of the route
// table and a reader of this file agree.
var _ = []identity.Permission{identity.PermAuditRead, identity.PermAuditExport}
