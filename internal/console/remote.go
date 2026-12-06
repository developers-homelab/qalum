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

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server/devicekey"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote.go serves Qalum Remote's console API (DESIGN.qalum-remote.md
// RM-060, appendix A): pairing a device, the owner's view of their devices and
// the operations on them, and the administrator's policy and device list.
//
// Two rules from the rest of the console hold here too. A /me route takes its
// subject from the session or the signature, never from the path (CN-022): a
// device id that is somebody else's is answered as absent. And every change is
// audited with the operator and the owner apart (RM-070).

// RemoteControl is the console's handle on this node's Remote channels. The
// hub that implements it lives with the listeners in internal/server.
type RemoteControl interface {
	State(deviceID string) identity.RemoteLiveState
	Command(ctx context.Context, c identity.RemoteCommand) (*identity.RemoteOp, error)
	Await(ctx context.Context, deviceID, opID string) (*identity.RemoteOp, bool)
	Op(deviceID, opID string) (*identity.RemoteOp, bool)
}

// The audit events of RM-070, and the one failure CN-086 adds.
const (
	auditRemotePairingStarted = "remote_pairing_started"
	auditRemotePaired         = "remote_paired"
	// auditRemotePairingFailure: a confirmation refused -- a wrong code, a
	// wrong password, a session too old, a pairing expired. A failed attempt
	// at something that grants access is recorded like a success (CN-086).
	auditRemotePairingFailure = "remote_pairing_failure"
	auditRemotePairingRevoked = "remote_pairing_revoked"
	auditRemoteDeviceDeleted  = "remote_device_deleted"
	auditRemotePolicyChanged  = "remote_policy_changed"
	auditRemoteAccessChanged  = "remote_access_changed"
	auditRemoteCommand        = "remote_command"
)

// The error codes appendix A names.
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
	// codeManageDisabled: the device has not let this server change its
	// connections (RM-080).
	codeManageDisabled srverrors.ErrorCode = "manage_disabled"
	// codeConnectionExists: a create names a connection the device lists.
	codeConnectionExists srverrors.ErrorCode = "connection_exists"
)

const (
	// defaultRemoteWait is how long an open or close waits for the device
	// before answering 202 (appendix A).
	defaultRemoteWait = 15 * time.Second
	// remoteConfirmPagePrefix is the console page a pairing is confirmed on
	// (RM-011).
	remoteConfirmPagePrefix = "/console/remote/pair/"
)

// opIDPattern is what an op id may look like: the browser makes one per click
// (a UUID, in practice), and it travels in a URL and a signed command.
var opIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

func (h *Handler) remoteWait() time.Duration {
	if h.RemoteWait > 0 {
		return h.RemoteWait
	}
	return defaultRemoteWait
}

// remoteMissing answers the routes of a console wired without Remote.
func (h *Handler) remoteMissing(w http.ResponseWriter, r *http.Request) bool {
	if h.Remote != nil {
		return false
	}
	srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
	return true
}

// remoteError answers the identity layer's Remote errors with the codes the
// design names, and anything else as a server fault.
func (h *Handler) remoteError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, identity.ErrNotFound):
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such Remote device")
	case errors.Is(err, identity.ErrRemoteNotAllowed):
		srverrors.WriteJSON(w, r, http.StatusForbidden, codeRemoteNotAllowed,
			"Remote is not allowed for this account; ask an administrator")
	case errors.Is(err, identity.ErrRemoteDeviceKeyRevoked):
		srverrors.WriteJSON(w, r, http.StatusForbidden, codeDeviceKeyRevoked,
			"the device key that started this pairing has been revoked; run qalum login and pair again")
	case errors.Is(err, identity.ErrRemotePairingExpired):
		srverrors.WriteJSON(w, r, http.StatusGone, codeExpired,
			"this pairing has expired or had too many wrong codes; run qalum remote on again")
	case errors.Is(err, identity.ErrRemotePairingRevoked):
		srverrors.WriteJSON(w, r, http.StatusGone, codePairingRevoked,
			"this pairing has been revoked; run qalum remote on again")
	case errors.Is(err, identity.ErrRemotePairingConfirmed):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"this pairing is already confirmed")
	case errors.Is(err, identity.ErrRemoteBadKey), errors.Is(err, identity.ErrRemoteBadHostname):
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
	case errors.Is(err, identity.ErrAlreadyExists):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"another pairing for this device key was started at the same moment; try again")
	default:
		h.internal(w, r, op, err)
	}
}

// --- views (appendix A) ---

