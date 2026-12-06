package devicekey

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/developers-homelab/qalum/internal/cli/i18n"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
	qrcode "github.com/skip2/go-qrcode"
)

// login.go is the client half of AUTH-010..AUTH-015.
//
//	1. produce or reuse a key pair
//	2. open a registration, getting a login URL and a polling handle
//	3. open the browser AND print the URL
//	4. poll until approved, rejected or expired
//
// It is not RFC 8628. There is no user code, and nothing is typed. The URL
// names this one pending key, which is what makes it correct to open on
// another machine: the user is authorising the key the URL carries, not the
// browser they happen to be sitting at (AUTH-012). Completion is detected by
// polling and never by a localhost callback, because in the case that matters
// -- an SSH session -- the browser is somewhere the callback cannot reach
// (AUTH-013).

// Endpoints, matching internal/server/devicekey.
const (
	pathRegister  = "/v1/auth/devicekey/register"
	pathPoll      = "/v1/auth/devicekey/poll"
	pathChallenge = "/v1/auth/devicekey/challenge"
	pathConfirm   = "/v1/auth/devicekey/confirm"
	// consoleAPI is where a signed request goes (AUTH-100).
	consoleAPI = "/v1/console/"
)

// Registration is what the server said when the key was offered.
type Registration struct {
	Handle          string `json:"handle"`
	LoginURL        string `json:"login_url"`
	Fingerprint     string `json:"fingerprint"`
	PollIntervalSec int    `json:"poll_interval_seconds"`
	ExpiresInSec    int    `json:"expires_in_seconds"`
}

// PollResult is one poll.
type PollResult struct {
	Status          string `json:"status"`
	KeyID           string `json:"key_id"`
	PollIntervalSec int    `json:"poll_interval_seconds"`
}

// Errors the caller distinguishes, because the recovery differs.
var (
	ErrRejected = errors.New("devicekey: the registration was rejected")
	ErrExpired  = errors.New("devicekey: the registration expired; run login again")
	// ErrConfirmationRequired: the account that approved asks for the code
	// it was shown to be typed here (AUTH-026). Not a failure -- the next
	// step is Confirm.
	ErrConfirmationRequired = errors.New("devicekey: the approval waits for a confirmation code")
	// ErrFailed: the approval was accepted and the server could not write
	// the key. This attempt is over.
	ErrFailed = errors.New("devicekey: the server could not finish the registration")
	// ErrGone: the server no longer has this registration at all -- it
	// restarted with its login state in memory, or the registration lapsed.
	// Running login again is the only way on.
	ErrGone = errors.New("devicekey: the server no longer has this registration")
)

// maxRetryWait caps how long a poll waits between attempts while the server
// is unreachable or answering 503. Short enough that a restarted server is
// noticed promptly, long enough not to hammer one that is struggling.
const maxRetryWait = 30 * time.Second

// ConfirmMismatchError is a wrong confirmation code. At zero attempts left
// the server has rejected the registration.
type ConfirmMismatchError struct{ AttemptsLeft int }

func (e *ConfirmMismatchError) Error() string {
	return fmt.Sprintf("devicekey: the confirmation code does not match; attempts left: %d", e.AttemptsLeft)
}

// Client talks to one server.
type Client struct {
	HTTP *http.Client
	Host string
	// Open opens a URL in the user's browser. Nil skips it; the URL is
	// printed either way (AUTH-012), so a machine with no browser is not a
	// dead end.
	Open func(url string) error
	// Out is where the URL is printed. Nil uses stderr, so that `--json`
	// output on stdout stays a single document.
	Out io.Writer
	// QR also draws the URL as a QR code under it (CD-110), for a terminal
	// seen through a remote desktop: the URL cannot be copied out of it, and
	// a phone can read it off the screen.
	QR bool
}

