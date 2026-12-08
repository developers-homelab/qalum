package console

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/logging"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	remotecontracts "github.com/developers-homelab/qalum/internal/server/modules/remote/contracts"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

const (
	codeRemoteNotAllowed  srverrors.ErrorCode = "remote_not_allowed"
	codeBadCode           srverrors.ErrorCode = "bad_code"
	codeReauthRequired    srverrors.ErrorCode = "reauth_required"
	codeWrongPassword     srverrors.ErrorCode = "wrong_password"
	codeExpired           srverrors.ErrorCode = "expired"
	codePairingRevoked    srverrors.ErrorCode = "pairing_revoked"
	codeDeviceKeyRevoked  srverrors.ErrorCode = "device_key_revoked"
	codeConnectionChanged srverrors.ErrorCode = "connection_changed"
	codeDeviceOffline     srverrors.ErrorCode = "device_offline"
	codeDeviceNotSynced   srverrors.ErrorCode = "device_not_synced"
	codeRemoteBusy        srverrors.ErrorCode = "remote_busy"
	codeManageDisabled    srverrors.ErrorCode = "manage_disabled"
	codeConnectionExists  srverrors.ErrorCode = "connection_exists"

	defaultRemoteWait       = 15 * time.Second
	remoteConfirmPagePrefix = "/console/remote/pair/"
)

var opIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

// StartRemoteAuditSubscriber subscribes to RemoteCommandFinishedEvent on Events
// and persists RM-070 remote_command audit records via AccessService.
func (h *Handler) StartRemoteAuditSubscriber() {
	if h.Events == nil || h.Access == nil {
		return
	}
	foundation.Subscribe(h.Events, func(ctx context.Context, ev remotecontracts.RemoteCommandFinishedEvent) {
		op := ev.Op
		detail := map[string]any{
			"actor_id":      op.OperatorID,
			"owner_id":      op.OwnerID,
			"self":          op.OperatorID == op.OwnerID,
			"device_id":     op.DeviceID,
			"connection_id": op.ConnectionID,
			"action":        op.Action,
			"op_id":         op.OpID,
			"result":        string(op.State),
			"at":            h.now().Format(time.RFC3339),
		}
		if op.ConnectionName != "" {
			detail["connection_name"] = op.ConnectionName
		}
		if op.Code != "" {
			detail["code"] = op.Code
		}
		if op.InstanceID != "" {
			detail["instance_id"] = op.InstanceID
		}
		if op.PublicURL != "" {
			detail["public_url"] = op.PublicURL
		}
		_ = h.Access.RecordAudit(context.Background(), op.OwnerID, "", "remote_command", detail)
	})
}

func (h *Handler) remoteWait() time.Duration {
	if h.RemoteWait > 0 {
		return h.RemoteWait
	}
	return defaultRemoteWait
}

func (h *Handler) remoteMissing(w http.ResponseWriter, r *http.Request) bool {
	if h.Remote != nil {
		return false
	}
	srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
	return true
}

func (h *Handler) remoteError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, remotecontracts.ErrNotFound):
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such Remote device")
	case errors.Is(err, remotecontracts.ErrRemoteNotAllowed):
		srverrors.WriteJSON(w, r, http.StatusForbidden, codeRemoteNotAllowed,
			"Remote is not allowed for this account; ask an administrator")
	case errors.Is(err, remotecontracts.ErrRemoteDeviceKeyRevoked):
		srverrors.WriteJSON(w, r, http.StatusForbidden, codeDeviceKeyRevoked,
			"the device key that started this pairing has been revoked; run qalum login and pair again")
	case errors.Is(err, remotecontracts.ErrRemotePairingExpired):
		srverrors.WriteJSON(w, r, http.StatusGone, codeExpired,
			"this pairing has expired or had too many wrong codes; run qalum remote on again")
	case errors.Is(err, remotecontracts.ErrRemotePairingRevoked):
		srverrors.WriteJSON(w, r, http.StatusGone, codePairingRevoked,
			"this pairing has been revoked; run qalum remote on again")
	case errors.Is(err, remotecontracts.ErrRemotePairingConfirmed):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, "this pairing is already confirmed")
	case errors.Is(err, remotecontracts.ErrRemoteBadKey), errors.Is(err, remotecontracts.ErrRemoteBadHostname), errors.Is(err, remotecontracts.ErrInvalid):
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
	case errors.Is(err, accesscontracts.ErrUnavailable):
		h.logger().ErrorContext(r.Context(), "remote operation: backing service unavailable", "op", op, "error", err)
		srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
	default:
		h.internal(w, r, op, err)
	}
}

