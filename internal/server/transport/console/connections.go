package console

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	exposurecontracts "github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
	telemetrycontracts "github.com/developers-homelab/qalum/internal/server/modules/telemetry/contracts"
)

type connectionView struct {
	SessionID            string `json:"session_id"`
	PrincipalID          string `json:"principal_id"`
	PrincipalName        string `json:"principal_name,omitempty"`
	CredentialID         string `json:"credential_id"`
	CredentialLabel      string `json:"credential_label,omitempty"`
	Prefix               string `json:"prefix"`
	PublicHost           string `json:"public_host,omitempty"`
	ClientAddress        string `json:"client_address,omitempty"`
	ClientAddressTrusted bool   `json:"client_address_trusted"`
	StartedAt            string `json:"started_at"`
	ElapsedSeconds       int64  `json:"elapsed_seconds"`
	BytesIn              int64  `json:"bytes_in"`
	BytesOut             int64  `json:"bytes_out"`
	Requests             int64  `json:"requests"`
}

type sessionView struct {
	ID                   string `json:"id"`
	PrincipalID          string `json:"principal_id"`
	PrincipalName        string `json:"principal_name,omitempty"`
	CredentialID         string `json:"credential_id,omitempty"`
	RequestedPrefix      string `json:"requested_prefix,omitempty"`
	AllocatedPrefix      string `json:"allocated_prefix,omitempty"`
	StartedAt            string `json:"started_at"`
	EndedAt              string `json:"ended_at,omitempty"`
	EndReason            string `json:"end_reason,omitempty"`
	ClientAddress        string `json:"client_address,omitempty"`
	ClientAddressTrusted bool   `json:"client_address_trusted"`
	BytesIn              int64  `json:"bytes_in"`
	BytesOut             int64  `json:"bytes_out"`
	Requests             int64  `json:"requests"`
}

func (h *Handler) handleMyConnections(w http.ResponseWriter, r *http.Request, actor *Actor) {
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	var all []exposurecontracts.LiveTunnel
	if h.Live != nil {
		all = h.Live.ByPrincipal(actor.Account.ID)
	}
	h.writeConnections(w, r, actor, all, req, false)
}

func (h *Handler) handleAdminConnections(w http.ResponseWriter, r *http.Request, actor *Actor) {
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	var all []exposurecontracts.LiveTunnel
	if h.Live != nil {
		all = h.Live.List()
	}
	h.writeConnections(w, r, actor, all, req, true)
}

func (h *Handler) writeConnections(w http.ResponseWriter, r *http.Request, actor *Actor, all []exposurecontracts.LiveTunnel, req pageRequest, admin bool) {
	page, next, err := pageOf(all, func(c exposurecontracts.LiveTunnel) sortKey {
		return sortKey{at: stampKey(c.StartedAt), id: c.SessionID}
	}, true, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	if admin {
		h.auditForeignReadOf(r.Context(), actor, page, "connections")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node":                  h.NodeID,
		"connections":           h.connectionViews(r.Context(), page, admin),
		"total":                 len(all),
		"next_cursor":           next,
		"poll_interval_seconds": h.pollSeconds(r.Context()),
	})
}

func (h *Handler) connectionViews(ctx context.Context, conns []exposurecontracts.LiveTunnel, withNames bool) []connectionView {
	names := map[string]string{}
	if withNames && h.Access != nil {
		ids := map[string]bool{}
		for _, c := range conns {
			ids[c.PrincipalID] = true
		}
		names = h.namesOf(ctx, ids)
	}
	now := h.now()
	out := make([]connectionView, 0, len(conns))
	for _, c := range conns {
		elapsed := int64(now.Sub(c.StartedAt).Seconds())
		if elapsed < 0 {
			elapsed = 0
		}
		out = append(out, connectionView{
			SessionID:            c.SessionID,
			PrincipalID:          c.PrincipalID,
			PrincipalName:        names[c.PrincipalID],
			CredentialID:         c.CredentialID,
			CredentialLabel:      c.CredentialLabel,
			Prefix:               c.Prefix,
			PublicHost:           c.PublicHost,
			ClientAddress:        c.ClientAddress,
			ClientAddressTrusted: c.ClientAddressTrusted,
			StartedAt:            c.StartedAt.UTC().Format(time.RFC3339),
			ElapsedSeconds:       elapsed,
			BytesIn:              c.BytesIn,
			BytesOut:             c.BytesOut,
			Requests:             c.Requests,
		})
	}
	return out
}

func (h *Handler) handleCloseMyConnection(w http.ResponseWriter, r *http.Request, actor *Actor) {
	h.closeConnection(w, r, actor, actor.Account.ID)
}