// remotePairingKeyView is the original device key as the confirmation page
// shows it, so the owner can tell which machine is asking (RM-011).
type remotePairingKeyView struct {
	ID             string `json:"id"`
	Label          string `json:"label"`
	Hostname       string `json:"hostname"`
	Fingerprint    string `json:"fingerprint"`
	RegisteredFrom string `json:"registered_from"`
}

type remotePairingView struct {
	DeviceID       string `json:"device_id"`
	Hostname       string `json:"hostname"`
	Status         string `json:"status"`
	PairingVersion int    `json:"pairing_version"`
	CreatedAt      string `json:"created_at"`
	ExpiresAt      string `json:"expires_at"`
	// The rest is for the confirmation page, and only a browser session gets
	// it; the CLI polling with its device key needs the status.
	DeviceKey     *remotePairingKeyView `json:"device_key,omitempty"`
	NeedsPassword *bool                 `json:"needs_password,omitempty"`
	ReauthOK      *bool                 `json:"reauth_ok,omitempty"`
}

type remoteDeviceKeyView struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Hostname    string `json:"hostname"`
	Fingerprint string `json:"fingerprint"`
}

type remoteConnectionView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Scope      string `json:"scope"`
	Dir        string `json:"dir"`
	Version    string `json:"version"`
	Target     string `json:"target"`
	Prefix     string `json:"prefix"`
	State      string `json:"state"`
	Origin     string `json:"origin"`
	InstanceID string `json:"instance_id"`
	PublicURL  string `json:"public_url"`
	// ExpectedURL is where an open will publish the connection, so the page
	// can say so before anybody confirms (RM-062). Empty when the connection
	// asks for no name: the server gives it one when it opens.
	ExpectedURL string `json:"expected_url"`
	// Settings is a connection of the user config as saved, for the edit
	// form (RM-082); absent for a local config's.
	Settings *protocol.RemoteSettings `json:"settings,omitempty"`
}