type remotePairingKeyView struct {
	ID             string `json:"id"`
	Label          string `json:"label"`
	Hostname       string `json:"hostname"`
	Fingerprint    string `json:"fingerprint"`
	RegisteredFrom string `json:"registered_from"`
}

type remotePairingView struct {
	DeviceID       string                `json:"device_id"`
	Hostname       string                `json:"hostname"`
	Status         string                `json:"status"`
	PairingVersion int                   `json:"pairing_version"`
	CreatedAt      string                `json:"created_at"`
	ExpiresAt      string                `json:"expires_at"`
	DeviceKey      *remotePairingKeyView `json:"device_key,omitempty"`
	NeedsPassword  *bool                 `json:"needs_password,omitempty"`
	ReauthOK       *bool                 `json:"reauth_ok,omitempty"`
}

type remoteDeviceKeyView struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Hostname    string `json:"hostname"`
	Fingerprint string `json:"fingerprint"`
}

type remoteConnectionView struct {
	ID          string                   `json:"id"`
	Name        string                   `json:"name"`
	Scope       string                   `json:"scope"`
	Dir         string                   `json:"dir"`
	Version     string                   `json:"version"`
	Target      string                   `json:"target"`
	Prefix      string                   `json:"prefix"`
	State       string                   `json:"state"`
	Origin      string                   `json:"origin"`
	InstanceID  string                   `json:"instance_id"`
	PublicURL   string                   `json:"public_url"`
	ExpectedURL string                   `json:"expected_url"`
	Settings    *protocol.RemoteSettings `json:"settings,omitempty"`
}

type remoteDeviceView struct {
	ID                string                 `json:"id"`
	Hostname          string                 `json:"hostname"`
	Status            string                 `json:"status"`
	Online            bool                   `json:"online"`
	Synced            bool                   `json:"synced"`
	Node              string                 `json:"node"`
	LastSeenAt        string                 `json:"last_seen_at"`
	CreatedAt         string                 `json:"created_at"`
	DeviceKey         remoteDeviceKeyView    `json:"device_key"`
	Connections       []remoteConnectionView `json:"connections"`
	ManageConnections bool                   `json:"manage_connections"`
}

type remoteOpView struct {
	OpID           string `json:"op_id"`
	DeviceID       string `json:"device_id"`
	ConnectionID   string `json:"connection_id"`
	ConnectionName string `json:"connection_name,omitempty"`
	Action         string `json:"action"`
	State          string `json:"state"`
	Code           string `json:"code"`
	Message        string `json:"message"`
	PublicURL      string `json:"public_url"`
	InstanceID     string `json:"instance_id"`
	CreatedAt      string `json:"created_at"`
	FinishedAt     string `json:"finished_at"`
}

type adminRemoteDeviceView struct {
	ID            string `json:"id"`
	PrincipalID   string `json:"principal_id"`
	PrincipalName string `json:"principal_name"`
	Hostname      string `json:"hostname"`
	Status        string `json:"status"`
	Online        bool   `json:"online"`
	LastSeenAt    string `json:"last_seen_at"`
	CreatedAt     string `json:"created_at"`
}

type remoteUserView struct {
	Principal principalView `json:"principal"`
	Access    string        `json:"access"`
	Effective string        `json:"effective"`
	Source    string        `json:"source"`
}

func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func rfc3339Opt(t *time.Time) string {
	if t == nil {
		return ""
	}
	return rfc3339(*t)
}

func viewOfRemoteOp(op *remotecontracts.RemoteOp) remoteOpView {
	return remoteOpView{
		OpID:           op.OpID,
		DeviceID:       op.DeviceID,
		ConnectionID:   op.ConnectionID,
		ConnectionName: op.ConnectionName,
		Action:         op.Action,
		State:          string(op.State),
		Code:           op.Code,
		Message:        op.Message,
		PublicURL:      op.PublicURL,
		InstanceID:     op.InstanceID,
		CreatedAt:      rfc3339(op.CreatedAt),
		FinishedAt:     rfc3339(op.FinishedAt),
	}
}

func (h *Handler) expectedURL(prefix string) string {
	host := h.tunnelHost()
	if prefix == "" || host == "" {
		return ""
	}
	return "https://" + prefix + "." + host
}

