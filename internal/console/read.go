package console

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/internal/server/routing"
)

// read.go serves the W2 read endpoints: what a user owns, and what an
// administrator can see across the deployment.
//
// Two rules shape every handler here. A /me route takes its subject from the
// session and never from a parameter (CN-022), and an /admin route re-reads the
// admin flag from the store on the request that uses it (CN-021).

// Connection is one live tunnel as the console reports it (CN-051). It mirrors
// the server-side registry entry; the adapter that fills it lives at the wiring
// layer so this package does not depend on the listener package.
type Connection struct {
	SessionID            string
	PrincipalID          string
	CredentialID         string
	CredentialLabel      string
	Prefix               string
	PublicHost           string
	ClientAddress        string
	ClientAddressTrusted bool
	StartedAt            time.Time
	BytesIn              int64
	BytesOut             int64
	Requests             int64
}

// LiveTunnels is the live view source (CN-050): the channels this node is
// actually serving, not session rows with a NULL ended_at.
type LiveTunnels interface {
	List() []Connection
	ByPrincipal(principalID string) []Connection
	CountByPrincipal(principalID string) int
	HasChannelFor(credentialID string) bool
}

// Directory is the principal listing the admin user view needs.
type Directory interface {
	ListPrincipals(ctx context.Context, f identity.PrincipalFilter) (*identity.PrincipalPage, error)
	// CountPrincipalsByStatus is the length of the approval queue, which a
	// paged listing of it cannot say.
	CountPrincipalsByStatus(ctx context.Context, status identity.Status) (int, error)
}

// SessionHistory is the durable session record (AUD-001) behind
// /admin/sessions.
type SessionHistory interface {
	ListSessions(ctx context.Context, f routing.SessionFilter) (*routing.SessionPage, error)
	CountSessionsByPrincipal(ctx context.Context, principalID string) (int, error)
}

// --- views ---

