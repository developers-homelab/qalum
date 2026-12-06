// Package devicekey serves the two endpoints a CLI needs before it holds any
// credential at all: register a public key, then poll until somebody with an
// account approves it (AUTH-010..AUTH-015).
//
// It replaces the RFC 8628 device authorization grant. There is no user code,
// no page to type one into, and no localhost callback -- the CLI polls a
// handle, which is what makes the flow work when the browser is on a different
// machine from the one being authorised (AUTH-013).
package devicekey

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/developers-homelab/qalum/internal/identity"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
)

// maxBody bounds a registration request. It carries a 32-byte public key and
// two short strings; anything larger is not one of those.
const maxBody = 8 << 10

// maxHostname bounds the label a client may put on its own row in somebody's
// console. It is displayed to a human who is deciding whether to approve, so
// it must not be able to push the rest of the page off the screen.
const maxHostname = 253

// Handler serves the registration endpoints.
type Handler struct {
	Service *identity.DeviceLoginService
	// Tunnel issues the challenge a device key signs to open a control
	// channel (AUTH-030). Nil leaves the challenge endpoint answering 404,
	// which is the honest answer for a deployment that has not wired it.
	Tunnel *identity.TunnelAuthService
	// Client resolves where a request came from. Nil records the peer
	// address as it arrived, untrusted.
	Client ClientResolver
	// Audit records the key a confirmation code finished (AUTH-027). Nil
	// records nothing.
	Audit AuditRecorder
	// BaseURL is the console's external address. The login URL printed by the
	// CLI is built from it, so it has to be the address a browser can reach --
	// which is not necessarily the address the request arrived on.
	BaseURL string
	Logger  *slog.Logger
}

// AuditRecorder is the audit trail (§13), as much of it as this handler uses.
type AuditRecorder interface {
	Record(ctx context.Context, principalID, credentialID, eventType string, detail map[string]interface{}) error
}

// auditDeviceKeyApproved is the console's event for a key coming into being,
// so the trail reads the same whichever step finished the login.
const auditDeviceKeyApproved = "device_key_approved"

// auditConfirmationExhausted: every attempt at an approver's confirmation
// code was wrong, and the login was rejected (AUTH-026).
const auditConfirmationExhausted = "device_key_confirmation_exhausted"

// ClientResolver resolves a request's client address and says whether it came
// from a trusted hop. It is the console's resolver, so the address recorded
// here and the address of the person approving are comparable.
type ClientResolver interface {
	ClientInfo(r *http.Request) (addr string, trusted bool)
}

func (h *Handler) clientInfo(r *http.Request) (string, bool) {
	if h.Client == nil {
		return r.RemoteAddr, false
	}
	return h.Client.ClientInfo(r)
}

// Paths. They are new rather than a reuse of /v1/auth/device, so that a client
// built for the old device-code flow gets a clean 404 on a path that no longer
// exists instead of a shape mismatch on one that does.
const (
	PathRegister  = "/v1/auth/devicekey/register"
	PathPoll      = "/v1/auth/devicekey/poll"
	PathChallenge = "/v1/auth/devicekey/challenge"
	// PathConfirm takes the confirmation code an account that asks for one
	// was shown when it approved (AUTH-026).
	PathConfirm = "/v1/auth/devicekey/confirm"
)

// Register mounts the endpoints on a mux.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc(PathRegister, h.handleRegister)
	mux.HandleFunc(PathPoll, h.handlePoll)
	mux.HandleFunc(PathChallenge, h.handleChallenge)
	mux.HandleFunc(PathConfirm, h.handleConfirm)
}

type registerRequest struct {
	// PublicKey is base64 (standard or URL alphabet, padded or not) of the
	// 32-byte Ed25519 public key.
	PublicKey string `json:"public_key"`
	Hostname  string `json:"hostname,omitempty"`
	Label     string `json:"label,omitempty"`
}

type registerResponse struct {
	Handle string `json:"handle"`
	// LoginURL is printed by the CLI as well as opened (AUTH-012). It names
	// this one pending key, so it authorises the machine it was printed on
	// wherever it is opened.
	LoginURL        string `json:"login_url"`
	Fingerprint     string `json:"fingerprint"`
	PollIntervalSec int    `json:"poll_interval_seconds"`
	ExpiresInSec    int    `json:"expires_in_seconds"`
}