func (h *Handler) consoleBase(r *http.Request) string {
	if base := PublicBase(strings.TrimRight(h.BaseURL, "/"), r); base != "" {
		return base
	}
	scheme := "https"
	if !h.SecureCookies {
		scheme = "http"
	}
	return scheme + "://" + r.Host
}

func (h *Handler) sessionFresh(ctx context.Context, actor *Actor) bool {
	if actor == nil || actor.SessionID == "" || h.Access == nil {
		return false
	}
	sessions, err := h.Access.ListMySessions(ctx, actor.Account.ID)
	if err != nil {
		return false
	}
	for _, s := range sessions {
		if s.ID == actor.SessionID {
			return h.now().Sub(s.CreatedAt) <= remotecontracts.RemoteReauthWindow
		}
	}
	return false
}

func (h *Handler) pairingView(ctx context.Context, actor *Actor, d *remotecontracts.RemoteDevice, withPage bool) remotePairingView {
	v := remotePairingView{
		DeviceID:       d.ID,
		Hostname:       d.Hostname,
		Status:         string(d.StatusAt(h.now())),
		PairingVersion: d.PairingVersion,
		CreatedAt:      rfc3339(d.CreatedAt),
		ExpiresAt:      rfc3339(d.CodeExpiresAt),
	}
	if !withPage {
		return v
	}
	kv := &remotePairingKeyView{ID: d.DeviceKeyID}
	if h.Verifier != nil {
		if dk, err := h.Verifier.GetDeviceKey(ctx, d.DeviceKeyID); err == nil {
			kv.Label = dk.Label
			kv.Hostname = dk.Hostname
			kv.Fingerprint = dk.Fingerprint
			kv.RegisteredFrom = dk.RegisteredFrom
		}
	}
	needs := actor.Account.HasPassword && h.Access.LocalAccountsEnabled()
	ok := needs || h.sessionFresh(ctx, actor)
	v.DeviceKey = kv
	v.NeedsPassword = &needs
	v.ReauthOK = &ok
	return v
}

// --- Pairing ---

type startRemotePairingRequest struct {
	RemotePublicKey string `json:"remote_public_key"`
	Hostname        string `json:"hostname"`
}

func (h *Handler) handleStartRemotePairing(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	if actor.DeviceKeyID == "" {
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
			"a Remote pairing is started by qalum remote on, signed with the machine's device key")
		return
	}
	if !actor.Can(foundation.PermRemoteEnable) {
		srverrors.WriteJSON(w, r, http.StatusForbidden, codeRemoteNotAllowed,
			"this account does not hold the remote:enable permission")
		return
	}
	var req startRemotePairingRequest
	if !decodeBody(w, r, &req) {
		return
	}
	pub, err := DecodePublicKey(req.RemotePublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"remote_public_key must be a 32-byte Ed25519 public key, base64url")
		return
	}
	pairing, err := h.Remote.StartPairing(r.Context(), actor.Account.ID, actor.DeviceKeyID, pub, req.Hostname)
	if err != nil {
		h.remoteError(w, r, "start remote pairing", err)
		return
	}
	d := pairing.Device
	detail := map[string]any{
		"actor_id": actor.Account.ID, "device_id": d.ID, "device_key_id": d.DeviceKeyID,
		"hostname": d.Hostname, "pairing_version": d.PairingVersion,
	}
	if pairing.Replaced != nil {
		detail["replaced_status"] = string(pairing.Replaced.StatusAt(h.now()))
	}
	_ = h.Access.RecordAudit(r.Context(), actor.Account.ID, "", "remote_pairing_started", detail)
	writeJSON(w, http.StatusCreated, map[string]any{
		"device_id":         d.ID,
		"pairing_version":   d.PairingVersion,
		"code":              pairing.Code,
		"confirm_url":       h.consoleBase(r) + remoteConfirmPagePrefix + d.ID,
		"expires_at":        rfc3339(d.CodeExpiresAt),
		"server_public_key": protocol.EncodeKey(h.Remote.ServerPublicKey()),
	})
}

func (h *Handler) handleRemotePairing(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	d, err := h.Remote.Pairing(r.Context(), actor.Account.ID, r.PathValue("id"))
	if err != nil {
		h.remoteError(w, r, "read remote pairing", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pairing": h.pairingView(r.Context(), actor, d, actor.SessionID != ""),
	})
}

type confirmRemotePairingRequest struct {
	Code     string `json:"code"`
	Password string `json:"password"`
}