type connectionView struct {
	SessionID   string `json:"session_id"`
	PrincipalID string `json:"principal_id"`
	// PrincipalName is resolved for the admin view so a table of ids is
	// readable. It is omitted where the caller already knows whose it is.
	PrincipalName        string `json:"principal_name,omitempty"`
	CredentialID         string `json:"credential_id"`
	CredentialLabel      string `json:"credential_label,omitempty"`
	Prefix               string `json:"prefix"`
	PublicHost           string `json:"public_host,omitempty"`
	ClientAddress        string `json:"client_address,omitempty"`
	ClientAddressTrusted bool   `json:"client_address_trusted"`
	StartedAt            string `json:"started_at"`
	// ElapsedSeconds is ID-060's "with elapsed duration": the question under
	// time pressure is how long this has been up, and making every caller
	// subtract two timestamps invites each of them to get it wrong.
	ElapsedSeconds int64 `json:"elapsed_seconds"`
	BytesIn        int64 `json:"bytes_in"`
	BytesOut       int64 `json:"bytes_out"`
	Requests       int64 `json:"requests"`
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

type userDetailView struct {
	Principal principalView `json:"principal"`
	// What the account holds, so an administrator sees it before acting on it.
	// Devices are device keys and APIKeys are API keys, the two tunnel
	// credentials of AUTH-001; revoked ones are counted too and also said
	// separately (CN-061).
	Devices         int `json:"devices"`
	RevokedDevices  int `json:"revoked_devices"`
	APIKeys         int `json:"api_keys"`
	RevokedAPIKeys  int `json:"revoked_api_keys"`
	LiveConnections int `json:"live_connections"`
	Sessions        int `json:"sessions"`
}

// --- live connections ---

// handleMyConnections serves the user console view. The subject comes from the
// session (CN-022): there is no parameter here to tamper with.
func (h *Handler) handleMyConnections(w http.ResponseWriter, r *http.Request, actor *Actor) {
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	h.writeConnections(w, r, actor, h.live().ByPrincipal(actor.Principal.ID), req, false)
}

// handleAdminConnections is ID-060's "who is using it right now".
func (h *Handler) handleAdminConnections(w http.ResponseWriter, r *http.Request, actor *Actor) {
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	h.writeConnections(w, r, actor, h.live().List(), req, true)
}

// writeConnections answers one page of live tunnels, newest first (CN-042).
// total counts every tunnel the listing covers, not the page: the overview's
// "open tunnels" is a count, and a page length would stop at the page size.
func (h *Handler) writeConnections(w http.ResponseWriter, r *http.Request, actor *Actor, all []Connection, req pageRequest, admin bool) {
	page, next, err := pageOf(all, func(c Connection) sortKey {
		return sortKey{at: stampKey(c.StartedAt), id: c.SessionID}
	}, true, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	if admin {
		// CN-083: reading somebody else's addresses, devices and usage is a
		// power, and exercising it leaves a trace. That is the condition on
		// which CN-051 lets an administrator see the full detail at all. What
		// was read is the page, so the page is what is recorded.
		h.auditForeignReadOf(r.Context(), actor, page, "connections")
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		// CN-052: the live registry is this process's, so the response says
		// which process. A deployment behind a load balancer would otherwise
		// read one node as the whole fleet.
		"node":                  h.NodeID,
		"connections":           h.connectionViews(r.Context(), page, admin),
		"total":                 len(all),
		"next_cursor":           next,
		"poll_interval_seconds": h.pollSeconds(),
	})
}

// connectionViews renders the live table, resolving display names once per
// principal rather than once per connection.
func (h *Handler) connectionViews(ctx context.Context, conns []Connection, withNames bool) []connectionView {
	names := map[string]string{}
	if withNames && h.Sessions != nil {
		for _, c := range conns {
			if _, seen := names[c.PrincipalID]; seen {
				continue
			}
			if p, err := h.Sessions.principals.PrincipalByID(ctx, c.PrincipalID); err == nil {
				names[c.PrincipalID] = displayName(p)
			} else {
				// ID-016: a session outlives the principal row it names. An
				// unresolvable id is reported as the id, not as an error.
				names[c.PrincipalID] = ""
			}
		}
	}
	now := time.Now().UTC()
	out := make([]connectionView, 0, len(conns))
	for _, c := range conns {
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
			StartedAt:            c.StartedAt.Format(time.RFC3339),
			ElapsedSeconds:       int64(now.Sub(c.StartedAt).Seconds()),
			BytesIn:              c.BytesIn,
			BytesOut:             c.BytesOut,
			Requests:             c.Requests,
		})
	}
	return out
}

// --- users ---

// onlyKnownParams refuses a query string carrying a parameter this endpoint
// does not have, and reports whether the request may continue.
//
// A misspelled filter used to be ignored: `?activ=true` on the session list
// and `?admn=true` on the users list both answered 200 with the *unfiltered*
// set. A wrong value of a known parameter was already refused with a message
// saying what was expected -- so the same mistake was caught or silently
// widened depending on which character the user got wrong. "List my
// administrators" answering with everybody, because of a typo, fails in the
// direction that looks like it worked.
func onlyKnownParams(w http.ResponseWriter, r *http.Request, known ...string) bool {
	allowed := make(map[string]bool, len(known))
	for _, k := range known {
		allowed[k] = true
	}
	for name := range r.URL.Query() {
		if !allowed[name] {
			badParam(w, r, name, fmt.Sprintf("not a parameter of this endpoint (it has %s)",
				strings.Join(known, ", ")))
			return false
		}
	}
	return true
}

// maxUserQuery bounds the user search: a name or an account, not a document.
const maxUserQuery = 128

// roleDefined reports whether a role of that name exists. An unreadable role
// list says no, so the request is refused rather than answered unfiltered.
func (h *Handler) roleDefined(ctx context.Context, name string) bool {
	if h.Roles == nil {
		return false
	}
	roles, err := h.Roles.Roles(ctx)
	if err != nil {
		return false
	}
	for _, r := range roles {
		if r.Name == name {
			return true
		}
	}
	return false
}