func (h *Handler) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest,
			"this endpoint accepts POST")
		return
	}
	var req registerRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&req); err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"could not read the request body")
		return
	}
	pub, err := DecodePublicKey(req.PublicKey)
	if err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		return
	}
	if len(req.Hostname) > maxHostname || len(req.Label) > maxHostname {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"hostname and label must each be at most 253 characters")
		return
	}

	addr, trusted := h.clientInfo(r)
	reg, err := h.Service.Register(r.Context(), identity.RegistrationRequest{
		PublicKey: pub, Hostname: req.Hostname, Label: req.Label,
		ClientAddress: addr, ClientAddressTrusted: trusted,
	})
	if err != nil {
		if errors.Is(err, identity.ErrUnavailable) {
			// A full store or an unreachable cache: the server's state, at
			// Warn -- under a flood this is one line per refused request.
			h.logger().WarnContext(r.Context(), "device key registration refused", "error", err)
			srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
			return
		}
		h.logger().ErrorContext(r.Context(), "open device key registration", "error", err)
		srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal,
			"could not open a registration")
		return
	}

	writeJSON(w, http.StatusOK, registerResponse{
		Handle:          reg.Handle,
		LoginURL:        h.loginURL(r, reg.Handle),
		Fingerprint:     identity.Fingerprint(pub),
		PollIntervalSec: int(h.Service.Interval().Seconds()),
		ExpiresInSec:    int(reg.ExpiresAt.Sub(reg.CreatedAt).Seconds()),
	})
}

type pollRequest struct {
	Handle string `json:"handle"`
}

type pollResponse struct {
	Status string `json:"status"`
	// KeyID is set once the registration is approved. It is what the client
	// stores alongside its private key and presents at the control channel.
	KeyID string `json:"key_id,omitempty"`
	// PollIntervalSec is repeated on every poll so a deployment under load can
	// widen the interval mid-flow.
	PollIntervalSec int `json:"poll_interval_seconds,omitempty"`
}

func (h *Handler) handlePoll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest,
			"this endpoint accepts POST")
		return
	}
	var req pollRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&req); err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"could not read the request body")
		return
	}

	reg, err := h.Service.Poll(r.Context(), req.Handle)
	if err != nil {
		if errors.Is(err, identity.ErrNotFound) {
			// 404 and not 400: a handle that never existed and one that was
			// cleaned up are the same thing to the client, and both mean
			// "start again".
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
				"no such registration")
			return
		}
		h.logger().ErrorContext(r.Context(), "poll device key registration", "error", err)
		if errors.Is(err, identity.ErrUnavailable) {
			srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
			return
		}
		srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal,
			"could not read the registration")
		return
	}

	status := reg.Status
	if status == identity.RegistrationApproving {
		// The key is being written; to the client that is still waiting.
		status = identity.RegistrationPending
	}
	resp := pollResponse{Status: string(status), KeyID: reg.DeviceKeyID}
	if status == identity.RegistrationPending || status == identity.RegistrationAwaitingConfirmation {
		resp.PollIntervalSec = int(h.Service.Interval().Seconds())
	}
	writeJSON(w, http.StatusOK, resp)
}

type confirmRequest struct {
	Handle string `json:"handle"`
	Code   string `json:"code"`
}

// confirmMismatch is the body of a wrong code. It is the shared error shape
// with one more field, because the CLI says how many tries are left.
type confirmMismatch struct {
	Error        srverrors.ErrorCode `json:"error"`
	Status       int                 `json:"code"`
	Message      string              `json:"message"`
	AttemptsLeft int                 `json:"attempts_left"`
}

// handleConfirm is the last step of a login approved by an account that asks
// for a confirmation code (AUTH-026). Like poll it takes no credential -- the
// handle is the only one the CLI has -- and a wrong code costs one of a few
// attempts, after which the registration is rejected.
func (h *Handler) handleConfirm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest,
			"this endpoint accepts POST")
		return
	}
	var req confirmRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&req); err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"could not read the request body")
		return
	}
	key, err := h.Service.Confirm(r.Context(), req.Handle, req.Code)
	var mismatch *identity.ConfirmationMismatchError
	switch {
	case err == nil:
		// The approval was recorded when the code was issued; this is the
		// key it became, which is what the trail has to name (AUTH-027).
		if h.Audit != nil {
			if aerr := h.Audit.Record(r.Context(), key.PrincipalID, key.ID, auditDeviceKeyApproved, map[string]interface{}{
				"device_key_id":           key.ID,
				"fingerprint":             key.Fingerprint(),
				"hostname":                key.Hostname,
				"registered_from":         key.RegisteredFrom,
				"registered_from_trusted": key.RegisteredFromTrusted,
				"confirmed_with_code":     true,
			}); aerr != nil {
				h.logger().ErrorContext(r.Context(), "device key approval not audited", "error", aerr)
			}
		}
		writeJSON(w, http.StatusOK, pollResponse{Status: string(identity.RegistrationApproved), KeyID: key.ID})
	case errors.As(err, &mismatch):
		msg := "that confirmation code does not match"
		if mismatch.Remaining == 0 {
			msg = "that confirmation code does not match, and no attempts are left; the login was rejected"
			// Somebody ran out of guesses at a code that only the approver
			// was shown: worth a line in the approver's trail.
			if h.Audit != nil {
				if aerr := h.Audit.Record(r.Context(), mismatch.Approver, "", auditConfirmationExhausted, map[string]interface{}{
					"fingerprint": mismatch.Fingerprint,
				}); aerr != nil {
					h.logger().ErrorContext(r.Context(), "confirmation exhaustion not audited", "error", aerr)
				}
			}
		}
		writeJSON(w, http.StatusBadRequest, confirmMismatch{
			Error: srverrors.CodeBadRequest, Status: http.StatusBadRequest,
			Message: msg, AttemptsLeft: mismatch.Remaining,
		})
	case errors.Is(err, identity.ErrNotFound):
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such registration")
	case errors.Is(err, identity.ErrRegistrationExpired):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"this login has expired; run qalum login again")
	case errors.Is(err, identity.ErrNotAwaitingConfirmation):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"this login has not been approved yet, so there is no code to confirm")
	case errors.Is(err, identity.ErrRegistrationDecided), errors.Is(err, identity.ErrAlreadyExists):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"this login has already ended; run qalum login again")
	case errors.Is(err, identity.ErrUnavailable):
		h.logger().ErrorContext(r.Context(), "confirm device key registration", "error", err)
		srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
	default:
		h.logger().ErrorContext(r.Context(), "confirm device key registration", "error", err)
		srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal,
			"could not confirm the registration")
	}
}