func (h *Handler) handleConfirmRemotePairing(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	if !h.requireBrowser(w, r, actor) {
		return
	}
	var req confirmRemotePairingRequest
	if !decodeBody(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	d, err := h.Remote.Pairing(r.Context(), actor.Account.ID, id)
	if err != nil {
		h.remoteError(w, r, "confirm remote pairing", err)
		return
	}
	recordFail := func(reason string, extra map[string]any) {
		detail := map[string]any{"actor_id": actor.Account.ID, "device_id": d.ID, "reason": reason}
		for k, v := range extra {
			detail[k] = v
		}
		_ = h.Access.RecordAudit(r.Context(), actor.Account.ID, "", "remote_pairing_failure", detail)
	}

	if actor.Account.HasPassword && h.Access.LocalAccountsEnabled() {
		if req.Password == "" {
			recordFail("wrong_password", nil)
			srverrors.WriteJSON(w, r, http.StatusForbidden, codeWrongPassword,
				"type this account's password to confirm the pairing")
			return
		}
		addr, _ := h.clientInfo(r)
		if _, verr := h.Access.VerifyLocalPassword(r.Context(), actor.Account.Username, req.Password, addr); verr != nil {
			var thr *accesscontracts.ThrottledError
			switch {
			case errors.As(verr, &thr):
				recordFail("rate_limited", nil)
				secs := int((thr.RetryAfter + time.Second - 1) / time.Second)
				if secs < 1 {
					secs = 1
				}
				srverrors.WriteJSONWithRetry(w, r, http.StatusTooManyRequests, srverrors.CodeRateLimited, "", strconv.Itoa(secs))
			case errors.Is(verr, accesscontracts.ErrUnavailable):
				h.logger().ErrorContext(r.Context(), "confirm remote pairing: backing service unavailable", "error", verr)
				srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
			default:
				recordFail("wrong_password", nil)
				srverrors.WriteJSON(w, r, http.StatusForbidden, codeWrongPassword, "the password is not correct")
			}
			return
		}
	} else if !h.sessionFresh(r.Context(), actor) {
		recordFail("reauth_required", nil)
		srverrors.WriteJSON(w, r, http.StatusForbidden, codeReauthRequired,
			"sign out and sign in again, then confirm within 10 minutes")
		return
	}

	confirmed, err := h.Remote.ConfirmPairing(r.Context(), actor.Account.ID, id, req.Code)
	var mismatch *remotecontracts.RemoteCodeMismatchError
	switch {
	case errors.As(err, &mismatch):
		recordFail("bad_code", map[string]any{"attempts_left": mismatch.Remaining})
		rid := logging.CorrelationFrom(r.Context())
		w.Header().Set("X-Qalum-Request-Id", rid)
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":         codeBadCode,
			"code":          http.StatusBadRequest,
			"request_id":    rid,
			"message":       "that code does not match the one qalum remote on printed",
			"attempts_left": mismatch.Remaining,
		})
		return
	case errors.Is(err, remotecontracts.ErrRemotePairingExpired):
		recordFail("expired", nil)
		h.remoteError(w, r, "confirm remote pairing", err)
		return
	case err != nil:
		h.remoteError(w, r, "confirm remote pairing", err)
		return
	}
	_ = h.Access.RecordAudit(r.Context(), actor.Account.ID, "", "remote_paired", map[string]any{
		"actor_id": actor.Account.ID, "device_id": confirmed.ID,
		"device_key_id": confirmed.DeviceKeyID, "hostname": confirmed.Hostname,
		"pairing_version": confirmed.PairingVersion,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"pairing": h.pairingView(r.Context(), actor, confirmed, true),
	})
}

// --- Owner Devices & Operations ---