type remoteDeviceView struct {
	ID          string                 `json:"id"`
	Hostname    string                 `json:"hostname"`
	Status      string                 `json:"status"`
	Online      bool                   `json:"online"`
	Synced      bool                   `json:"synced"`
	Node        string                 `json:"node"`
	LastSeenAt  string                 `json:"last_seen_at"`
	CreatedAt   string                 `json:"created_at"`
	DeviceKey   remoteDeviceKeyView    `json:"device_key"`
	Connections []remoteConnectionView `json:"connections"`
	// ManageConnections says the device lets this server add, change and
	// remove its connections of the user config (RM-080). Only known while
	// it is online and synced.
	ManageConnections bool `json:"manage_connections"`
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

func viewOfRemoteOp(op *identity.RemoteOp) remoteOpView {
	return remoteOpView{
		OpID: op.OpID, DeviceID: op.DeviceID, ConnectionID: op.ConnectionID, ConnectionName: op.ConnectionName, Action: op.Action,
		State: string(op.State), Code: op.Code, Message: op.Message,
		PublicURL: op.PublicURL, InstanceID: op.InstanceID,
		CreatedAt: rfc3339(op.CreatedAt), FinishedAt: rfc3339(op.FinishedAt),
	}
}

// expectedURL is the address a connection's name will answer on (RM-062),
// built the way the server builds a tunnel's public host: the name under the
// default tunnel domain.
func (h *Handler) expectedURL(prefix string) string {
	host := h.tunnelHost()
	if prefix == "" || host == "" {
		return ""
	}
	return "https://" + prefix + "." + host
}

// consoleBase is the console's external address, for the confirmation link.
func (h *Handler) consoleBase(r *http.Request) string {
	// The rule the login URL follows (AUTH-012): the configured address, with
	// the port the request came in on when the configuration names none --
	// a control host of 127.0.0.1 served on :18080 is not reached at :80.
	if base := devicekey.PublicBase(strings.TrimRight(h.BaseURL, "/"), r); base != "" {
		return base
	}
	scheme := "https"
	if !h.SecureCookies {
		scheme = "http"
	}
	return scheme + "://" + r.Host
}

// needsPassword reports whether confirming a pairing asks this account for
// its password (RM-011): an account with a local password does.
func (h *Handler) needsPassword(p *identity.Principal) bool {
	return hasLocalPassword(p) && h.Local != nil
}

// sessionFresh reports whether a browser session was made recently enough to
// stand in for a password the account does not have (RM-011).
func (h *Handler) sessionFresh(actor *Actor) bool {
	return actor.Session != nil && h.now().Sub(actor.Session.CreatedAt) <= identity.RemoteReauthWindow
}

// pairingView renders a pairing; withPage adds what the confirmation page
// needs.
func (h *Handler) pairingView(ctx context.Context, actor *Actor, d *identity.RemoteDevice, withPage bool) remotePairingView {
	v := remotePairingView{
		DeviceID: d.ID, Hostname: d.Hostname,
		Status: string(d.StatusAt(h.now())), PairingVersion: d.PairingVersion,
		CreatedAt: rfc3339(d.CreatedAt), ExpiresAt: rfc3339(d.CodeExpiresAt),
	}
	if !withPage {
		return v
	}
	kv := &remotePairingKeyView{ID: d.DeviceKeyID}
	if h.Keys != nil {
		if k, err := h.Keys.DeviceKeyByID(ctx, d.DeviceKeyID); err == nil {
			kv.Label, kv.Hostname, kv.Fingerprint = k.Label, k.Hostname, k.Fingerprint()
			kv.RegisteredFrom = k.RegisteredFrom
		}
	}
	needs := h.needsPassword(actor.Principal)
	// With a password to type, the password is the re-authentication and the
	// page can always offer it; without one, the session itself has to be
	// new enough.
	ok := needs || h.sessionFresh(actor)
	v.DeviceKey, v.NeedsPassword, v.ReauthOK = kv, &needs, &ok
	return v
}

// --- pairing (RM-010..RM-012) ---

type startRemotePairingRequest struct {
	RemotePublicKey string `json:"remote_public_key"`
	Hostname        string `json:"hostname"`
}

// handleStartRemotePairing is RM-010: the CLI, signing with its device key,
// registers a Remote public key and is given a code for its owner to confirm.
// A browser session cannot start one: the pairing belongs to the device key
// that asked, and a browser has none.
func (h *Handler) handleStartRemotePairing(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	if actor.DeviceKeyID == "" {
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
			"a Remote pairing is started by qalum remote on, signed with the machine's device key")
		return
	}
	if !actor.Can(identity.PermRemoteEnable) {
		srverrors.WriteJSON(w, r, http.StatusForbidden, codeRemoteNotAllowed,
			"this account does not hold the remote:enable permission")
		return
	}
	var req startRemotePairingRequest
	if !decodeBody(w, r, &req) {
		return
	}
	raw, err := decodeB64(req.RemotePublicKey)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"remote_public_key must be a 32-byte Ed25519 public key, base64url")
		return
	}
	pairing, err := h.Remote.StartPairing(r.Context(), actor.Principal.ID, actor.DeviceKeyID,
		ed25519.PublicKey(raw), req.Hostname)
	if err != nil {
		h.remoteError(w, r, "start remote pairing", err)
		return
	}
	d := pairing.Device
	detail := map[string]interface{}{
		"device_id": d.ID, "device_key_id": d.DeviceKeyID, "hostname": d.Hostname,
		"pairing_version": d.PairingVersion,
	}
	if pairing.Replaced != nil {
		detail["replaced_status"] = string(pairing.Replaced.StatusAt(h.now()))
	}
	h.auditAction(r.Context(), actor, actor.Principal, auditRemotePairingStarted, detail)
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"device_id":         d.ID,
		"pairing_version":   d.PairingVersion,
		"code":              pairing.Code,
		"confirm_url":       h.consoleBase(r) + remoteConfirmPagePrefix + d.ID,
		"expires_at":        rfc3339(d.CodeExpiresAt),
		"server_public_key": protocol.EncodeKey(h.Remote.ServerPublicKey()),
	})
}

// handleRemotePairing is the pairing's status: the CLI polls it with its
// device key (RM-012) and the confirmation page reads it with a session.
// Somebody else's pairing is absent (RM-011).
func (h *Handler) handleRemotePairing(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	d, err := h.Remote.Pairing(r.Context(), actor.Principal.ID, r.PathValue("id"))
	if err != nil {
		h.remoteError(w, r, "read remote pairing", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"pairing": h.pairingView(r.Context(), actor, d, actor.Session != nil),
	})
}

type confirmRemotePairingRequest struct {
	Code     string `json:"code"`
	Password string `json:"password"`
}