// loginURL builds the address the CLI prints and opens. The handle rides in
// the query string, which is what makes the URL specific to this one pending
// key (AUTH-012).
func (h *Handler) loginURL(r *http.Request, handle string) string {
	base := PublicBase(strings.TrimRight(h.BaseURL, "/"), r)
	if base == "" {
		scheme := "https"
		if r.TLS == nil {
			scheme = "http"
		}
		base = scheme + "://" + r.Host
	}
	// A path, not a fragment. The console router is history-mode
	// (createWebHistory), so `/console/#/devices/approve` reaches the app as
	// `/console/` -- the tunnels page -- and the handle in the fragment is
	// read by nobody. AUTH-012 exists so this URL can be pasted into a
	// browser; it has to arrive somewhere.
	return base + "/console/devices/approve?handle=" + url.QueryEscape(handle)
}

// PublicBase is base -- the external address built from control.host -- with
// the port the request arrived on, when base names no port of its own. A
// Control Host is a name without a port (the routing compares names), so a
// server reached on a non-default port used to print a login URL and send an
// OIDC callback address that led to the default port instead.
//
// Only the port is taken from the request; the name stays the configured one,
// so a forged Host header cannot point a URL anywhere else -- and the routing
// layer has already refused any request whose name is not the Control Host.
// A default port (80 for http, 443 for https) is left out, so the address an
// IdP was registered with does not change.
func PublicBase(base string, r *http.Request) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.Port() != "" {
		return base
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || port == "" || !strings.EqualFold(host, u.Hostname()) {
		return base
	}
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		return base
	}
	u.Host = net.JoinHostPort(u.Hostname(), port)
	return strings.TrimRight(u.String(), "/")
}

// DecodePublicKey accepts the encodings a client might reasonably send: the
// standard and URL base64 alphabets, with or without padding. Being liberal
// here costs nothing, and being strict would turn a working key into an
// unexplainable rejection.
func DecodePublicKey(s string) (ed25519.PublicKey, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("public_key is required")
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	} {
		if raw, err := enc.DecodeString(s); err == nil {
			if len(raw) != ed25519.PublicKeySize {
				return nil, errors.New("public_key must be a 32-byte Ed25519 public key")
			}
			return ed25519.PublicKey(raw), nil
		}
	}
	return nil, errors.New("public_key is not valid base64")
}

func (h *Handler) logger() *slog.Logger {
	if h.Logger != nil {
		return h.Logger
	}
	return slog.Default()
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// --- the challenge a device key signs to open a control channel (AUTH-030) ---

type challengeRequest struct {
	KeyID string `json:"key_id"`
}

type challengeResponse struct {
	// Challenge is the nonce, base64url without padding. The client signs
	// the message identity.ChallengeMessage builds from it and its key id,
	// and presents all three on the upgrade request.
	Challenge    string `json:"challenge"`
	ExpiresInSec int    `json:"expires_in_seconds"`
}

func (h *Handler) handleChallenge(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest,
			"this endpoint accepts POST")
		return
	}
	if h.Tunnel == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	var req challengeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&req); err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"could not read the request body")
		return
	}

	nonce, ttl, err := h.Tunnel.IssueChallenge(r.Context(), req.KeyID)
	if err != nil {
		// An unknown key and a revoked one get the same answer. Telling them
		// apart would let an unauthenticated caller enumerate which key ids
		// are registered, and the client has the same thing to do either way:
		// log in again.
		if errors.Is(err, identity.ErrNotFound) || errors.Is(err, identity.ErrRevoked) {
			srverrors.WriteJSON(w, r, http.StatusUnauthorized, srverrors.CodeUnauthorized,
				"this device key is not registered or has been revoked; run qalum login again")
			return
		}
		h.logger().ErrorContext(r.Context(), "issue device key challenge", "error", err)
		if errors.Is(err, identity.ErrUnavailable) {
			srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
			return
		}
		srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal,
			"could not issue a challenge")
		return
	}

	writeJSON(w, http.StatusOK, challengeResponse{
		Challenge:    base64.RawURLEncoding.EncodeToString(nonce),
		ExpiresInSec: int(ttl.Seconds()),
	})
}