func (h *Handler) handleMyRemoteDevices(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	all, err := h.Remote.Devices(r.Context(), actor.Account.ID)
	if err != nil {
		h.internal(w, r, "list remote devices", err)
		return
	}
	allowed := false
	if elig, err := h.Remote.Eligibility(r.Context(), actor.Account.ID); err == nil {
		allowed = elig.Allowed()
	}
	out := make([]remoteDeviceView, 0, len(all))
	for _, d := range all {
		if d.Status != remotecontracts.RemoteActive && d.Status != remotecontracts.RemoteRevoked {
			continue
		}
		v := remoteDeviceView{
			ID:          d.ID,
			Hostname:    d.Hostname,
			Status:      string(d.Status),
			LastSeenAt:  rfc3339Opt(d.LastSeenAt),
			CreatedAt:   rfc3339(d.CreatedAt),
			DeviceKey:   remoteDeviceKeyView{ID: d.DeviceKeyID},
			Connections: []remoteConnectionView{},
		}
		if h.Verifier != nil {
			if dk, err := h.Verifier.GetDeviceKey(r.Context(), d.DeviceKeyID); err == nil {
				v.DeviceKey.Label = dk.Label
				v.DeviceKey.Hostname = dk.Hostname
				v.DeviceKey.Fingerprint = dk.Fingerprint
			}
		}
		if h.RemoteCmd != nil && d.Status == remotecontracts.RemoteActive {
			st := h.RemoteCmd.State(d.ID)
			v.Online = st.Online
			v.Synced = st.Online && st.Synced
			if st.Online {
				v.Node = h.NodeID
			}
			if v.Synced {
				v.ManageConnections = st.ManageConnections
				for _, c := range st.Connections {
					v.Connections = append(v.Connections, remoteConnectionView{
						ID: c.ID, Name: c.Name, Scope: c.Scope, Dir: c.Dir, Version: c.Version,
						Target: c.Target, Prefix: c.Prefix, State: c.State, Origin: c.Origin,
						InstanceID: c.InstanceID, PublicURL: c.PublicURL, ExpectedURL: h.expectedURL(c.Prefix),
						Settings: c.Settings,
					})
				}
			}
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out, "allowed": allowed})
}

func (h *Handler) handleRevokeMyRemoteDevice(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	d, changed, err := h.Remote.RevokeDevice(r.Context(), actor.Account.ID, r.PathValue("id"), remotecontracts.RemoteReasonRevokedByOwner)
	if err != nil {
		h.remoteError(w, r, "revoke remote device", err)
		return
	}
	if !changed {
		writeJSON(w, http.StatusOK, map[string]any{"revoked": d.ID, "already": true})
		return
	}
	h.auditRemoteRevoked(r.Context(), actor, []*remotecontracts.RemoteDevice{d}, remotecontracts.RemoteReasonRevokedByOwner)
	writeJSON(w, http.StatusOK, map[string]any{"revoked": d.ID})
}

type remoteOpenRequest struct {
	OpID          string `json:"op_id"`
	ConfigVersion string `json:"config_version"`
}

type remoteCloseRequest struct {
	OpID       string `json:"op_id"`
	InstanceID string `json:"instance_id"`
}

type remoteCreateRequest struct {
	OpID     string                   `json:"op_id"`
	Settings *protocol.RemoteSettings `json:"settings"`
}

type remoteUpdateRequest struct {
	OpID          string                   `json:"op_id"`
	ConfigVersion string                   `json:"config_version"`
	Settings      *protocol.RemoteSettings `json:"settings"`
}

type remoteDeleteRequest struct {
	OpID          string `json:"op_id"`
	ConfigVersion string `json:"config_version"`
}

func (h *Handler) handleRemoteOpen(w http.ResponseWriter, r *http.Request, actor *Actor) {
	var req remoteOpenRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.ConfigVersion == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"config_version is required: it is the version of the connection the page showed")
		return
	}
	h.remoteOperate(w, r, actor, remotecontracts.RemoteCommand{
		Action: protocol.RemoteOpen, OpID: req.OpID, ConfigVersion: req.ConfigVersion,
	})
}

func (h *Handler) handleRemoteClose(w http.ResponseWriter, r *http.Request, actor *Actor) {
	var req remoteCloseRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.InstanceID == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"instance_id is required: a close is bound to the running instance the page showed")
		return
	}
	h.remoteOperate(w, r, actor, remotecontracts.RemoteCommand{
		Action: protocol.RemoteClose, OpID: req.OpID, InstanceID: req.InstanceID,
	})
}

func (h *Handler) handleRemoteCreate(w http.ResponseWriter, r *http.Request, actor *Actor) {
	var req remoteCreateRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Settings == nil || protocol.ValidateRemoteSettings(*req.Settings) != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"settings are required: a name of 1 to 128 characters, and no field longer than the protocol allows")
		return
	}
	h.remoteOperate(w, r, actor, remotecontracts.RemoteCommand{
		Action: protocol.RemoteCreate, OpID: req.OpID, Settings: req.Settings,
	})
}