// handleConfirmRemotePairing is RM-011: the owner, at a browser, proves it is
// them again and types the code the CLI printed. The re-authentication comes
// first, so a wrong password never costs one of the code's attempts.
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
	d, err := h.Remote.Pairing(r.Context(), actor.Principal.ID, id)
	if err != nil {
		h.remoteError(w, r, "confirm remote pairing", err)
		return
	}
	p := actor.Principal
	failed := func(reason string, extra map[string]interface{}) {
		detail := map[string]interface{}{"device_id": d.ID, "reason": reason}
		for k, v := range extra {
			detail[k] = v
		}
		h.auditAction(r.Context(), actor, p, auditRemotePairingFailure, detail)
	}
	if h.needsPassword(p) {
		if req.Password == "" {
			failed("wrong_password", nil)
			srverrors.WriteJSON(w, r, http.StatusForbidden, codeWrongPassword,
				"type this account's password to confirm the pairing")
			return
		}
		addr, _ := h.clientInfo(r)
		// The login form's throttled path (ID-022): a stolen session must
		// not become a way to guess the password at full speed.
		if _, err := h.Local.Authenticate(r.Context(), p.Subject, req.Password, addr); err != nil {
			failed(loginFailureReason(err), nil)
			switch {
			case errors.Is(err, identity.ErrUnavailable):
				srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
			case errors.Is(err, identity.ErrRateLimited):
				srverrors.WriteWithRetry(w, r, http.StatusTooManyRequests, srverrors.CodeRateLimited, "",
					strconv.Itoa(identity.RetryAfterSeconds(err)))
			default:
				srverrors.WriteJSON(w, r, http.StatusForbidden, codeWrongPassword,
					"the password is not correct")
			}
			return
		}
	} else if !h.sessionFresh(actor) {
		failed("reauth_required", nil)
		srverrors.WriteJSON(w, r, http.StatusForbidden, codeReauthRequired,
			"sign out and sign in again, then confirm within 10 minutes")
		return
	}

	confirmed, err := h.Remote.ConfirmPairing(r.Context(), p.ID, id, req.Code)
	var mismatch *identity.RemoteCodeMismatchError
	switch {
	case errors.As(err, &mismatch):
		failed("bad_code", map[string]interface{}{"attempts_left": mismatch.Remaining})
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"error":         codeBadCode,
			"code":          http.StatusBadRequest,
			"message":       "that code does not match the one qalum remote on printed",
			"attempts_left": mismatch.Remaining,
		})
		return
	case errors.Is(err, identity.ErrRemotePairingExpired):
		failed("expired", nil)
		h.remoteError(w, r, "confirm remote pairing", err)
		return
	case err != nil:
		h.remoteError(w, r, "confirm remote pairing", err)
		return
	}
	h.auditAction(r.Context(), actor, p, auditRemotePaired, map[string]interface{}{
		"device_id": confirmed.ID, "device_key_id": confirmed.DeviceKeyID,
		"hostname": confirmed.Hostname, "pairing_version": confirmed.PairingVersion,
	})
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"pairing": h.pairingView(r.Context(), actor, confirmed, true),
	})
}

// --- the owner's devices ---

