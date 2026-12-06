package daemon

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/remote"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// RemotePairingEvent is one line of POST /remote/{server}/pairings. Only the
// approval URL/code and public device identity leave the daemon; private key
// generation, signing and persistence are entirely local.
type RemotePairingEvent struct {
	Type      string `json:"type"`
	URL       string `json:"url,omitempty"`
	Code      string `json:"code,omitempty"`
	DeviceID  string `json:"device_id,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
	Error     string `json:"error,omitempty"`
	ErrorCode string `json:"error_code,omitempty"`
}

// RemoteConnectionPermission describes one user-global saved connection.
// Allowed records policy; Available records whether its configured target is
// eligible. DNS and its current addresses are checked again on every open.
type RemoteConnectionPermission struct {
	Name            string `json:"name"`
	ServiceHost     string `json:"service_host"`
	ServicePort     int    `json:"service_port"`
	ServiceProtocol string `json:"service_protocol"`
	Allowed         bool   `json:"allowed"`
	Available       bool   `json:"available"`
	Reason          string `json:"reason,omitempty"`
}

type RemoteConnectionPermissionRequest struct {
	Allowed *bool `json:"allowed"`
}

const (
	ErrorPairingInProgress = "pairing_in_progress"
	ErrorInvalidCredential = "invalid_credential"
	ErrorRemoteTarget      = "remote_target_unavailable"
)

func remoteSavedServer(server string) (*config.State, config.ServerEntry, *APIError) {
	cfg, err := config.Load()
	if err != nil {
		return nil, config.ServerEntry{}, configError(err)
	}
	srv, ok := cfg.Servers[server]
	if !ok {
		return nil, config.ServerEntry{}, &APIError{StatusCode: http.StatusNotFound, Message: fmt.Sprintf("no server named %q in your qalum config", server), Code: ErrorServerNotFound, ExitCode: exitcode.UsageConfigError}
	}
	srv.Name = server
	return cfg, srv, nil
}

func remotePairKey(server string) (*devicekey.Key, ed25519.PrivateKey, *APIError) {
	key, err := devicekey.NewStore(credential.KeyDir()).Load(server)
	if err != nil {
		code := ErrorInvalidCredential
		if errors.Is(err, devicekey.ErrNoKey) {
			code = ErrorNoCredential
		}
		return nil, nil, &APIError{StatusCode: http.StatusUnprocessableEntity, Message: "this server has no usable saved device key; run qalum login", Code: code, ExitCode: exitcode.AuthFailed}
	}
	if key.KeyID == "" {
		return nil, nil, &APIError{StatusCode: http.StatusUnprocessableEntity, Message: "the saved device key is not approved; finish qalum login", Code: ErrorNotLoggedIn, ExitCode: exitcode.AuthFailed}
	}
	pub, priv, err := key.Pair()
	if err != nil || key.Server != server || !bytes.Equal(priv.Public().(ed25519.PublicKey), pub) {
		return nil, nil, &APIError{StatusCode: http.StatusUnprocessableEntity, Message: "the saved device key is unusable; run qalum login", Code: ErrorInvalidCredential, ExitCode: exitcode.AuthFailed}
	}
	return key, priv, nil
}

func validRemotePairing(keyDir, host, keyID string) (*remote.Pairing, bool) {
	p, err := remote.LoadPairing(keyDir, host)
	if err != nil || p.DeviceKeyID != keyID || p.PairingVersion <= 0 {
		return nil, false
	}
	_, _, err = p.Keys()
	return p, err == nil
}

func (d *Daemon) handleRemotePair(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if e := readBody(r, &empty); e != nil {
		writeError(w, e)
		return
	}
	d.credentialMu.RLock()
	defer d.credentialMu.RUnlock()
	_, srv, e := remoteSavedServer(r.PathValue("server"))
	if e != nil {
		writeError(w, e)
		return
	}
	key, priv, e := remotePairKey(srv.Name)
	if e != nil {
		writeError(w, e)
		return
	}
	audience := protocol.Audience(srv.Host)
	d.remote.mu.Lock()
	if d.remote.pairings[audience] {
		d.remote.mu.Unlock()
		writeError(w, &APIError{StatusCode: http.StatusConflict, Message: "a Remote pairing is already in progress for this server", Code: ErrorPairingInProgress, ExitCode: exitcode.UsageConfigError})
		return
	}
	d.remote.pairings[audience] = true
	d.remote.mu.Unlock()
	defer func() { d.remote.mu.Lock(); delete(d.remote.pairings, audience); d.remote.mu.Unlock() }()

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	s := startStream(w, http.StatusOK)
	if p, ok := validRemotePairing(credential.KeyDir(), srv.Host, key.KeyID); ok {
		_ = s.send(RemotePairingEvent{Type: "done", DeviceID: p.DeviceID})
		return
	}
	if err := d.runRemotePair(ctx, srv, key, priv, s.send); err != nil && r.Context().Err() == nil {
		code := "pairing_failed"
		var failure *remotePairFailure
		if errors.As(err, &failure) {
			code = failure.code
		}
		if errors.Is(err, context.DeadlineExceeded) {
			code = "expired"
		}
		_ = s.send(RemotePairingEvent{Type: "error", Error: err.Error(), ErrorCode: code})
	}
}

type remotePairFailure struct {
	code, message string
	retry         bool
}

func (e *remotePairFailure) Error() string { return e.message }

// remotePairRequest reuses exactly the CLI's devicekey.Client signed console
// protocol (AUTH-100) and relative endpoint paths. The CLI's localized terminal
// pairing flow remains unchanged; no second signing implementation is added.
func remotePairRequest(ctx context.Context, srv config.ServerEntry, keyID string, priv ed25519.PrivateKey, method, path string, body any) ([]byte, error) {
	var payload []byte
	var err error
	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	client := &devicekey.Client{HTTP: &http.Client{Timeout: 30 * time.Second}, Host: srv.Host}
	status, raw, err := client.SignedRequest(reqCtx, method, path, nil, payload, keyID, priv)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var challenge *devicekey.ChallengeError
		if errors.As(err, &challenge) && !devicekey.Transient(challenge.Err) {
			return nil, &remotePairFailure{code: "key_refused", message: "the server did not accept this device key; run qalum login"}
		}
		return nil, &remotePairFailure{code: "server_unreachable", message: "the server could not be reached for Remote pairing", retry: true}
	}
	if status/100 != 2 {
		code := "pairing_failed"
		if status == http.StatusUnauthorized {
			code = "key_refused"
		}
		if status == http.StatusForbidden {
			code = "permission_denied"
		}
		return nil, &remotePairFailure{code: code, message: fmt.Sprintf("the server refused Remote pairing (HTTP %d)", status), retry: status >= 500}
	}
	return raw, nil
}

// runRemotePair is `qalum remote on`'s pairing (remote.Pair), with the
// approval sent as an event rather than printed, and refused at the end if the
// saved server or device key changed while the owner was approving it.
func (d *Daemon) runRemotePair(ctx context.Context, srv config.ServerEntry, key *devicekey.Key, signingKey ed25519.PrivateKey, emit func(any) error) error {
	p, err := remote.Pair(ctx, remote.PairOptions{
		ServerHost: srv.Host, DeviceKeyID: key.KeyID, KeyDir: credential.KeyDir(),
		Request: func(ctx context.Context, method, path string, body any) ([]byte, error) {
			return remotePairRequest(ctx, srv, key.KeyID, signingKey, method, path, body)
		},
		Retryable: func(err error) bool {
			var failure *remotePairFailure
			return errors.As(err, &failure) && failure.retry
		},
		Poll: d.remote.pairPoll,
		Started: func(s remote.PairStart) error {
			return emit(RemotePairingEvent{Type: "approve", URL: s.ConfirmURL, Code: s.Code, DeviceID: s.DeviceID, ExpiresAt: s.ExpiresAt})
		},
		// A logout, replacement login or server edit while approval was open
		// must not bind a completed pairing to a superseded identity.
		Confirm: func() error {
			_, currentServer, e := remoteSavedServer(srv.Name)
			currentKey, _, keyError := remotePairKey(srv.Name)
			if e != nil || keyError != nil || currentServer.Host != srv.Host || currentKey.KeyID != key.KeyID || currentKey.PublicKey != key.PublicKey {
				return &remotePairFailure{code: "key_changed", message: "the saved server or device key changed during pairing; start again"}
			}
			return nil
		},
	})
	var pe *remote.PairError
	switch {
	case errors.As(err, &pe) && pe.Kind == remote.PairSave:
		return &remotePairFailure{code: "pairing_failed", message: "could not save the Remote pairing"}
	case errors.As(err, &pe):
		return &remotePairFailure{code: pe.Kind, message: pe.Error()}
	case err != nil:
		return err
	}
	d.watch.check()
	return emit(RemotePairingEvent{Type: "done", DeviceID: p.DeviceID})
}

func remotePermission(name string, c config.ConnectionEntry, allowed bool) RemoteConnectionPermission {
	p := RemoteConnectionPermission{Name: name, ServiceHost: remote.TargetHost(c), ServicePort: c.ServicePort, ServiceProtocol: c.ServiceProtocol, Allowed: allowed, Available: true}
	if p.ServiceProtocol == "" {
		p.ServiceProtocol = "http"
	}
	switch {
	case c.ServiceAuto:
		p.Available, p.Reason = false, "automatic ports cannot be operated remotely"
	case c.ServicePort < 1 || c.ServicePort > 65535:
		p.Available, p.Reason = false, "the service port is invalid"
	default:
		if ip := net.ParseIP(p.ServiceHost); ip != nil && remote.Forbidden(ip) {
			p.Available, p.Reason = false, "this destination is forbidden for Remote control (RM-052)"
		}
	}
	return p
}

func (d *Daemon) handleRemoteConnections(w http.ResponseWriter, r *http.Request) {
	at, e := readWhere(r)
	if e != nil {
		writeError(w, e)
		return
	}
	cfg, _, e := remoteSavedServer(r.PathValue("server"))
	if e != nil {
		writeError(w, e)
		return
	}
	f, err := remote.Load()
	if err != nil {
		writeError(w, configError(err))
		return
	}
	if at.scope == config.ScopeLocal {
		// What `remote status` lists for the local config here (RM-050):
		// allowed by hand, once, for every server.
		rows, e := localRemotePermissions(at.dir, f)
		if e != nil {
			writeError(w, e)
			return
		}
		respond(w, http.StatusOK, rows)
		return
	}
	// What `remote status` lists for the user config (remote.GlobalEntries).
	rows := make([]RemoteConnectionPermission, 0, len(cfg.Connections))
	for _, g := range remote.GlobalEntries(cfg, f, r.PathValue("server")) {
		rows = append(rows, remotePermission(g.Name, g.Connection, !g.Excluded))
	}
	respond(w, http.StatusOK, rows)
}

func (d *Daemon) handleRemoteConnectionSet(w http.ResponseWriter, r *http.Request) {
	var req RemoteConnectionPermissionRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	if req.Allowed == nil {
		writeError(w, badRequest(`the body must say {"allowed": true} or {"allowed": false}`))
		return
	}
	server, name := r.PathValue("server"), r.PathValue("name")
	at, e := readWhere(r)
	if e != nil {
		writeError(w, e)
		return
	}
	cfg, _, e := remoteSavedServer(server)
	if e != nil {
		writeError(w, e)
		return
	}
	if at.scope == config.ScopeLocal {
		d.setLocalRemotePermission(w, r, at.dir, name, *req.Allowed)
		return
	}
	c, ok := cfg.Connections[name]
	if !ok {
		writeError(w, &APIError{StatusCode: http.StatusNotFound, Message: "no user-global saved connection named " + name, Code: ErrorConnectionNotFound, ExitCode: exitcode.UsageConfigError})
		return
	}
	row := remotePermission(name, c, *req.Allowed)
	if *req.Allowed {
		if !row.Available {
			writeError(w, &APIError{StatusCode: http.StatusUnprocessableEntity, Message: row.Reason, Code: ErrorRemoteTarget, ExitCode: exitcode.UsageConfigError})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		ips, err := remote.Resolve(ctx, row.ServiceHost)
		cancel()
		if err == nil {
			err = remote.CheckForbidden(row.ServiceHost, ips)
		}
		if err != nil {
			writeError(w, &APIError{StatusCode: http.StatusUnprocessableEntity, Message: "the target is unavailable or forbidden for Remote control", Code: ErrorRemoteTarget, ExitCode: exitcode.UsageConfigError})
			return
		}
	}
	// What `remote allow|disallow --global` writes (remote.SetGlobalAllowed).
	d.remote.policyMu.Lock()
	_, err := remote.SetGlobalAllowed(name, server, *req.Allowed)
	d.remote.policyMu.Unlock()
	if err != nil {
		writeError(w, configError(err))
		return
	}
	d.watch.check()
	if !*req.Allowed {
		d.remote.closeRemoteTunnels(server, func(id string) bool { return id != remote.GlobalID(name) })
	}
	d.remote.changed()
	respond(w, http.StatusOK, row)
}