func (h *Handler) handleRemoteUpdate(w http.ResponseWriter, r *http.Request, actor *Actor) {
	var req remoteUpdateRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.ConfigVersion == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"config_version is required: it is the version of the connection the page showed")
		return
	}
	if req.Settings == nil || protocol.ValidateRemoteSettings(*req.Settings) != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"settings are required: a name of 1 to 128 characters, and no field longer than the protocol allows")
		return
	}
	h.remoteOperate(w, r, actor, remotecontracts.RemoteCommand{
		Action: protocol.RemoteUpdate, OpID: req.OpID, ConfigVersion: req.ConfigVersion, Settings: req.Settings,
	})
}

func (h *Handler) handleRemoteDelete(w http.ResponseWriter, r *http.Request, actor *Actor) {
	var req remoteDeleteRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.ConfigVersion == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"config_version is required: it is the version of the connection the page showed")
		return
	}
	h.remoteOperate(w, r, actor, remotecontracts.RemoteCommand{
		Action: protocol.RemoteDelete, OpID: req.OpID, ConfigVersion: req.ConfigVersion,
	})
}

func (h *Handler) remoteOperate(w http.ResponseWriter, r *http.Request, actor *Actor, cmd remotecontracts.RemoteCommand) {
	if h.remoteMissing(w, r) {
		return
	}
	if !opIDPattern.MatchString(cmd.OpID) {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"op_id must be 1 to 64 letters, digits, dots, colons, dashes or underscores")
		return
	}
	cmd.ConnectionID = r.PathValue("cid")
	if cmd.Action != protocol.RemoteCreate && (cmd.ConnectionID == "" || len(cmd.ConnectionID) > protocol.RemoteMaxIDLen) {
		badParam(w, r, "cid", "not a connection id")
		return
	}
	d, err := h.Remote.Pairing(r.Context(), actor.Account.ID, r.PathValue("id"))
	if err != nil {
		h.remoteError(w, r, "remote operation", err)
		return
	}
	cmd.DeviceID, cmd.OwnerID, cmd.OperatorID = d.ID, d.PrincipalID, actor.Account.ID
	refused := func(status int, code srverrors.ErrorCode, msg string) {
		detail := map[string]any{
			"actor_id": actor.Account.ID, "owner_id": d.PrincipalID, "device_id": d.ID,
			"connection_id": cmd.ConnectionID, "action": cmd.Action, "op_id": cmd.OpID,
			"result": "refused", "code": string(code),
		}
		if cmd.Settings != nil {
			detail["connection_name"] = cmd.Settings.Name
		}
		_ = h.Access.RecordAudit(r.Context(), d.PrincipalID, "", "remote_command", detail)
		srverrors.WriteJSON(w, r, status, code, msg)
	}
	if h.RemoteAuth != nil {
		if err := h.RemoteAuth.ValidateRemote(r.Context(), d.ID, d.PairingVersion); err != nil {
			switch {
			case errors.Is(err, remotecontracts.ErrRemoteNotAllowed):
				refused(http.StatusForbidden, codeRemoteNotAllowed, "Remote is not allowed for this account")
			case errors.Is(err, remotecontracts.ErrRemotePairingRevoked), errors.Is(err, remotecontracts.ErrRemoteDeviceKeyRevoked):
				refused(http.StatusConflict, codeDeviceOffline, "this device's pairing is no longer active")
			default:
				h.internal(w, r, "remote operation", err)
			}
			return
		}
	}
	if h.RemoteCmd == nil {
		refused(http.StatusConflict, codeDeviceOffline, "the device is not online on this node")
		return
	}
	op, err := h.RemoteCmd.Command(r.Context(), cmd)
	switch {
	case errors.Is(err, remotecontracts.ErrRemoteOffline):
		refused(http.StatusConflict, codeDeviceOffline, "the device is not online on this node (node "+h.NodeID+")")
		return
	case errors.Is(err, remotecontracts.ErrRemoteNotSynced):
		refused(http.StatusConflict, codeDeviceNotSynced, "the device has not reported its connections yet; wait for it to sync")
		return
	case errors.Is(err, remotecontracts.ErrRemoteConnectionChanged):
		refused(http.StatusConflict, codeConnectionChanged, "the connection has changed; refresh")
		return
	case errors.Is(err, remotecontracts.ErrRemoteBusy):
		refused(http.StatusTooManyRequests, codeRemoteBusy, "the device already has too many commands waiting; try again shortly")
		return
	case errors.Is(err, remotecontracts.ErrRemoteOpConflict):
		refused(http.StatusConflict, srverrors.CodeConflict, "that op_id was used for a different operation")
		return
	case errors.Is(err, remotecontracts.ErrRemoteManageDisabled):
		refused(http.StatusConflict, codeManageDisabled,
			"the device does not let this server change its connections; its owner runs qalum remote manage on there")
		return
	case errors.Is(err, remotecontracts.ErrRemoteConnectionExists):
		refused(http.StatusConflict, codeConnectionExists, "the device already has a connection of that name")
		return
	case errors.Is(err, remotecontracts.ErrRemoteNotEditable):
		refused(http.StatusBadRequest, srverrors.CodeBadRequest, "only connections of the user config can be changed remotely")
		return
	case err != nil:
		h.internal(w, r, "remote operation", err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), h.remoteWait())
	defer cancel()
	if settled, ok := h.RemoteCmd.Await(ctx, op.DeviceID, op.OpID); ok {
		op = settled
	}
	h.writeRemoteOp(w, op)
}