func (c *Client) out() io.Writer {
	if c.Out != nil {
		return c.Out
	}
	return os.Stderr
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) url(path string) string {
	base := strings.TrimRight(c.Host, "/")
	if !strings.Contains(base, "://") {
		base = "https://" + base
	}
	return base + path
}

// Register offers this machine's public key and returns what the server said.
func (c *Client) Register(ctx context.Context, key *Key, hostname, label string) (*Registration, error) {
	body, err := json.Marshal(map[string]string{
		"public_key": key.PublicKey,
		"hostname":   hostname,
		"label":      label,
	})
	if err != nil {
		return nil, err
	}
	var reg Registration
	if err := c.post(ctx, pathRegister, body, &reg); err != nil {
		return nil, err
	}
	if reg.Handle == "" {
		return nil, errors.New("devicekey: the server returned no handle")
	}
	return &reg, nil
}

// Announce prints the login URL and opens a browser at it.
//
// Printing is not a fallback for a failed open: AUTH-012 makes it the primary
// path, because the person who has to approve may be at a different machine
// entirely and copying the URL is how they get there.
func (c *Client) Announce(reg *Registration) {
	fmt.Fprintf(c.out(), "\n%s\n\n    %s\n\n", i18n.T("login.announce.open"), reg.LoginURL)
	if c.QR {
		// The URL above is printed either way, so a code that cannot be
		// drawn costs this login nothing but a line saying so.
		if code, err := qrText(reg.LoginURL); err != nil {
			fmt.Fprintf(c.out(), "(%s)\n\n", i18n.T("login.announce.qrFailed", "Err", err.Error()))
		} else {
			fmt.Fprintf(c.out(), "%s\n", code)
		}
	}
	if reg.Fingerprint != "" {
		fmt.Fprintf(c.out(), "%s\n\n", i18n.T("login.announce.fingerprint", "Fingerprint", reg.Fingerprint))
	}
	if c.Open != nil {
		if err := c.Open(reg.LoginURL); err != nil {
			fmt.Fprintf(c.out(), "(%s)\n", i18n.T("login.announce.noBrowser", "Err", err.Error()))
		}
	}
}

// qrText draws s as a QR code in text: half-block characters, two rows of
// modules to a line, quiet zone included. Light modules are the drawn glyphs
// and dark ones are left blank, which reads right on a terminal with a dark
// background -- the default of Windows Terminal, PowerShell and most others.
func qrText(s string) (string, error) {
	q, err := qrcode.New(s, qrcode.Medium)
	if err != nil {
		return "", err
	}
	return q.ToSmallString(false), nil
}

// Poll waits until the registration is decided, and returns the key id.
func (c *Client) Poll(ctx context.Context, reg *Registration) (string, error) {
	interval := time.Duration(reg.PollIntervalSec) * time.Second
	if interval <= 0 {
		interval = 2 * time.Second
	}
	deadline := time.Now().Add(time.Duration(reg.ExpiresInSec) * time.Second)
	if reg.ExpiresInSec <= 0 {
		deadline = time.Now().Add(10 * time.Minute)
	}

	body, err := json.Marshal(map[string]string{"handle": reg.Handle})
	if err != nil {
		return "", err
	}
	retryWait, warned := interval, false
	for {
		var res PollResult
		if err := c.post(ctx, pathPoll, body, &res); err != nil {
			if !Transient(err) {
				return "", pollError(err)
			}
			// The server is restarting, or cannot reach its cache: neither
			// is an answer about this login, so it is waited out -- up to
			// the registration's own deadline -- rather than given up on.
			if !warned {
				fmt.Fprintf(c.out(), "%s\n", i18n.T("login.poll.retrying", "Err", err.Error()))
				warned = true
			}
			if time.Now().After(deadline) {
				return "", ErrExpired
			}
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(retryWait):
			}
			if retryWait *= 2; retryWait > maxRetryWait {
				retryWait = maxRetryWait
			}
			continue
		}
		retryWait = interval
		switch res.Status {
		case "approved":
			if res.KeyID == "" {
				return "", errors.New("devicekey: the server approved without naming a key")
			}
			return res.KeyID, nil
		case "rejected":
			return "", ErrRejected
		case "expired":
			return "", ErrExpired
		case "failed":
			return "", ErrFailed
		case "awaiting_confirmation":
			return "", ErrConfirmationRequired
		}
		// The server restates the interval on every poll, so a deployment
		// under load can widen it mid-flow without a client release.
		if res.PollIntervalSec > 0 {
			interval = time.Duration(res.PollIntervalSec) * time.Second
		}
		if time.Now().After(deadline) {
			return "", ErrExpired
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(interval):
		}
	}
}