// handleMyRemoteDevices lists the caller's paired devices, with what this node
// knows of each (RM-060). A device that is online and synced here carries its
// connection list; any other shows when it was last seen (RM-032).
func (h *Handler) handleMyRemoteDevices(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	all, err := h.Remote.Devices(r.Context(), actor.Principal.ID)
	if err != nil {
		h.internal(w, r, "list remote devices", err)
		return
	}
	allowed := false
	if elig, err := h.Remote.Eligibility(r.Context(), actor.Principal.ID); err == nil {
		allowed = elig.Allowed()
	}
	out := make([]remoteDeviceView, 0, len(all))
	for _, d := range all {
		// A pairing in progress has its own page; the list is the devices.
		if d.Status != identity.RemoteActive && d.Status != identity.RemoteRevoked {
			continue
		}
		v := remoteDeviceView{
			ID: d.ID, Hostname: d.Hostname, Status: string(d.Status),
			LastSeenAt: rfc3339Opt(d.LastSeenAt), CreatedAt: rfc3339(d.CreatedAt),
			DeviceKey:   remoteDeviceKeyView{ID: d.DeviceKeyID},
			Connections: []remoteConnectionView{},
		}
		if h.Keys != nil {
			if k, err := h.Keys.DeviceKeyByID(r.Context(), d.DeviceKeyID); err == nil {
				v.DeviceKey.Label, v.DeviceKey.Hostname, v.DeviceKey.Fingerprint = k.Label, k.Hostname, k.Fingerprint()
			}
		}
		if h.RemoteHub != nil && d.Status == identity.RemoteActive {
			st := h.RemoteHub.State(d.ID)
			v.Online, v.Synced = st.Online, st.Online && st.Synced
			if st.Online {
				// CN-052: the channel is this node's, and the device can only be
				// operated from here.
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
	writeJSON(w, http.StatusOK, map[string]interface{}{"devices": out, "allowed": allowed})
}

// handleRevokeMyRemoteDevice is the owner ending one of their pairings
// (RM-013). The device's channel closes now; to use Remote again it pairs
// again.
func (h *Handler) handleRevokeMyRemoteDevice(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	d, changed, err := h.Remote.RevokeDevice(r.Context(), actor.Principal.ID, r.PathValue("id"),
		identity.RemoteReasonRevokedByOwner)
	if err != nil {
		h.remoteError(w, r, "revoke remote device", err)
		return
	}
	if !changed {
		writeJSON(w, http.StatusOK, map[string]interface{}{"revoked": d.ID, "already": true})
		return
	}
	h.auditRemoteRevoked(r.Context(), actor, []*identity.RemoteDevice{d}, identity.RemoteReasonRevokedByOwner)
	writeJSON(w, http.StatusOK, map[string]interface{}{"revoked": d.ID})
}

// --- operations (RM-040..RM-043, RM-061) ---

type remoteOpenRequest struct {
	OpID          string `json:"op_id"`
	ConfigVersion string `json:"config_version"`
}

type remoteCloseRequest struct {
	OpID       string `json:"op_id"`
	InstanceID string `json:"instance_id"`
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
	h.remoteOperate(w, r, actor, identity.RemoteCommand{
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
	h.remoteOperate(w, r, actor, identity.RemoteCommand{
		Action: protocol.RemoteClose, OpID: req.OpID, InstanceID: req.InstanceID,
	})
}

// --- changing a device's connections (RM-080..RM-082) ---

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

// remoteSettingsOK refuses settings missing or past the protocol's bounds.
// Whether they make a connection is the device's to judge (RM-081).
func remoteSettingsOK(w http.ResponseWriter, r *http.Request, s *protocol.RemoteSettings) bool {
	if s == nil || protocol.ValidateRemoteSettings(*s) != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"settings are required: a name of 1 to 128 characters, and no field longer than the protocol allows")
		return false
	}
	return true
}

func remoteVersionOK(w http.ResponseWriter, r *http.Request, v string) bool {
	if v == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"config_version is required: it is the version of the connection the page showed")
		return false
	}
	return true
}

func (h *Handler) handleRemoteCreate(w http.ResponseWriter, r *http.Request, actor *Actor) {
	var req remoteCreateRequest
	if !decodeBody(w, r, &req) || !remoteSettingsOK(w, r, req.Settings) {
		return
	}
	h.remoteOperate(w, r, actor, identity.RemoteCommand{
		Action: protocol.RemoteCreate, OpID: req.OpID, Settings: req.Settings,
	})
}

func (h *Handler) handleRemoteUpdate(w http.ResponseWriter, r *http.Request, actor *Actor) {
	var req remoteUpdateRequest
	if !decodeBody(w, r, &req) || !remoteVersionOK(w, r, req.ConfigVersion) || !remoteSettingsOK(w, r, req.Settings) {
		return
	}
	h.remoteOperate(w, r, actor, identity.RemoteCommand{
		Action: protocol.RemoteUpdate, OpID: req.OpID, ConfigVersion: req.ConfigVersion, Settings: req.Settings,
	})
}

func (h *Handler) handleRemoteDelete(w http.ResponseWriter, r *http.Request, actor *Actor) {
	var req remoteDeleteRequest
	if !decodeBody(w, r, &req) || !remoteVersionOK(w, r, req.ConfigVersion) {
		return
	}
	h.remoteOperate(w, r, actor, identity.RemoteCommand{
		Action: protocol.RemoteDelete, OpID: req.OpID, ConfigVersion: req.ConfigVersion,
	})
}

// remoteOperate sends one open or close (RM-040), after re-checking
// everything RM-061 lists on this request: the device is the caller's, the
// pairing and the account still allow it, and -- in the hub, against the
// channel that will carry the command -- the device is online and synced and
// the connection is the one the page showed. It then waits up to RemoteWait
// for the device's result: 200 with it, or 202 with the operation pending.
func (h *Handler) remoteOperate(w http.ResponseWriter, r *http.Request, actor *Actor, cmd identity.RemoteCommand) {
	if h.remoteMissing(w, r) {
		return
	}
	if !opIDPattern.MatchString(cmd.OpID) {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"op_id must be 1 to 64 letters, digits, dots, colons, dashes or underscores")
		return
	}
	// A create names no connection: the device adds one under the name in
	// its settings.
	cmd.ConnectionID = r.PathValue("cid")
	if cmd.Action != protocol.RemoteCreate && (cmd.ConnectionID == "" || len(cmd.ConnectionID) > protocol.RemoteMaxIDLen) {
		badParam(w, r, "cid", "not a connection id")
		return
	}
	d, err := h.Remote.Pairing(r.Context(), actor.Principal.ID, r.PathValue("id"))
	if err != nil {
		h.remoteError(w, r, "remote operation", err)
		return
	}
	cmd.DeviceID, cmd.OwnerID, cmd.OperatorID = d.ID, d.PrincipalID, actor.Principal.ID
	refused := func(status int, code srverrors.ErrorCode, msg string) {
		detail := map[string]interface{}{
			"owner_id": d.PrincipalID, "device_id": d.ID, "connection_id": cmd.ConnectionID,
			"action": cmd.Action, "op_id": cmd.OpID, "result": "refused", "code": string(code),
		}
		if cmd.Settings != nil {
			detail["connection_name"] = cmd.Settings.Name
		}
		h.auditAction(r.Context(), actor, &identity.Principal{ID: d.PrincipalID}, auditRemoteCommand, detail)
		srverrors.WriteJSON(w, r, status, code, msg)
	}
	if err := h.Remote.ValidateRemote(r.Context(), d.ID, d.PairingVersion); err != nil {
		switch {
		case errors.Is(err, identity.ErrRemoteNotAllowed):
			refused(http.StatusForbidden, codeRemoteNotAllowed, "Remote is not allowed for this account")
		case errors.Is(err, identity.ErrRemotePairingRevoked), errors.Is(err, identity.ErrRemoteDeviceKeyRevoked):
			refused(http.StatusConflict, codeDeviceOffline, "this device's pairing is no longer active")
		default:
			h.internal(w, r, "remote operation", err)
		}
		return
	}
	if h.RemoteHub == nil {
		refused(http.StatusConflict, codeDeviceOffline, "the device is not online on this node")
		return
	}
	op, err := h.RemoteHub.Command(r.Context(), cmd)
	switch {
	case errors.Is(err, identity.ErrRemoteOffline):
		refused(http.StatusConflict, codeDeviceOffline,
			"the device is not online on this node (node "+h.NodeID+")")
		return
	case errors.Is(err, identity.ErrRemoteNotSynced):
		refused(http.StatusConflict, codeDeviceNotSynced,
			"the device has not reported its connections yet; wait for it to sync")
		return
	case errors.Is(err, identity.ErrRemoteConnectionChanged):
		refused(http.StatusConflict, codeConnectionChanged, "the connection has changed; refresh")
		return
	case errors.Is(err, identity.ErrRemoteBusy):
		refused(http.StatusTooManyRequests, codeRemoteBusy,
			"the device already has too many commands waiting; try again shortly")
		return
	case errors.Is(err, identity.ErrRemoteOpConflict):
		refused(http.StatusConflict, srverrors.CodeConflict, "that op_id was used for a different operation")
		return
	case errors.Is(err, identity.ErrRemoteManageDisabled):
		refused(http.StatusConflict, codeManageDisabled,
			"the device does not let this server change its connections; its owner runs qalum remote manage on there")
		return
	case errors.Is(err, identity.ErrRemoteConnectionExists):
		refused(http.StatusConflict, codeConnectionExists, "the device already has a connection of that name")
		return
	case errors.Is(err, identity.ErrRemoteNotEditable):
		refused(http.StatusBadRequest, srverrors.CodeBadRequest,
			"only connections of the user config can be changed remotely")
		return
	case err != nil:
		h.internal(w, r, "remote operation", err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), h.remoteWait())
	defer cancel()
	if settled, ok := h.RemoteHub.Await(ctx, op.DeviceID, op.OpID); ok {
		op = settled
	}
	h.writeRemoteOp(w, op)
}