func (h *Handler) handleRemoteOp(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	d, err := h.Remote.Pairing(r.Context(), actor.Account.ID, r.PathValue("id"))
	if err != nil {
		h.remoteError(w, r, "read remote operation", err)
		return
	}
	var op *remotecontracts.RemoteOp
	ok := false
	if h.RemoteCmd != nil {
		op, ok = h.RemoteCmd.Op(d.ID, r.PathValue("op_id"))
	}
	if !ok || op.OwnerID != actor.Account.ID {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "this node does not remember that operation")
		return
	}
	h.writeRemoteOp(w, op)
}

func (h *Handler) writeRemoteOp(w http.ResponseWriter, op *remotecontracts.RemoteOp) {
	status := http.StatusOK
	if op.State == remotecontracts.RemoteOpPending {
		status = http.StatusAccepted
	}
	writeJSON(w, status, map[string]any{"op": viewOfRemoteOp(op)})
}

// --- Remote Admin ---

type remotePolicyRequest struct {
	Default string `json:"default"`
}

func (h *Handler) handleRemotePolicy(w http.ResponseWriter, r *http.Request, _ *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	def, err := h.Remote.DefaultAccess(r.Context())
	if err != nil {
		h.internal(w, r, "read remote policy", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"default": string(def)})
}

func (h *Handler) handleSetRemotePolicy(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	var req remotePolicyRequest
	if !decodeBody(w, r, &req) {
		return
	}
	v := remotecontracts.RemoteAccess(strings.ToLower(strings.TrimSpace(req.Default)))
	if v != remotecontracts.RemoteAllow && v != remotecontracts.RemoteDeny {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, `default must be "allow" or "deny"`)
		return
	}
	prev, revoked, err := h.Remote.SetDefaultAccess(r.Context(), actor.Account.ID, v)
	if err != nil {
		h.internal(w, r, "set remote policy", err)
		return
	}
	_ = h.Access.RecordAudit(r.Context(), "", "", "remote_policy_changed", map[string]any{
		"actor_id": actor.Account.ID, "from": string(prev), "to": string(v), "revoked_pairings": len(revoked),
	})
	h.auditRemoteRevoked(r.Context(), actor, revoked, remotecontracts.RemoteReasonNotAllowed)
	writeJSON(w, http.StatusOK, map[string]any{"default": string(v), "revoked_pairings": len(revoked)})
}