func (h *Handler) handleListUsers(w http.ResponseWriter, r *http.Request, _ *Actor) {
	if h.Directory == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	if !onlyKnownParams(w, r, "status", "role", "q", "cursor", "limit") {
		return
	}
	filter := identity.PrincipalFilter{Cursor: r.URL.Query().Get("cursor")}

	switch s := r.URL.Query().Get("status"); s {
	case "":
	case string(identity.StatusActive), string(identity.StatusSuspended), string(identity.StatusPendingApproval):
		filter.Status = identity.Status(s)
	default:
		badParam(w, r, "status", "expected active, suspended or pending_approval")
		return
	}
	if role := r.URL.Query().Get("role"); role != "" {
		// A role that does not exist would list nobody, which reads as "nobody
		// holds it" -- a typo answering like a fact.
		if !h.roleDefined(r.Context(), role) {
			badParam(w, r, "role", "no role named "+role)
			return
		}
		filter.Role = role
	}
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		if len(q) > maxUserQuery {
			badParam(w, r, "q", fmt.Sprintf("at most %d bytes", maxUserQuery))
			return
		}
		filter.Query = q
	}
	limit, ok := pageLimit(w, r)
	if !ok {
		return
	}
	filter.Limit = limit

	page, err := h.Directory.ListPrincipals(r.Context(), filter)
	if err != nil {
		if err == identity.ErrInvalidCursor {
			badParam(w, r, "cursor", "not a cursor this server issued")
			return
		}
		h.internal(w, r, "list users", err)
		return
	}
	provider := h.providerNamer(r.Context())
	users := make([]principalView, 0, len(page.Principals))
	for _, p := range page.Principals {
		users = append(users, h.viewWithRolesNamed(r.Context(), p, provider))
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"users":       users,
		"next_cursor": page.NextCursor,
	})
}

func (h *Handler) handleShowUser(w http.ResponseWriter, r *http.Request, actor *Actor) {
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	h.auditForeignRead(r.Context(), actor, p.ID, "user_detail")
	detail := userDetailView{
		Principal:       h.viewWithRoles(r.Context(), p),
		LiveConnections: h.live().CountByPrincipal(p.ID),
	}
	if h.Keys != nil {
		devices, err := h.Keys.DeviceKeysByPrincipal(r.Context(), p.ID)
		if err != nil {
			h.internal(w, r, "show user", err)
			return
		}
		detail.Devices = len(devices)
		for _, k := range devices {
			if k.IsRevoked() {
				detail.RevokedDevices++
			}
		}
		apiKeys, err := h.Keys.APIKeysByPrincipal(r.Context(), p.ID)
		if err != nil {
			h.internal(w, r, "show user", err)
			return
		}
		detail.APIKeys = len(apiKeys)
		for _, k := range apiKeys {
			if k.IsRevoked() {
				detail.RevokedAPIKeys++
			}
		}
	}
	if h.History != nil {
		n, err := h.History.CountSessionsByPrincipal(r.Context(), p.ID)
		if err != nil {
			h.internal(w, r, "show user", err)
			return
		}
		detail.Sessions = n
	}
	writeJSON(w, http.StatusOK, detail)
}

// --- session history ---