// handleRemoteOp reads an operation's result (RM-043): 200 once it has one,
// 202 while it is pending. An operation is the owner's, on a device that is
// the caller's; anything else is absent.
func (h *Handler) handleRemoteOp(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	d, err := h.Remote.Pairing(r.Context(), actor.Principal.ID, r.PathValue("id"))
	if err != nil {
		h.remoteError(w, r, "read remote operation", err)
		return
	}
	var op *identity.RemoteOp
	ok := false
	if h.RemoteHub != nil {
		op, ok = h.RemoteHub.Op(d.ID, r.PathValue("op_id"))
	}
	if !ok || op.OwnerID != actor.Principal.ID {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"this node does not remember that operation")
		return
	}
	h.writeRemoteOp(w, op)
}

func (h *Handler) writeRemoteOp(w http.ResponseWriter, op *identity.RemoteOp) {
	status := http.StatusOK
	if op.State == identity.RemoteOpPending {
		status = http.StatusAccepted
	}
	writeJSON(w, status, map[string]interface{}{"op": viewOfRemoteOp(op)})
}

// RecordRemoteOp writes the remote_command record of an operation that has an
// outcome (RM-070), with the operator and the owner apart. The hub calls it
// when the device reports, or when the operation becomes unknown; a refused
// request is recorded where it is refused.
func (h *Handler) RecordRemoteOp(op identity.RemoteOp) {
	if h.Sessions == nil || h.Sessions.audit == nil {
		return
	}
	detail := map[string]interface{}{
		"actor_id":      op.OperatorID,
		"owner_id":      op.OwnerID,
		"self":          op.OperatorID == op.OwnerID,
		"device_id":     op.DeviceID,
		"connection_id": op.ConnectionID,
		"action":        op.Action,
		"op_id":         op.OpID,
		"result":        string(op.State),
		"at":            time.Now().UTC().Format(time.RFC3339),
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
	if err := h.Sessions.audit.Record(context.Background(), op.OwnerID, "", auditRemoteCommand, detail); err != nil {
		h.logger().Error("remote operation not audited", "op_id", op.OpID, "error", err)
	}
}

// --- administration (RM-060, RM-063) ---

type remotePolicyRequest struct {
	Default string `json:"default"`
}

func (h *Handler) handleRemotePolicy(w http.ResponseWriter, r *http.Request, _ *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	def, err := h.Remote.Default(r.Context())
	if err != nil {
		h.internal(w, r, "read remote policy", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"default": string(def)})
}

// handleSetRemotePolicy changes the system default. Every account that follows
// it takes the new value now (RM-001), and turning it to deny revokes their
// pairings (RM-002).
func (h *Handler) handleSetRemotePolicy(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	var req remotePolicyRequest
	if !decodeBody(w, r, &req) {
		return
	}
	v, ok := identity.ParseRemoteDefault(req.Default)
	if !ok {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			`default must be "allow" or "deny"`)
		return
	}
	prev, revoked, err := h.Remote.SetDefault(r.Context(), v, actor.Principal.ID)
	if err != nil {
		h.internal(w, r, "set remote policy", err)
		return
	}
	h.auditAction(r.Context(), actor, nil, auditRemotePolicyChanged, map[string]interface{}{
		"from": string(prev), "to": string(v), "revoked_pairings": len(revoked),
	})
	h.auditRemoteRevoked(r.Context(), actor, revoked, identity.RemoteReasonNotAllowed)
	writeJSON(w, http.StatusOK, map[string]interface{}{"default": string(v), "revoked_pairings": len(revoked)})
}