// pollError turns a refused poll into what it means for the login. A 404 is
// the registration being gone, which has its own advice.
func pollError(err error) error {
	var re *ResponseError
	if errors.As(err, &re) && re.Status == http.StatusNotFound {
		return ErrGone
	}
	return err
}

// Status polls once and reports where the registration stands, in the terms
// Poll ends with: ErrRejected, ErrExpired, ErrFailed, ErrGone, or nil while it
// is still waiting (for approval or for its confirmation code) -- including
// when the server could not be asked just now, which the next look retries.
func (c *Client) Status(ctx context.Context, reg *Registration) error {
	body, err := json.Marshal(map[string]string{"handle": reg.Handle})
	if err != nil {
		return err
	}
	var res PollResult
	if err := c.post(ctx, pathPoll, body, &res); err != nil {
		if Transient(err) {
			return nil
		}
		return pollError(err)
	}
	switch res.Status {
	case "rejected":
		return ErrRejected
	case "expired":
		return ErrExpired
	case "failed":
		return ErrFailed
	}
	return nil
}

// Confirm sends the confirmation code the approver was shown (AUTH-026) and
// returns the key id. A wrong code is a *ConfirmMismatchError.
func (c *Client) Confirm(ctx context.Context, reg *Registration, code string) (string, error) {
	body, err := json.Marshal(map[string]string{"handle": reg.Handle, "code": code})
	if err != nil {
		return "", err
	}
	status, raw, err := c.do(ctx, http.MethodPost, c.url(pathConfirm), body, nil)
	if err != nil {
		return "", err
	}
	if status == http.StatusBadRequest {
		var mismatch struct {
			AttemptsLeft *int `json:"attempts_left"`
		}
		if json.Unmarshal(raw, &mismatch) == nil && mismatch.AttemptsLeft != nil {
			return "", &ConfirmMismatchError{AttemptsLeft: *mismatch.AttemptsLeft}
		}
	}
	if status/100 != 2 {
		return "", errorFromResponse(statusLine(status), raw)
	}
	var res PollResult
	if err := json.Unmarshal(raw, &res); err != nil || res.KeyID == "" {
		return "", errors.New("devicekey: the server confirmed without naming a key")
	}
	return res.KeyID, nil
}

// Account is who a device key acts for, as the server reports it.
type Account struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name,omitempty"`
	// Name is what the person signs in as: the username of a local account,
	// or the verified email of an external one.
	Name string `json:"name,omitempty"`
}

// String renders the account for a person. The part nobody but the server can
// choose comes first -- the username of a local account, a verified email, or
// failing both the account id -- and the display name after it in brackets.
// The display name can come from an IdP's `name` claim, so whoever owns the
// account picks it: shown alone it could read "alice@corp.example" for an
// account that is not Alice's. Control and bidirectional-formatting
// characters are dropped from it, so it cannot hide or reorder what follows.
func (a *Account) String() string {
	id := a.Name
	if id == "" {
		id = a.ID
	}
	display := printable(a.DisplayName)
	if display == "" || display == id {
		return id
	}
	return fmt.Sprintf("%s (%s)", id, display)
}

// printable drops control characters (terminal escapes) and format
// characters (bidi overrides) from server-supplied text.
func printable(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s))
}

