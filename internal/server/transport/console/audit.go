package console

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
)

const (
	headerNextCursor = "X-Qalum-Next-Cursor"
	headerTruncated  = "X-Qalum-Truncated"
	maxExportPage    = 500
)

type auditEventView struct {
	Seq          int64           `json:"seq"`
	ID           string          `json:"id"`
	OccurredAt   string          `json:"occurred_at"`
	EventType    string          `json:"event_type"`
	PrincipalID  string          `json:"principal_id,omitempty"`
	CredentialID string          `json:"credential_id,omitempty"`
	Detail       json.RawMessage `json:"detail"`
	PrevHash     string          `json:"prev_hash,omitempty"`
	Hash         string          `json:"hash,omitempty"`
}

func (h *Handler) parseAuditFilter(w http.ResponseWriter, r *http.Request) (accesscontracts.AuditQueryFilter, bool) {
	q := r.URL.Query()
	f := accesscontracts.AuditQueryFilter{
		PrincipalID: q.Get("principal"),
	}
	for _, t := range q["type"] {
		if t = strings.TrimSpace(t); t != "" {
			f.EventTypes = append(f.EventTypes, t)
		}
	}
	for _, spec := range []struct {
		name string
		dst  **time.Time
	}{{"since", &f.From}, {"until", &f.To}} {
		raw := q.Get(spec.name)
		if raw == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			badParam(w, r, spec.name, "not an RFC3339 timestamp")
			return f, false
		}
		utc := t.UTC()
		*spec.dst = &utc
	}
	if f.From != nil && f.To != nil && f.To.Before(*f.From) {
		badParam(w, r, "until", "is before since")
		return f, false
	}
	return f, true
}

func (h *Handler) handleAuditEvents(w http.ResponseWriter, r *http.Request, actor *Actor) {
	req, ok := listParams(w, r, "since", "until", "principal", "type")
	if !ok {
		return
	}
	filter, ok := h.parseAuditFilter(w, r)
	if !ok {
		return
	}
	filter.Cursor = req.cursor
	filter.Limit = req.limit
	filter.Ascending = false

	page, err := h.Access.QueryAudit(r.Context(), actor.Account.ID, filter)
	if err != nil {
		if errors.Is(err, accesscontracts.ErrForbidden) {
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "this endpoint requires the audit:read permission")
			return
		}
		if strings.Contains(strings.ToLower(err.Error()), "cursor") {
			badCursor(w, r)
			return
		}
		h.internal(w, r, "list audit events", err)
		return
	}

	events := make([]auditEventView, 0, len(page.Events))
	ids := map[string]bool{}
	for _, ev := range page.Events {
		rawDetail, _ := json.Marshal(ev.Detail)
		if len(rawDetail) == 0 || string(rawDetail) == "null" {
			rawDetail = []byte("{}")
		}
		events = append(events, auditEventView{
			Seq:          ev.Seq,
			ID:           ev.ID,
			OccurredAt:   ev.OccurredAt.UTC().Format(time.RFC3339Nano),
			EventType:    ev.EventType,
			PrincipalID:  ev.PrincipalID,
			CredentialID: ev.CredentialID,
			Detail:       rawDetail,
		})
		if ev.PrincipalID != "" {
			ids[ev.PrincipalID] = true
		}
		if aid, ok := ev.Detail["actor_id"].(string); ok && aid != "" {
			ids[aid] = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events":      events,
		"names":       h.namesOf(r.Context(), ids),
		"next_cursor": page.NextCursor,
	})
}

func (h *Handler) handleAuditExport(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if !onlyKnownParams(w, r, "since", "until", "principal", "type", "cursor", "limit") {
		return
	}
	filter, ok := h.parseAuditFilter(w, r)
	if !ok {
		return
	}
	limit, ok := pageLimit(w, r)
	if !ok {
		return
	}
	if limit == 0 || limit > maxExportPage {
		limit = maxExportPage
	}
	filter.Cursor = r.URL.Query().Get("cursor")
	filter.Limit = limit
	filter.Ascending = true

	page, err := h.Access.ExportAudit(r.Context(), actor.Account.ID, filter)
	if err != nil {
		if errors.Is(err, accesscontracts.ErrForbidden) {
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "this endpoint requires the audit:export permission")
			return
		}
		if strings.Contains(strings.ToLower(err.Error()), "cursor") {
			badCursor(w, r)
			return
		}
		h.internal(w, r, "export audit", err)
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	if page.NextCursor != "" {
		w.Header().Set(headerNextCursor, page.NextCursor)
		w.Header().Set(headerTruncated, "true")
	}
	w.WriteHeader(http.StatusOK)
	for _, ev := range page.Events {
		rawDetail, _ := json.Marshal(ev.Detail)
		if len(rawDetail) == 0 || string(rawDetail) == "null" {
			rawDetail = []byte("{}")
		}
		line, err := json.Marshal(auditEventView{
			Seq:          ev.Seq,
			ID:           ev.ID,
			OccurredAt:   ev.OccurredAt.UTC().Format(time.RFC3339Nano),
			EventType:    ev.EventType,
			PrincipalID:  ev.PrincipalID,
			CredentialID: ev.CredentialID,
			Detail:       rawDetail,
			PrevHash:     ev.PrevHash,
			Hash:         ev.Hash,
		})
		if err != nil {
			return
		}
		_, _ = w.Write(line)
		_, _ = w.Write([]byte("\n"))
	}
}

