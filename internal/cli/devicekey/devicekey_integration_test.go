//go:build integration

package devicekey

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

// devicekey_test.go covers the client half of AUTH-010..AUTH-015 and the key
// file of AUTH-090/AUTH-097.

func TestTheGeneratedKeyStaysOnThisMachine(t *testing.T) {
	// AUTH-090: the private half is a local file and is never sent. What the
	// client offers is the public half.
	dir := t.TempDir()
	s := NewStore(dir)

	key, err := s.Generate("work.example.com")
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	pub, priv, err := key.Pair()
	if err != nil {
		t.Fatalf("Pair: %v", err)
	}
	if !pub.Equal(priv.Public()) {
		t.Fatal("the stored halves are not a pair")
	}

	var sent map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &sent)
		_, _ = w.Write([]byte(`{"handle":"h","login_url":"https://x/","poll_interval_seconds":1,"expires_in_seconds":60}`))
	}))
	defer srv.Close()

	c := &Client{HTTP: srv.Client(), Host: srv.URL, Out: io.Discard}
	if _, err := c.Register(context.Background(), key, "box", ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if sent["public_key"] != key.PublicKey {
		t.Errorf("public_key = %q, want the public half", sent["public_key"])
	}
	for field, value := range sent {
		if value == key.PrivateKey {
			t.Fatalf("the private key was sent in field %q", field)
		}
	}
}

func TestPollingRunsUntilTheRegistrationIsDecided(t *testing.T) {
	// AUTH-013: completion is detected by polling, never by a localhost
	// callback -- under SSH the browser is on another machine entirely.
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			_, _ = w.Write([]byte(`{"status":"pending","poll_interval_seconds":0}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"approved","key_id":"k-1"}`))
	}))
	defer srv.Close()

	c := &Client{HTTP: srv.Client(), Host: srv.URL, Out: io.Discard}
	keyID, err := c.Poll(context.Background(),
		&Registration{Handle: "h", PollIntervalSec: 0, ExpiresInSec: 60})
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if keyID != "k-1" {
		t.Errorf("key id = %q, want k-1", keyID)
	}
	if calls < 3 {
		t.Errorf("the client stopped polling after %d calls", calls)
	}
}

func TestARejectionStopsThePollingRatherThanTimingOut(t *testing.T) {
	// Otherwise the user waits out the whole window and is left guessing
	// whether they clicked the wrong button.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"rejected"}`))
	}))
	defer srv.Close()

	c := &Client{HTTP: srv.Client(), Host: srv.URL, Out: io.Discard}
	_, err := c.Poll(context.Background(), &Registration{Handle: "h", ExpiresInSec: 60})
	if !errors.Is(err, ErrRejected) {
		t.Fatalf("Poll = %v, want ErrRejected", err)
	}
}

func TestAnExpiredRegistrationSaysToRunLoginAgain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"expired"}`))
	}))
	defer srv.Close()

	c := &Client{HTTP: srv.Client(), Host: srv.URL, Out: io.Discard}
	_, err := c.Poll(context.Background(), &Registration{Handle: "h", ExpiresInSec: 60})
	if !errors.Is(err, ErrExpired) {
		t.Fatalf("Poll = %v, want ErrExpired", err)
	}
	if !strings.Contains(err.Error(), "login again") {
		t.Errorf("the error does not say what to do: %v", err)
	}
}

func TestTheChallengeRoundTripsAndTheSignatureVerifies(t *testing.T) {
	// AUTH-030 across both halves: the client signs what the server will
	// check, and a signer and verifier that disagreed would fail in a way that
	// reads as a bad key.
	nonce := make([]byte, wire.ChallengeBytes)
	for i := range nonce {
		nonce[i] = byte(i)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"challenge":"` + base64.RawURLEncoding.EncodeToString(nonce) + `","expires_in_seconds":60}`))
	}))
	defer srv.Close()

	s := NewStore(t.TempDir())
	key, err := s.Generate("work.example.com")
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	key.KeyID = "k-1"

	c := &Client{HTTP: srv.Client(), Host: srv.URL, Out: io.Discard}
	got, err := c.Challenge(context.Background(), key.KeyID)
	if err != nil {
		t.Fatalf("Challenge: %v", err)
	}
	if string(got) != string(nonce) {
		t.Fatal("the challenge did not round-trip")
	}

	pub, priv, err := key.Pair()
	if err != nil {
		t.Fatalf("Pair: %v", err)
	}
	sig := ed25519.Sign(priv, wire.ChallengeMessage(wire.Audience(srv.URL), key.KeyID, got))
	if !ed25519.Verify(pub, wire.ChallengeMessage(wire.Audience(srv.URL), key.KeyID, got), sig) {
		t.Fatal("the server would not accept this signature")
	}
}
