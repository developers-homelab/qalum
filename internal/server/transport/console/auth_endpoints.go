package console

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"

	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/trust"
)

const (
	// Auth API paths mounted strictly on the Control Host.
	PathDeviceMethods   = "/v1/auth/device/methods"
	PathDeviceRegister  = "/v1/auth/devicekey/register"
	PathDevicePoll      = "/v1/auth/devicekey/poll"
	PathDeviceConfirm   = "/v1/auth/devicekey/confirm"
	PathDeviceChallenge = "/v1/auth/devicekey/challenge"

	maxAuthBody = 8 << 10
	maxHostname = 253
)

// AuthEndpoints serves /v1/auth/* (CD-004 method discovery + AUTH-010..030
// out-of-band device-key enrollment, polling, confirmation, and challenge).
type AuthEndpoints struct {
	Access  accesscontracts.AccessService
	Trust   *trust.Resolver
	BaseURL string
	Logger  *slog.Logger
}

// Handler returns the http.Handler mounted at /v1/auth/ on the Control Host.
func (a *AuthEndpoints) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(PathDeviceMethods, a.handleMethods)
	mux.HandleFunc(PathDeviceRegister, a.handleRegister)
	mux.HandleFunc(PathDevicePoll, a.handlePoll)
	mux.HandleFunc(PathDeviceConfirm, a.handleConfirm)
	mux.HandleFunc(PathDeviceChallenge, a.handleChallenge)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}

func decodeAuthBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAuthBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "could not read the request body")
		return false
	}
	return true
}

func (a *AuthEndpoints) logger() *slog.Logger {
	if a.Logger != nil {
		return a.Logger
	}
	return slog.Default()
}

func (a *AuthEndpoints) clientInfo(r *http.Request) (string, bool) {
	if a.Trust == nil {
		return r.RemoteAddr, false
	}
	info := a.Trust.Resolve(r)
	return info.ClientIP, info.ClientIPTrusted
}

func (a *AuthEndpoints) handleMethods(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest, "this endpoint accepts GET")
		return
	}
	localAccounts := false
	providers := []map[string]string{}
	if a.Access != nil {
		localAccounts = a.Access.LocalAccountsEnabled()
		if list, err := a.Access.ListOIDCProviders(r.Context()); err == nil {
			for _, p := range list {
				if !p.Active || !p.Enabled {
					continue
				}
				label := p.DisplayName
				if label == "" {
					label = p.ID
				}
				providers = append(providers, map[string]string{"id": p.ID, "label": label})
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"local_accounts": localAccounts,
		"providers":      providers,
	})
}

type registerDeviceRequest struct {
	PublicKey string `json:"public_key"`
	Hostname  string `json:"hostname,omitempty"`
	Label     string `json:"label,omitempty"`
}

func (a *AuthEndpoints) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest, "this endpoint accepts POST")
		return
	}
	if a.Access == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	var req registerDeviceRequest
	if !decodeAuthBody(w, r, &req) {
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
	addr, trusted := a.clientInfo(r)
	enr, err := a.Access.StartDeviceEnrollment(r.Context(), accesscontracts.StartDeviceEnrollmentRequest{
		PublicKey:             pub,
		Hostname:              req.Hostname,
		Label:                 req.Label,
		RegisteredFrom:        addr,
		RegisteredFromTrusted: trusted,
	})
	if err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		case errors.Is(err, accesscontracts.ErrConflict):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
		case errors.Is(err, accesscontracts.ErrUnavailable):
			srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
		default:
			a.logger().ErrorContext(r.Context(), "open device key registration", "error", err)
			srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal, "could not open a registration")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"handle":                enr.Handle,
		"login_url":             a.loginURL(r, enr.Handle),
		"fingerprint":           enr.Fingerprint,
		"poll_interval_seconds": enr.PollIntervalSeconds,
		"expires_in_seconds":    enr.ExpiresInSeconds,
	})
}

type pollDeviceRequest struct {
	Handle string `json:"handle"`
}