func (h *Handler) handleAuditVerify(w http.ResponseWriter, r *http.Request, actor *Actor) {
	rep, err := h.Access.VerifyAuditChain(r.Context(), actor.Account.ID)
	if err != nil {
		if errors.Is(err, accesscontracts.ErrForbidden) {
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "this endpoint requires the audit:read permission")
			return
		}
		h.internal(w, r, "verify audit chain", err)
		return
	}
	body := map[string]any{
		"intact": rep.Valid,
	}
	if !rep.Valid {
		if rep.FirstBrokenID != "" {
			body["first_broken_id"] = rep.FirstBrokenID
		}
		if rep.BrokenAtSeq > 0 {
			body["broken_at_seq"] = rep.BrokenAtSeq
		}
		if rep.Reason != "" {
			body["reason"] = rep.Reason
		}
	} else if rep.FirstBrokenID != "" {
		body["first_broken_id"] = rep.FirstBrokenID
	}
	if rep.StartsAtSeq > 0 {
		body["starts_at_seq"] = rep.StartsAtSeq
	}
	if rep.ArchivedThroughSeq > 0 {
		body["archived_through_seq"] = rep.ArchivedThroughSeq
	}
	if rep.Archives != nil {
		body["archives"] = rep.Archives
	}
	_ = h.Access.RecordAudit(r.Context(), actor.Account.ID, "", "audit_read", map[string]any{
		"actor_id":  actor.Account.ID,
		"operation": "verify_chain",
		"intact":    rep.Valid,
	})
	writeJSON(w, http.StatusOK, body)
}

type archiveRequest struct {
	Before string `json:"before"`
	DryRun bool   `json:"dry_run"`
}

func (h *Handler) handleAuditArchive(w http.ResponseWriter, r *http.Request, actor *Actor) {
	var req archiveRequest
	if !decodeBody(w, r, &req) {
		return
	}
	now := h.now()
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
		cutoff = t.UTC()
	case h.auditRetention(r.Context()) > 0:
		cutoff = now.Add(-h.auditRetention(r.Context()))
	default:
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"before: required, because audit.retention is 0 and gives no cutoff")
		return
	}
	if !req.DryRun && strings.TrimSpace(h.AuditArchiveDir) == "" {
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"audit.archive.dir is not set on the server; there is nowhere to archive to, and nothing was changed")
		return
	}
	res, err := h.Access.ArchiveAuditBefore(r.Context(), actor.Account.ID, cutoff, req.DryRun)
	if err != nil {
		if errors.Is(err, accesscontracts.ErrForbidden) {
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "this endpoint requires the audit:export permission")
			return
		}
		if errors.Is(err, accesscontracts.ErrConflict) {
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
			return
		}
		h.logger().ErrorContext(r.Context(), "audit archive failed; nothing was deleted", "error", err)
		srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal,
			"the archive failed and nothing was deleted")
		return
	}
	if req.DryRun {
		_ = h.Access.RecordAudit(r.Context(), actor.Account.ID, "", "audit_read", map[string]any{
			"actor_id":  actor.Account.ID,
			"operation": "archive_dry_run",
			"before":    cutoff.Format(time.RFC3339Nano),
			"count":     res.ArchivedCount,
		})
	}
	deleted := res.ArchivedCount
	if res.DryRun {
		deleted = 0
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dry_run":        res.DryRun,
		"count":          res.ArchivedCount,
		"deleted":        deleted,
		"archive_id":     res.ArchiveID,
		"first_seq":      res.FirstSeq,
		"last_seq":       res.LastSeq,
		"archive_sha256": res.ArchiveSHA256,
		"cutoff":         res.Cutoff.UTC().Format(time.RFC3339Nano),
	})
}