func (h *Handler) handleCloseAnyConnection(w http.ResponseWriter, r *http.Request, actor *Actor) {
	h.closeConnection(w, r, actor, "")
}

func (h *Handler) closeConnection(w http.ResponseWriter, r *http.Request, actor *Actor, requireOwner string) {
	sessionID := r.PathValue("session_id")
	if sessionID == "" {
		badParam(w, r, "session_id", "missing")
		return
	}
	if h.Exposure == nil || h.Live == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	live, ok := h.Live.Get(sessionID)
	if !ok || (requireOwner != "" && live.PrincipalID != requireOwner) {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"no live connection with that session id on this node")
		return
	}
	closed, err := h.Exposure.ForceDisconnect(r.Context(), actor.Account.ID, sessionID)
	if err != nil {
		if errors.Is(err, exposurecontracts.ErrTunnelNotFound) {
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
				"no live connection with that session id on this node")
			return
		}
		if errors.Is(err, exposurecontracts.ErrForbidden) {
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, err.Error())
			return
		}
		h.internal(w, r, "close connection", err)
		return
	}
	reason := closed.CloseReason
	if reason == "" {
		reason = "closed_by_admin"
		if closed.PrincipalID == actor.Account.ID {
			reason = "closed_by_owner"
		}
	}
	if h.Access != nil {
		_ = h.Access.RecordAudit(r.Context(), closed.PrincipalID, closed.CredentialID, "connection_closed", map[string]any{
			"actor_id":      actor.Account.ID,
			"session_id":    sessionID,
			"credential_id": closed.CredentialID,
			"prefix":        closed.Prefix,
			"by_owner":      reason == "closed_by_owner",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"closed":          sessionID,
		"reason":          reason,
		"prefix_released": closed.PrefixReleased,
	})
}

func (h *Handler) handleAdminSessions(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Telemetry == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	if !onlyKnownParams(w, r, "principal", "since", "until", "open", "cursor", "limit") {
		return
	}
	q := r.URL.Query()
	if subject := q.Get("principal"); subject != "" {
		h.auditForeignRead(r.Context(), actor, subject, "sessions")
	} else {
		h.auditForeignRead(r.Context(), actor, "*", "sessions")
	}
	filter := telemetrycontracts.SessionFilter{
		PrincipalID: q.Get("principal"),
		Cursor:      q.Get("cursor"),
	}
	for _, spec := range []struct {
		name string
		dst  *time.Time
	}{{"since", &filter.Since}, {"until", &filter.Until}} {
		v := q.Get(spec.name)
		if v == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			badParam(w, r, spec.name, "expected an RFC3339 timestamp")
			return
		}
		*spec.dst = t.UTC()
	}
	if !filter.Since.IsZero() && !filter.Until.IsZero() && filter.Until.Before(filter.Since) {
		badParam(w, r, "until", "must not be before since")
		return
	}
	if v := q.Get("open"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			badParam(w, r, "open", "expected true or false")
			return
		}
		filter.OpenOnly = b
	}
	limit, ok := pageLimit(w, r)
	if !ok {
		return
	}
	filter.Limit = limit

	page, err := h.Telemetry.ListSessions(r.Context(), filter)
	if err != nil {
		if errors.Is(err, telemetrycontracts.ErrInvalidCursor) {
			badCursor(w, r)
			return
		}
		h.internal(w, r, "list sessions", err)
		return
	}
	liveByID := map[string]exposurecontracts.LiveTunnel{}
	if h.Live != nil {
		for _, c := range h.Live.List() {
			liveByID[c.SessionID] = c
		}
	}
	out := make([]sessionView, 0, len(page.Sessions))
	for _, s := range page.Sessions {
		v := sessionView{
			ID:                   s.ID,
			PrincipalID:          s.PrincipalID,
			PrincipalName:        s.PrincipalLabelSnapshot,
			CredentialID:         s.CredentialID,
			RequestedPrefix:      s.RequestedPrefix,
			AllocatedPrefix:      s.AllocatedPrefix,
			StartedAt:            s.StartedAt.UTC().Format(time.RFC3339),
			EndReason:            s.EndReason,
			ClientAddress:        s.ClientAddress,
			ClientAddressTrusted: s.ClientAddressTrusted,
			BytesIn:              s.BytesIn,
			BytesOut:             s.BytesOut,
			Requests:             s.RequestCount,
		}
		if s.EndedAt != nil {
			v.EndedAt = s.EndedAt.UTC().Format(time.RFC3339)
		} else if c, ok := liveByID[s.ID]; ok {
			v.BytesIn += c.BytesIn
			v.BytesOut += c.BytesOut
			v.Requests += c.Requests
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessions":    out,
		"next_cursor": page.NextCursor,
	})
}
