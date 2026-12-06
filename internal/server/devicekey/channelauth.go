package devicekey

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// channelauth.go authenticates the control channel upgrade with one of the two
// credentials of AUTH-001, and with nothing else.
//
// A password cannot open a channel. Neither can a console session: it
// authenticates a browser tab for minutes, a tunnel credential authorises a
// machine for days, and CN-002 keeps them apart. Nor can a `pth_` token of the
// model AUTH-001 replaced: a bearer token that is not an API key is refused.

// ChannelAuthenticator implements server.Authenticator.
type ChannelAuthenticator struct {
	Tunnel *identity.TunnelAuthService
}

// AuthenticateControlChannel resolves the credential presented on the upgrade
// request.
//
// The order matters only in that each branch is chosen by the shape of what
// was presented, never by trying one and falling through to another: a failed
// device-key signature must not then be tried as an API key, because that
// would turn a specific failure into a generic one and hide which credential
// the client actually has a problem with.
func (a *ChannelAuthenticator) AuthenticateControlChannel(
	ctx context.Context, r *http.Request,
) (*identity.Credential, error) {
	if keyID := r.Header.Get(protocol.HeaderDeviceKeyID); keyID != "" {
		return a.deviceKey(ctx, r, keyID)
	}

	token := bearer(r)
	if token == "" {
		return nil, identity.ErrNoCredential
	}
	if identity.LooksLikeAPIKey(token) && a.Tunnel != nil {
		return a.Tunnel.AuthenticateAPIKey(ctx, token)
	}
	return nil, identity.ErrInvalidToken
}

func (a *ChannelAuthenticator) deviceKey(
	ctx context.Context, r *http.Request, keyID string,
) (*identity.Credential, error) {
	if a.Tunnel == nil {
		return nil, identity.ErrInvalidToken
	}
	nonce, err := decodeHeader(r.Header.Get(protocol.HeaderChallenge))
	if err != nil {
		return nil, identity.ErrUnknownChallenge
	}
	sig, err := decodeHeader(r.Header.Get(protocol.HeaderSignature))
	if err != nil {
		return nil, identity.ErrBadSignature
	}
	return a.Tunnel.AuthenticateDeviceKey(ctx, keyID, nonce, sig)
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) < 7 || !strings.EqualFold(h[:7], "bearer ") {
		return ""
	}
	return strings.TrimSpace(h[7:])
}

// decodeHeader accepts base64url with or without padding. A client that pads
// and one that does not hold the same bytes, and rejecting either would turn a
// correct signature into an unexplainable failure.
func decodeHeader(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("devicekey: empty header")
	}
	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding} {
		if raw, err := enc.DecodeString(s); err == nil {
			return raw, nil
		}
	}
	return nil, errors.New("devicekey: header is not base64url")
}

// EncodeHeader is the client side of decodeHeader, here so both halves are
// defined together.
func EncodeHeader(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