// handleRemoteUsers pages every account with its Remote setting and the
// result (RM-060), so an administrator sees who follows the default and who
// overrides it.
func (h *Handler) handleRemoteUsers(w http.ResponseWriter, r *http.Request, _ *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	if h.Directory == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	page, err := h.Directory.ListPrincipals(r.Context(), identity.PrincipalFilter{Cursor: req.cursor, Limit: req.limit})
	if err != nil {
		if errors.Is(err, identity.ErrInvalidCursor) {
			badCursor(w, r)
			return
		}
		h.internal(w, r, "list remote users", err)
		return
	}
	ids := make([]string, 0, len(page.Principals))
	for _, p := range page.Principals {
		ids = append(ids, p.ID)
	}
	def, elig, err := h.Remote.EligibilityOf(r.Context(), ids...)
	if err != nil {
		h.internal(w, r, "list remote users", err)
		return
	}
	provider := h.providerNamer(r.Context())
	users := make([]remoteUserView, 0, len(page.Principals))
	for _, p := range page.Principals {
		e, ok := elig[p.ID]
		if !ok {
			// Deleted between the two reads; the next page load will not
			// show it.
			continue
		}
		users = append(users, remoteUserView{
			Principal: h.viewWithRolesNamed(r.Context(), p, provider),
			Access:    string(e.Access), Effective: string(e.Effective), Source: e.Source,
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"default": string(def), "users": users, "next_cursor": page.NextCursor,
	})
}

type remoteAccessRequest struct {
	Access string `json:"access"`
}

// handleSetRemoteAccess sets one account's own Remote setting; a result of
// deny revokes its pairings (RM-002).
func (h *Handler) handleSetRemoteAccess(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	var req remoteAccessRequest
	if !decodeBody(w, r, &req) {
		return
	}
	v, ok := identity.ParseRemoteAccess(req.Access)
	if !ok {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			`access must be "follow", "allow" or "deny"`)
		return
	}
	prev, now, revoked, err := h.Remote.SetAccess(r.Context(), p.ID, v)
	if err != nil {
		h.remoteError(w, r, "set remote access", err)
		return
	}
	h.auditAction(r.Context(), actor, p, auditRemoteAccessChanged, map[string]interface{}{
		"from": string(prev), "to": string(v), "effective": string(now.Effective),
		"revoked_pairings": len(revoked),
	})
	h.auditRemoteRevoked(r.Context(), actor, revoked, identity.RemoteReasonNotAllowed)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"principal_id": p.ID, "access": string(now.Access), "effective": string(now.Effective),
		"revoked_pairings": len(revoked),
	})
}

