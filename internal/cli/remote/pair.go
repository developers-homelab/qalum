package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"

	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

// pair.go is pairing this machine with a server (RM-010..RM-012), for `qalum
// remote on` and the daemon API's `POST /remote/{server}/pairings` alike: a new
// Remote key, offered with a request the device key signs; the owner confirms
// it in the console with the code the caller shows; then the pairing is kept
// beside the device key. The caller sends the signed requests (its own error
// classes travel through unchanged) and says what to show and when to stop.

// PairRequest sends one request to the server's console API, signed with the
// device key, and returns the answer's body. method and path are relative to
// the console API (`me/remote/pairings`).
type PairRequest func(ctx context.Context, method, path string, body any) ([]byte, error)

// PairStart is what the owner needs to confirm the pairing.
type PairStart struct {
	DeviceID   string
	Code       string
	ConfirmURL string
	ExpiresAt  string
}

// PairOptions is how a caller pairs.
type PairOptions struct {
	// ServerHost is the server's address; DeviceKeyID the approved device key
	// the requests are signed with, which the pairing is bound to (RM-013).
	ServerHost  string
	DeviceKeyID string
	// KeyDir is where the pairing is saved.
	KeyDir  string
	Request PairRequest
	// Retryable says a failed poll is worth trying again: the wait is ten
	// minutes long, and a blip in it is not the end of it.
	Retryable func(error) bool
	// Poll is how often the server is asked whether the owner confirmed.
	Poll time.Duration
	// Grace is how long after the server's expiry to keep asking, so the
	// server's own answer is the one reported.
	Grace time.Duration
	// Started is told the code and where to confirm it, before the wait.
	Started func(PairStart) error
	// Confirm, when set, is asked before the pairing is saved: a caller whose
	// saved server or device key may have changed meanwhile refuses here.
	Confirm func() error
}

// Kinds of PairError.
const (
	// PairBadAnswer: the server's answer is not a pairing.
	PairBadAnswer = "bad_answer"
	// PairExpired: the code expired before the owner confirmed it.
	PairExpired = "expired"
	// PairRevoked: the server revoked the pairing while it waited.
	PairRevoked = "revoked"
	// PairSave: the confirmed pairing could not be saved.
	PairSave = "save"
)

// PairError is a pairing that ended without one. A request that failed is
// returned as the caller's PairRequest returned it, and the context's own
// error when the caller stopped waiting.
type PairError struct {
	Kind string
	// Detail says what was wrong with a PairBadAnswer.
	Detail string
	// Err is the save error of a PairSave.
	Err error
}

func (e *PairError) Error() string {
	switch e.Kind {
	case PairBadAnswer:
		return "the server returned an invalid Remote pairing: " + e.Detail
	case PairSave:
		return "could not save the Remote pairing: " + e.Err.Error()
	}
	return "the Remote pairing " + e.Kind
}

func (e *PairError) Unwrap() error { return e.Err }

// pairingStart is the server's answer to a pairing request (RM-010).
type pairingStart struct {
	DeviceID        string `json:"device_id"`
	PairingVersion  int    `json:"pairing_version"`
	Code            string `json:"code"`
	ConfirmURL      string `json:"confirm_url"`
	ExpiresAt       string `json:"expires_at"`
	ServerPublicKey string `json:"server_public_key"`
}

// pairingState is one poll of a pairing (RM-012): appendix A nests it under
// "pairing"; a bare one is read too.
type pairingState struct {
	Status         string `json:"status"`
	PairingVersion int    `json:"pairing_version"`
}

func (p *pairingState) UnmarshalJSON(b []byte) error {
	type plain pairingState
	var wrapped struct {
		Pairing *plain `json:"pairing"`
		plain
	}
	if err := json.Unmarshal(b, &wrapped); err != nil {
		return err
	}
	if wrapped.Pairing != nil {
		*p = pairingState(*wrapped.Pairing)
		return nil
	}
	*p = pairingState(wrapped.plain)
	return nil
}