func (a *AuthEndpoints) handlePoll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest, "this endpoint accepts POST")
		return
	}
	if a.Access == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	var req pollDeviceRequest
	if !decodeAuthBody(w, r, &req) {
		return
	}
	req.Handle = strings.TrimSpace(req.Handle)
	if req.Handle == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "handle is required")
		return
	}
	enr, err := a.Access.PollDeviceEnrollment(r.Context(), req.Handle)
	if err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrNotFound):
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such registration")
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		case errors.Is(err, accesscontracts.ErrConflict):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
		case errors.Is(err, accesscontracts.ErrUnavailable):
			srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
		default:
			a.logger().ErrorContext(r.Context(), "poll device key registration", "error", err)
			srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal, "could not read the registration")
		}
		return
	}
	resp := map[string]any{
		"status": enr.Status,
	}
	if enr.KeyID != "" {
		resp["key_id"] = enr.KeyID
	}
	if enr.Status == "pending" || enr.Status == "awaiting_confirmation" {
		if enr.PollIntervalSeconds > 0 {
			resp["poll_interval_seconds"] = enr.PollIntervalSeconds
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

type confirmDeviceRequest struct {
	Handle string `json:"handle"`
	Code   string `json:"code"`
}

func (a *AuthEndpoints) handleConfirm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest, "this endpoint accepts POST")
		return
	}
	if a.Access == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	var req confirmDeviceRequest
	if !decodeAuthBody(w, r, &req) {
		return
	}
	req.Handle = strings.TrimSpace(req.Handle)
	req.Code = strings.TrimSpace(req.Code)
	if req.Handle == "" || req.Code == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "handle and code are required")
		return
	}
	res, err := a.Access.ConfirmDeviceEnrollment(r.Context(), req.Handle, req.Code)
	var mismatch *accesscontracts.InvalidConfirmCodeError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]any{
			"status": res.Status,
			"key_id": res.KeyID,
		})
	case errors.As(err, &mismatch):
		msg := "that confirmation code does not match"
		if mismatch.AttemptsLeft == 0 {
			msg = "that confirmation code does not match, and no attempts are left; the login was rejected"
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":         srverrors.CodeBadRequest,
			"code":          http.StatusBadRequest,
			"message":       msg,
			"attempts_left": mismatch.AttemptsLeft,
		})
	case errors.Is(err, accesscontracts.ErrInvalid):
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
	case errors.Is(err, accesscontracts.ErrNotFound):
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such registration")
	case errors.Is(err, accesscontracts.ErrConflict):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, "this login cannot be confirmed right now; run qalum login again")
	case errors.Is(err, accesscontracts.ErrUnavailable):
		srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
	default:
		a.logger().ErrorContext(r.Context(), "confirm device key registration", "error", err)
		srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal, "could not confirm the registration")
	}
}

type challengeDeviceRequest struct {
	KeyID string `json:"key_id"`
}

func (a *AuthEndpoints) handleChallenge(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest, "this endpoint accepts POST")
		return
	}
	if a.Access == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	var req challengeDeviceRequest
	if !decodeAuthBody(w, r, &req) {
		return
	}
	ch, err := a.Access.IssueDeviceChallenge(r.Context(), req.KeyID)
	if err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		case errors.Is(err, accesscontracts.ErrConflict):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
		case errors.Is(err, accesscontracts.ErrUnavailable):
			srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
		case errors.Is(err, accesscontracts.ErrNotFound), errors.Is(err, accesscontracts.ErrCredentialRevoked):
			srverrors.WriteJSON(w, r, http.StatusUnauthorized, srverrors.CodeUnauthorized,
				"this device key is not registered or has been revoked; run qalum login again")
		default:
			a.logger().ErrorContext(r.Context(), "issue device key challenge", "error", err)
			srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal, "could not issue a challenge")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"challenge":          ch.Challenge,
		"expires_in_seconds": ch.ExpiresInSeconds,
	})
}

func (a *AuthEndpoints) loginURL(r *http.Request, handle string) string {
	base := PublicBase(strings.TrimRight(a.BaseURL, "/"), r)
	if base == "" {
		scheme := "https"
		if r.TLS == nil {
			scheme = "http"
		}
		base = scheme + "://" + r.Host
	}
	return base + "/console/devices/approve?handle=" + url.QueryEscape(handle)
}

// PublicBase returns base with the request's non-default port appended when base
// has no explicit port and its hostname matches r.Host.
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

// DecodePublicKey decodes a 32-byte Ed25519 public key in standard or URL base64
// (padded or unpadded).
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