// handleAdminRemoteDevices pages every pairing, optionally only those not seen
// since a time, which is how an administrator finds the devices to clean up
// (PLAN: 配對清理).
func (h *Handler) handleAdminRemoteDevices(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	req, ok := listParams(w, r, "seen_before")
	if !ok {
		return
	}
	f := identity.RemoteDeviceFilter{Cursor: req.cursor, Limit: req.limit}
	if raw := r.URL.Query().Get("seen_before"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			badParam(w, r, "seen_before", "expected an RFC3339 timestamp")
			return
		}
		f.SeenBefore = t
	}
	page, err := h.Remote.ListDevices(r.Context(), f)
	if err != nil {
		if errors.Is(err, identity.ErrInvalidCursor) {
			badCursor(w, r)
			return
		}
		h.internal(w, r, "list remote devices", err)
		return
	}
	// CN-083: the whole deployment's devices are other people's detail.
	h.auditForeignRead(r.Context(), actor, "*", "remote_devices")
	names := map[string]string{}
	now := h.now()
	out := make([]adminRemoteDeviceView, 0, len(page.Devices))
	for _, d := range page.Devices {
		name, seen := names[d.PrincipalID]
		if !seen {
			if p, err := h.Sessions.principals.PrincipalByID(r.Context(), d.PrincipalID); err == nil {
				name = displayName(p)
			}
			names[d.PrincipalID] = name
		}
		v := adminRemoteDeviceView{
			ID: d.ID, PrincipalID: d.PrincipalID, PrincipalName: name, Hostname: d.Hostname,
			Status: string(d.StatusAt(now)), LastSeenAt: rfc3339Opt(d.LastSeenAt), CreatedAt: rfc3339(d.CreatedAt),
		}
		if h.RemoteHub != nil && d.Status == identity.RemoteActive {
			v.Online = h.RemoteHub.State(d.ID).Online
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"devices": out, "next_cursor": page.NextCursor})
}

// handleDeleteRemoteDevice revokes and deletes a device (RM-060): its channel
// closes now, and it has to pair again.
func (h *Handler) handleDeleteRemoteDevice(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.remoteMissing(w, r) {
		return
	}
	d, err := h.Remote.DeleteDevice(r.Context(), r.PathValue("id"))
	if err != nil {
		h.remoteError(w, r, "delete remote device", err)
		return
	}
	h.auditAction(r.Context(), actor, &identity.Principal{ID: d.PrincipalID}, auditRemoteDeviceDeleted,
		map[string]interface{}{
			"device_id": d.ID, "owner_id": d.PrincipalID, "hostname": d.Hostname,
			"status": string(d.StatusAt(h.now())),
		})
	writeJSON(w, http.StatusOK, map[string]interface{}{"deleted": d.ID})
}

// --- revocation from elsewhere (RM-002, RM-013) ---

// auditRemoteRevoked records each pairing a change revoked, against its owner,
// so the owner's trail says why their device stopped answering.
func (h *Handler) auditRemoteRevoked(ctx context.Context, actor *Actor, devices []*identity.RemoteDevice, reason string) {
	for _, d := range devices {
		h.auditAction(ctx, actor, &identity.Principal{ID: d.PrincipalID}, auditRemotePairingRevoked,
			map[string]interface{}{
				"device_id": d.ID, "owner_id": d.PrincipalID, "hostname": d.Hostname, "reason": reason,
			})
	}
}

// revokeRemoteOf ends a principal's pairings when the account is suspended or
// deleted (RM-002). A failure is logged and does not stop the suspension: the
// channel's own re-validation refuses the account from its next ping.
func (h *Handler) revokeRemoteOf(ctx context.Context, actor *Actor, principalID, reason string) int {
	if h.Remote == nil {
		return 0
	}
	revoked, err := h.Remote.RevokeAllOf(ctx, principalID, reason)
	if err != nil {
		h.logger().ErrorContext(ctx, "remote pairings not revoked", "principal_id", principalID,
			"reason", reason, "error", err)
		return 0
	}
	h.auditRemoteRevoked(ctx, actor, revoked, reason)
	return len(revoked)
}

// revokeRemoteForKey ends the pairing a device key started, when that key is
// revoked (RM-013).
func (h *Handler) revokeRemoteForKey(ctx context.Context, actor *Actor, keyID string) {
	if h.Remote == nil {
		return
	}
	revoked, err := h.Remote.RevokeForDeviceKey(ctx, keyID)
	if err != nil {
		h.logger().ErrorContext(ctx, "remote pairing not revoked with its device key", "device_key_id", keyID, "error", err)
		return
	}
	h.auditRemoteRevoked(ctx, actor, revoked, identity.RemoteReasonDeviceKeyRevoked)
}