// WhoAmI asks the server which account key acts for. It is a signed request
// (AUTH-100), so it proves the machine holds the key: the account is not
// handed to whoever has the login URL.
func (c *Client) WhoAmI(ctx context.Context, key *Key) (*Account, error) {
	_, priv, err := key.Pair()
	if err != nil {
		return nil, err
	}
	status, raw, err := c.SignedRequest(ctx, http.MethodGet, "me", nil, nil, key.KeyID, priv)
	if err != nil {
		return nil, err
	}
	if status/100 != 2 {
		return nil, errorFromResponse(statusLine(status), raw)
	}
	var me struct {
		Principal struct {
			ID          string `json:"id"`
			Issuer      string `json:"issuer"`
			Subject     string `json:"subject"`
			DisplayName string `json:"display_name"`
			Email       string `json:"email"`
		} `json:"principal"`
	}
	if err := json.Unmarshal(raw, &me); err != nil || me.Principal.ID == "" {
		return nil, errors.New("devicekey: the server did not say which account this is")
	}
	acct := &Account{ID: me.Principal.ID, DisplayName: me.Principal.DisplayName}
	switch {
	case me.Principal.Issuer == "local":
		acct.Name = printable(me.Principal.Subject)
	case me.Principal.Email != "":
		// /me sends the email only when the IdP verified it.
		acct.Name = printable(me.Principal.Email)
	}
	return acct, nil
}

// Revoke revokes key on the server with a request signed by key itself, so it
// acts as the account the key belongs to -- which, for the key a login has
// just replaced, need not be the account this machine now acts for. The
// server closes the channels the key holds (ID-034). A key the server will not
// issue a challenge for, already revoked or unknown to it, is a
// *ChallengeError.
func (c *Client) Revoke(ctx context.Context, key *Key) error {
	_, priv, err := key.Pair()
	if err != nil {
		return err
	}
	status, raw, err := c.SignedRequest(ctx, http.MethodDelete, "me/devicekeys/"+url.PathEscape(key.KeyID), nil, nil, key.KeyID, priv)
	if err != nil {
		return err
	}
	if status/100 != 2 {
		return errorFromResponse(statusLine(status), raw)
	}
	return nil
}

// ChallengeError is a SignedRequest that never got as far as the request: the
// server would not issue a challenge for the key, which almost always means
// the key is unknown or revoked. Callers report it as an authentication
// failure, not as an unreachable server.
type ChallengeError struct{ Err error }

func (e *ChallengeError) Error() string { return e.Err.Error() }
func (e *ChallengeError) Unwrap() error { return e.Err }

// SignedRequest sends one request to the console API signed with a device key
// (AUTH-100, AUTH-101): a fresh challenge, a signature over this request, and
// the request. path is relative to /v1/console/. It returns the status and
// body; what a status means is the caller's to say.
func (c *Client) SignedRequest(
	ctx context.Context, method, path string, query url.Values, payload []byte,
	keyID string, priv ed25519.PrivateKey,
) (int, []byte, error) {
	status, _, raw, err := c.SignedRequestWithHeader(ctx, method, path, query, payload, keyID, priv)
	return status, raw, err
}

// SignedRequestWithHeader is SignedRequest for a caller that also reads the
// response headers: the audit export says in one whether another page
// follows, because its body is records and nothing else.
func (c *Client) SignedRequestWithHeader(
	ctx context.Context, method, path string, query url.Values, payload []byte,
	keyID string, priv ed25519.PrivateKey,
) (int, http.Header, []byte, error) {
	nonce, err := c.Challenge(ctx, keyID)
	if err != nil {
		return 0, nil, nil, &ChallengeError{Err: err}
	}
	target := c.url(consoleAPI + path)
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	return c.doWithHeader(ctx, method, target, payload, func(req *http.Request) {
		// The signature covers this request -- its method, target and body --
		// and the server it is addressed to, so it cannot be lifted onto
		// another request or relayed to another server.
		wire.SignRequest(req, payload, keyID, priv, nonce)
	})
}