func badAnswer(err error, field string) *PairError {
	if err != nil {
		return &PairError{Kind: PairBadAnswer, Detail: err.Error()}
	}
	return &PairError{Kind: PairBadAnswer, Detail: field}
}

// Pair pairs this machine with the server and saves the pairing. Stopping
// ctx ends the wait and keeps nothing: the server lets the pending pairing
// expire.
func Pair(ctx context.Context, o PairOptions) (*Pairing, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	hostname, _ := os.Hostname()
	raw, err := o.Request(ctx, http.MethodPost, "me/remote/pairings",
		map[string]string{"remote_public_key": protocol.EncodeKey(pub), "hostname": hostname})
	if err != nil {
		return nil, err
	}
	var start pairingStart
	if err := json.Unmarshal(raw, &start); err != nil || start.DeviceID == "" {
		return nil, badAnswer(err, "device_id is missing")
	}
	if k, err := protocol.DecodeKey(start.ServerPublicKey); err != nil || len(k) != ed25519.PublicKeySize {
		return nil, badAnswer(err, "server_public_key is not an Ed25519 public key")
	}
	if start.Code == "" {
		return nil, badAnswer(nil, "code is missing")
	}
	if u, err := url.Parse(start.ConfirmURL); err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, badAnswer(nil, "confirm_url is not an http(s) URL")
	}

	// The code lives ten minutes (RM-010) unless the server says otherwise.
	deadline := time.Now().Add(10*time.Minute + o.Grace)
	if exp, err := time.Parse(time.RFC3339, start.ExpiresAt); err == nil {
		deadline = exp.Add(o.Grace)
	}
	wait, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if o.Started != nil {
		if err := o.Started(PairStart{DeviceID: start.DeviceID, Code: start.Code,
			ConfirmURL: start.ConfirmURL, ExpiresAt: start.ExpiresAt}); err != nil {
			return nil, err
		}
	}
	poll := o.Poll
	if poll <= 0 {
		poll = 2 * time.Second
	}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	version := start.PairingVersion
	expiredOr := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if wait.Err() != nil {
			return &PairError{Kind: PairExpired}
		}
		return err
	}
	for {
		select {
		case <-wait.Done():
			return nil, expiredOr(nil)
		case <-tick.C:
		}
		raw, err := o.Request(wait, http.MethodGet, "me/remote/pairings/"+url.PathEscape(start.DeviceID), nil)
		if err != nil {
			if o.Retryable != nil && o.Retryable(err) && wait.Err() == nil {
				continue
			}
			return nil, expiredOr(err)
		}
		var st pairingState
		if err := json.Unmarshal(raw, &st); err != nil {
			return nil, badAnswer(err, "")
		}
		if st.PairingVersion != 0 {
			version = st.PairingVersion
		}
		switch st.Status {
		case "active":
			if version <= 0 {
				return nil, badAnswer(nil, "pairing_version is missing")
			}
			if err := wait.Err(); err != nil {
				return nil, expiredOr(err)
			}
			if o.Confirm != nil {
				if err := o.Confirm(); err != nil {
					return nil, err
				}
			}
			p := &Pairing{DeviceID: start.DeviceID, PairingVersion: version, Server: o.ServerHost,
				DeviceKeyID: o.DeviceKeyID, PrivateKey: protocol.EncodeKey(priv), ServerPublicKey: start.ServerPublicKey,
				PairedAt: time.Now().UTC().Format(time.RFC3339)}
			if err := SavePairing(o.KeyDir, o.ServerHost, p); err != nil {
				return nil, &PairError{Kind: PairSave, Err: err}
			}
			return p, nil
		case "expired":
			return nil, &PairError{Kind: PairExpired}
		case "revoked":
			return nil, &PairError{Kind: PairRevoked}
		case "pending":
		default:
			// Appendix A names four states; anything else is not an answer
			// to wait on for ten minutes.
			return nil, badAnswer(nil, "unknown pairing status "+strconv.Quote(st.Status))
		}
	}
}