func (h *Handler) handleRemoteUsers(w http.ResponseWriter, r *http.Request, _ *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	all, err := h.Access.ListAccounts(r.Context(), "")
	if err != nil {
		h.internal(w, r, "list remote users", err)
		return
	}
	page, next, err := pageOf(all, func(a accesscontracts.Account) sortKey {
		return sortKey{at: stampKey(a.CreatedAt), id: a.ID}
	}, true, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	ids := make([]string, 0, len(page))
	for _, a := range page {
		ids = append(ids, a.ID)
	}
	def, elig, err := h.Remote.EligibilityOf(r.Context(), ids...)
	if err != nil {
		h.internal(w, r, "list remote users", err)
		return
	}
	users := make([]remoteUserView, 0, len(page))
	for _, a := range page {
		e, ok := elig[a.ID]
		if !ok {
			continue
		}
		users = append(users, remoteUserView{
			Principal: h.viewOfAccount(r.Context(), a, true),
			Access:    string(e.Access),
			Effective: string(e.Effective),
			Source:    e.Source,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"default":     string(def),
		"users":       users,
		"next_cursor": next,
	})
}

type remoteAccessRequest struct {
	Access string `json:"access"`
}

func (h *Handler) handleSetRemoteAccess(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	acc, ok := h.requireAccount(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	var req remoteAccessRequest
	if !decodeBody(w, r, &req) {
		return
	}
	v := remotecontracts.RemoteAccess(strings.ToLower(strings.TrimSpace(req.Access)))
	if v != remotecontracts.RemoteFollow && v != remotecontracts.RemoteAllow && v != remotecontracts.RemoteDeny {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, `access must be "follow", "allow" or "deny"`)
		return
	}
	prev, nowElig, revoked, err := h.Remote.SetAccountAccess(r.Context(), actor.Account.ID, acc.ID, v)
	if err != nil {
		h.remoteError(w, r, "set remote access", err)
		return
	}
	_ = h.Access.RecordAudit(r.Context(), acc.ID, "", "remote_access_changed", map[string]any{
		"actor_id": actor.Account.ID, "from": string(prev), "to": string(v),
		"effective": string(nowElig.Effective), "revoked_pairings": len(revoked),
	})
	h.auditRemoteRevoked(r.Context(), actor, revoked, remotecontracts.RemoteReasonNotAllowed)
	writeJSON(w, http.StatusOK, map[string]any{
		"principal_id":     acc.ID,
		"access":           string(nowElig.Access),
		"effective":        string(nowElig.Effective),
		"revoked_pairings": len(revoked),
	})
}

func (h *Handler) handleAdminRemoteDevices(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	req, ok := listParams(w, r, "seen_before")
	if !ok {
		return
	}
	f := remotecontracts.RemoteDeviceFilter{Cursor: req.cursor, Limit: req.limit}
	if raw := r.URL.Query().Get("seen_before"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			badParam(w, r, "seen_before", "expected an RFC3339 timestamp")
			return
		}
		f.SeenBefore = t.UTC()
	}
	page, err := h.Remote.ListDevices(r.Context(), f)
	if err != nil {
		if errors.Is(err, remotecontracts.ErrInvalidCursor) {
			badCursor(w, r)
			return
		}
		h.internal(w, r, "list remote devices", err)
		return
	}
	h.auditForeignRead(r.Context(), actor, "*", "remote_devices")
	ids := map[string]bool{}
	for _, d := range page.Devices {
		ids[d.PrincipalID] = true
	}
	names := h.namesOf(r.Context(), ids)
	now := h.now()
	out := make([]adminRemoteDeviceView, 0, len(page.Devices))
	for _, d := range page.Devices {
		v := adminRemoteDeviceView{
			ID:            d.ID,
			PrincipalID:   d.PrincipalID,
			PrincipalName: names[d.PrincipalID],
			Hostname:      d.Hostname,
			Status:        string(d.StatusAt(now)),
			LastSeenAt:    rfc3339Opt(d.LastSeenAt),
			CreatedAt:     rfc3339(d.CreatedAt),
		}
		if h.RemoteCmd != nil && d.Status == remotecontracts.RemoteActive {
			v.Online = h.RemoteCmd.State(d.ID).Online
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out, "next_cursor": page.NextCursor})
}

func (h *Handler) handleDeleteRemoteDevice(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	d, err := h.Remote.DeleteDevice(r.Context(), actor.Account.ID, r.PathValue("id"))
	if err != nil {
		h.remoteError(w, r, "delete remote device", err)
		return
	}
	_ = h.Access.RecordAudit(r.Context(), d.PrincipalID, "", "remote_device_deleted", map[string]any{
		"actor_id": actor.Account.ID, "device_id": d.ID, "owner_id": d.PrincipalID,
		"hostname": d.Hostname, "status": string(d.StatusAt(h.now())),
	})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": d.ID})
}

func (h *Handler) auditRemoteRevoked(ctx context.Context, actor *Actor, devices []*remotecontracts.RemoteDevice, reason string) {
	if h.Access == nil {
		return
	}
	for _, d := range devices {
		_ = h.Access.RecordAudit(ctx, d.PrincipalID, "", "remote_pairing_revoked", map[string]any{
			"actor_id": actor.Account.ID, "device_id": d.ID, "owner_id": d.PrincipalID,
			"hostname": d.Hostname, "reason": reason,
		})
	}
}
