package console

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"strings"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// deviceauth.go lets `qalum admin` reach the management API with the
// credential the machine already holds (AUTH-100).
//
// MUST NOT invent a third credential for the administrative path. `gh`,
// `kubectl` and `docker` all use whatever the client has; management and
// ordinary operations share one credential and differ in authorisation, not in
// credential type.
//
// A device key is not a browser session, so it does not get one: there is no
// cookie, no refresh chain and no session row. The permissions come from the
// same role grants either way (AUTH-072), so an administrator gets the same
// answer from the CLI as from the console.

// DeviceAuthenticator resolves a signed request to the principal that signed
// it. It is the challenge the control channel runs (AUTH-030), signed over the
// request itself rather than over the nonce alone.
type DeviceAuthenticator interface {
	AuthenticateDeviceKeyRequest(ctx context.Context, keyID string, nonce, signature []byte,
		method, requestURI string, body []byte) (*identity.Credential, error)
}

// errSignedBodyTooLarge is returned for a signed request whose body is larger
// than any this API accepts. The body has to be read whole to check the
// signature over it, so it is bounded here rather than left to the handler.
var errSignedBodyTooLarge = headerError("console: signed request body is too large")

// deviceActor resolves the device-key headers on a request, or reports that
// there were none.
//
// A request that carries a session token is a browser and is resolved as one;
// this is only reached when there is no session, so the two paths cannot
// disagree about who a caller is.
//
// The signature covers the method, the request target exactly as it arrived,
// and the body, which is read here and put back for the handler. The device
// key that signed is returned with the principal: a Remote pairing is started
// by a device key and belongs to it (RM-010).
func (h *Handler) deviceActor(r *http.Request) (*identity.Principal, string, bool, error) {
	if h.DeviceAuth == nil || h.Admin == nil {
		return nil, "", false, nil
	}
	keyID := strings.TrimSpace(r.Header.Get(protocol.HeaderDeviceKeyID))
	if keyID == "" {
		return nil, "", false, nil
	}
	nonce, err := decodeB64(r.Header.Get(protocol.HeaderChallenge))
	if err != nil {
		return nil, "", true, identity.ErrUnknownChallenge
	}
	sig, err := decodeB64(r.Header.Get(protocol.HeaderSignature))
	if err != nil {
		return nil, "", true, identity.ErrBadSignature
	}

	body, err := readSignedBody(r)
	if err != nil {
		return nil, "", true, err
	}
	requestURI := r.RequestURI
	if requestURI == "" {
		requestURI = r.URL.RequestURI()
	}

	cred, err := h.DeviceAuth.AuthenticateDeviceKeyRequest(r.Context(), keyID, nonce, sig,
		r.Method, requestURI, body)
	if err != nil {
		return nil, "", true, err
	}
	p, err := h.Admin.PrincipalByID(r.Context(), cred.PrincipalID)
	if err != nil {
		return nil, "", true, err
	}
	return p, cred.ID, true, nil
}

// readSignedBody reads the whole body, bounded by the largest any handler
// accepts, and replaces it so the handler reads the same bytes.
func readSignedBody(r *http.Request) ([]byte, error) {
	if r.Body == nil || r.Body == http.NoBody {
		return nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWriteBody+1))
	_ = r.Body.Close()
	if err != nil {
		return nil, err
	}
	if len(body) > maxWriteBody {
		return nil, errSignedBodyTooLarge
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, nil
}

// decodeB64 accepts base64url with or without padding, matching what the
// control channel accepts: a client that pads and one that does not hold the
// same bytes.
func decodeB64(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errEmptyHeader
	}
	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding} {
		if raw, err := enc.DecodeString(s); err == nil {
			return raw, nil
		}
	}
	return nil, errEmptyHeader
}

type headerError string

func (e headerError) Error() string { return string(e) }

const errEmptyHeader = headerError("console: missing or malformed device-key header")
