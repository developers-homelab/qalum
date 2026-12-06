package console

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// token.go issues and verifies the two credentials a console session carries:
// a signed access token (CN-011) and an opaque refresh token (CN-013).
//
// go-jose is already a dependency of the OIDC path, so verification here uses a
// library that pins the accepted algorithm rather than a hand-rolled parser
// that has to remember to (alg confusion is the classic way that goes wrong).

// Audience is the fixed `aud` of a console access token. CN-002 turns on this
// value: a tunnel credential cannot be presented here, and a console token
// presented at /connect is not a credential at all.
const Audience = "qalum-console"

// signingAlg is the only algorithm issued or accepted. HS256 is right for a
// single issuer that is also the only verifier; an asymmetric key would matter
// only if something other than this server had to verify.
const signingAlg = jose.HS256

// refreshTokenBytes is the entropy of an opaque refresh token. CN-013 requires
// at least 256 bits.
const refreshTokenBytes = 32

// TokenIssuer mints and verifies access tokens.
type TokenIssuer struct {
	key    []byte
	kid    string
	issuer string
	ttl    time.Duration
	// ttlSource, when set, is read for every token.
	ttlSource func() time.Duration
	now       func() time.Time
}

// AccessClaims is what an access token asserts. Deliberately no admin flag and
// no status: CN-011 keeps authority out of the token, and CN-012 reads it from
// the store instead.
type AccessClaims struct {
	jwt.Claims
	SessionID string `json:"sid"`
}

// NewTokenIssuer builds an issuer over a persisted key (CN-017). The key id is
// derived from the key itself, so a rotated key produces a different `kid`
// without anything having to track a counter.
func NewTokenIssuer(key []byte, issuer string, ttl time.Duration, now func() time.Time) (*TokenIssuer, error) {
	if len(key) < 32 {
		return nil, fmt.Errorf("console: signing key is %d bytes, want at least 32", len(key))
	}
	if issuer == "" {
		return nil, fmt.Errorf("console: token issuer has no issuer name")
	}
	if ttl <= 0 {
		return nil, fmt.Errorf("console: access token ttl is %s, want positive", ttl)
	}
	if now == nil {
		now = time.Now
	}
	sum := sha256.Sum256(key)
	return &TokenIssuer{
		key:    key,
		kid:    hex.EncodeToString(sum[:8]),
		issuer: issuer,
		ttl:    ttl,
		now:    now,
	}, nil
}

// TTL reports the access token lifetime, so the HTTP layer can report
// expires_in without recomputing it.
func (t *TokenIssuer) TTL() time.Duration {
	if t.ttlSource != nil {
		if d := t.ttlSource(); d > 0 {
			return d
		}
	}
	return t.ttl
}

// SetTTLSource makes the lifetime of tokens issued from now on come from f,
// an administrator's setting (DESIGN.qalum-settings.md). A non-positive
// answer keeps the lifetime the issuer was built with.
func (t *TokenIssuer) SetTTLSource(f func() time.Duration) { t.ttlSource = f }

// Issue signs an access token for principalID within session sessionID.
func (t *TokenIssuer) Issue(principalID, sessionID string) (string, error) {
	if principalID == "" || sessionID == "" {
		return "", fmt.Errorf("console: access token needs a principal and a session")
	}
	sig, err := jose.NewSigner(
		jose.SigningKey{Algorithm: signingAlg, Key: t.key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", t.kid),
	)
	if err != nil {
		return "", fmt.Errorf("console: signer: %w", err)
	}
	issued := t.now().UTC()
	jti, err := randomID()
	if err != nil {
		return "", err
	}
	claims := AccessClaims{
		Claims: jwt.Claims{
			Issuer:   t.issuer,
			Subject:  principalID,
			Audience: jwt.Audience{Audience},
			ID:       jti,
			IssuedAt: jwt.NewNumericDate(issued),
			Expiry:   jwt.NewNumericDate(issued.Add(t.TTL())),
		},
		SessionID: sessionID,
	}
	raw, err := jwt.Signed(sig).Claims(claims).Serialize()
	if err != nil {
		return "", fmt.Errorf("console: sign access token: %w", err)
	}
	return raw, nil
}

// Verify checks the signature, audience, issuer and expiry, and returns the
// claims. It reports ErrInvalidToken for every failure: a caller that could
// tell "expired" from "wrong signature" would be an oracle, and the answer in
// both cases is to refresh or log in.
//
// Leeway is zero. The default one minute would make a five-minute token last
// six, and the signer and the verifier are the same process, so there is no
// clock skew to absorb.
func (t *TokenIssuer) Verify(raw string) (*AccessClaims, error) {
	if raw == "" {
		return nil, ErrInvalidToken
	}
	tok, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{signingAlg})
	if err != nil {
		return nil, ErrInvalidToken
	}
	var claims AccessClaims
	if err := tok.Claims(t.key, &claims); err != nil {
		return nil, ErrInvalidToken
	}
	if err := claims.ValidateWithLeeway(jwt.Expected{
		Issuer:      t.issuer,
		AnyAudience: jwt.Audience{Audience},
		Time:        t.now().UTC(),
	}, 0); err != nil {
		return nil, ErrInvalidToken
	}
	if claims.Subject == "" || claims.SessionID == "" {
		return nil, ErrInvalidToken
	}
	return &claims, nil
}

// newRefreshToken returns an opaque token and the hash to persist (CN-013).
// The token is returned once, to the browser; only the hash is stored.
func newRefreshToken() (token, hash string, err error) {
	b := make([]byte, refreshTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("console: generate refresh token: %w", err)
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, HashRefreshToken(token), nil
}

// HashRefreshToken is the one place the stored form is computed, so a lookup
// and an insert cannot disagree about it.
func HashRefreshToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// randomID returns an opaque 128-bit identifier for a session, refresh row, or
// jti.
func randomID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("console: generate id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}