func (h *Handler) handleAdminSessions(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.History == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	if !onlyKnownParams(w, r, "principal", "since", "until", "open", "cursor", "limit") {
		return
	}
	q := r.URL.Query()
	// CN-083: a filtered history of one person is a read of their detail.
	// Unfiltered it is the whole node, and the subject is recorded as such.
	if subject := q.Get("principal"); subject != "" {
		h.auditForeignRead(r.Context(), actor, subject, "sessions")
	} else {
		h.auditForeignRead(r.Context(), actor, "*", "sessions")
	}
	filter := routing.SessionFilter{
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
		*spec.dst = t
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

	page, err := h.History.ListSessions(r.Context(), filter)
	if err != nil {
		if err == routing.ErrInvalidCursor {
			badParam(w, r, "cursor", "not a cursor this server issued")
			return
		}
		h.internal(w, r, "list sessions", err)
		return
	}
	// The live registry is the only place a running session's counters exist.
	liveByID := map[string]Connection{}
	for _, c := range h.live().List() {
		liveByID[c.SessionID] = c
	}
	out := make([]sessionView, 0, len(page.Sessions))
	for _, s := range page.Sessions {
		v := sessionView{
			ID:                   s.ID,
			PrincipalID:          s.PrincipalID,
			CredentialID:         s.CredentialID,
			RequestedPrefix:      s.RequestedPrefix,
			AllocatedPrefix:      s.AllocatedPrefix,
			StartedAt:            s.StartedAt.Format(time.RFC3339),
			EndReason:            s.EndReason,
			ClientAddress:        s.ClientAddress,
			ClientAddressTrusted: s.ClientAddressTrusted,
			BytesIn:              s.BytesIn,
			BytesOut:             s.BytesOut,
			Requests:             s.RequestCount,
		}
		if s.EndedAt != nil {
			v.EndedAt = s.EndedAt.Format(time.RFC3339)
		}
		// AUD-012: the row outlives the principal, and the snapshot taken at
		// session time is what names them afterwards.
		v.PrincipalName = s.PrincipalLabelSnapshot
		// A session still running has counters in memory that the row will not
		// receive until it closes. Reporting the row's zeros put this screen
		// in flat contradiction with the connections screen -- same tunnel,
		// same moment, 1 request there and 0 here -- with the zero shown next
		// to a badge saying "in progress".
		if s.EndedAt == nil {
			if c, ok := liveByID[s.ID]; ok {
				v.BytesIn, v.BytesOut, v.Requests = c.BytesIn, c.BytesOut, c.Requests
			}
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"sessions":    out,
		"next_cursor": page.NextCursor,
	})
}

// --- helpers ---

// live returns the registry, or an empty one. A console wired without a live
// source reports no connections rather than failing: the read endpoints are
// also useful on a node that is not serving tunnels.
func (h *Handler) live() LiveTunnels {
	if h.Live == nil {
		return emptyLive{}
	}
	return h.Live
}

type emptyLive struct{}

func (emptyLive) List() []Connection              { return nil }
func (emptyLive) ByPrincipal(string) []Connection { return nil }
func (emptyLive) CountByPrincipal(string) int     { return 0 }
func (emptyLive) HasChannelFor(string) bool       { return false }

// requirePrincipal resolves a path id, answering 404 when it names nobody.
func (h *Handler) requirePrincipal(w http.ResponseWriter, r *http.Request, id string) (*identity.Principal, bool) {
	if id == "" {
		badParam(w, r, "id", "missing")
		return nil, false
	}
	p, err := h.Sessions.principals.PrincipalByID(r.Context(), id)
	if err != nil {
		if err == identity.ErrNotFound {
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such user")
			return nil, false
		}
		h.internal(w, r, "read principal", err)
		return nil, false
	}
	return p, true
}

// pageLimit reads and bounds the page size (CN-042).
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
	// The store caps the value; asking for more is not an error, because a
	// client that asked for 1000 wants as many as it can have.
	return n, true
}

func badParam(w http.ResponseWriter, r *http.Request, name, why string) {
	srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
		"query parameter "+name+": "+why)
}

func (h *Handler) internal(w http.ResponseWriter, r *http.Request, op string, err error) {
	h.logger().Error("console read failed", "op", op, "error", err)
	if errors.Is(err, identity.ErrUnavailable) {
		// The cache holding login state is down: worth retrying, which a 500
		// does not say.
		srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
		return
	}
	srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal, "")
}

// displayName is what a table shows for a principal: the display name when it
// has one, the subject otherwise. An empty cell in an admin table is worse
// than a technical identifier.
func displayName(p *identity.Principal) string {
	if p == nil {
		return ""
	}
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Subject
}