// Challenge asks for a nonce to sign (AUTH-030).
func (c *Client) Challenge(ctx context.Context, keyID string) ([]byte, error) {
	body, err := json.Marshal(map[string]string{"key_id": keyID})
	if err != nil {
		return nil, err
	}
	var res struct {
		Challenge string `json:"challenge"`
	}
	if err := c.post(ctx, pathChallenge, body, &res); err != nil {
		return nil, err
	}
	nonce, err := base64.RawURLEncoding.DecodeString(res.Challenge)
	if err != nil {
		return nil, fmt.Errorf("devicekey: the challenge is not base64url: %w", err)
	}
	return nonce, nil
}

func (c *Client) post(ctx context.Context, path string, body []byte, out any) error {
	status, raw, err := c.do(ctx, http.MethodPost, c.url(path), body, nil)
	if err != nil {
		return err
	}
	if status/100 != 2 {
		return errorFromResponse(statusLine(status), raw)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("devicekey: %s: response is not JSON: %w", path, err)
	}
	return nil
}

// do sends one request and reads the answer. sign, when set, is applied to
// the request last, after every header that is not part of the signature.
func (c *Client) do(ctx context.Context, method, target string, body []byte, sign func(*http.Request)) (int, []byte, error) {
	status, _, raw, err := c.doWithHeader(ctx, method, target, body, sign)
	return status, raw, err
}

func (c *Client) doWithHeader(ctx context.Context, method, target string, body []byte, sign func(*http.Request)) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if sign != nil {
		sign(req)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("devicekey: %s: %w", req.URL.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	return resp.StatusCode, resp.Header, raw, nil
}

func statusLine(status int) string { return fmt.Sprintf("%d %s", status, http.StatusText(status)) }

// ResponseError is a non-2xx answer: the sentence the server wrote for the
// user, and the status, which is what callers decide by.
type ResponseError struct {
	Status  int
	Message string
}

func (e *ResponseError) Error() string { return e.Message }

// Transient reports whether err is worth waiting out: the server was not
// reached, or said it could not answer for now (502, 503, 504). A 4xx is an
// answer, and asking again gets the same one.
func Transient(err error) bool {
	if err == nil {
		return false
	}
	var re *ResponseError
	if errors.As(err, &re) {
		switch re.Status {
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return false
	}
	// Not an answer at all: the request never got one (connection refused or
	// reset mid-restart). Cancellation is the caller's own doing and is not
	// waited out.
	var ue *url.Error
	return errors.As(err, &ue) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// errorFromResponse turns the server's error envelope into the sentence it
// contains.
//
// It used to be the whole envelope, wrapped: an internal path, the Go error
// chain, then `{"error":"unauthorized","code":401,"request_id":"…","message":
// "this device key is not registered or has been revoked; run qalum login
// again"}`. The one sentence written for the user was the hardest part of that
// line to find, and it was already parsed and in hand.
//
// The status line is the fallback for a body that is not an envelope, because
// something has to be said and a bare status beats an empty error.
func errorFromResponse(status string, raw []byte) error {
	code := 0
	_, _ = fmt.Sscanf(status, "%d", &code)
	var env struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err == nil {
		if msg := strings.TrimSpace(env.Message); msg != "" {
			return &ResponseError{Status: code, Message: msg}
		}
		if c := strings.TrimSpace(env.Error); c != "" {
			return &ResponseError{Status: code, Message: fmt.Sprintf("%s (%s)", status, c)}
		}
	}
	if body := strings.TrimSpace(string(raw)); body != "" && len(body) <= 200 {
		return &ResponseError{Status: code, Message: fmt.Sprintf("%s: %s", status, body)}
	}
	return &ResponseError{Status: code, Message: status}
}
