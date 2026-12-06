package protocol

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"testing"
)

// signing_test.go covers what a device key signs. Both binaries build these
// bytes, one to sign and one to verify, so a change here is a change to the
// contract between them.

func TestAudienceIsTheHostTheServerRoutesOn(t *testing.T) {
	for in, want := range map[string]string{
		"control.example.com":               "control.example.com",
		"https://control.example.com":       "control.example.com",
		"https://Control.Example.COM:443/":  "control.example.com",
		"wss://control.example.com/connect": "control.example.com",
		"http://127.0.0.1:18080":            "127.0.0.1",
		"ws://[::1]:18080/connect":          "::1",
		"control.example.com.":              "control.example.com",
		"bücher.example":                    "xn--bcher-kva.example",
		"  control.example.com  ":           "control.example.com",
	} {
		if got := Audience(in); got != want {
			t.Errorf("Audience(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAChannelHandshakeAndARequestAreSignedUnderDifferentDomains(t *testing.T) {
	// A signature made to open a channel must not authorise a management
	// request, and the other way round.
	nonce := bytes.Repeat([]byte{7}, ChallengeBytes)
	channel := ChallengeMessage("control.example.com", "k1", nonce)
	request := RequestMessage("control.example.com", "k1", nonce, http.MethodGet, "/", nil)
	if bytes.Equal(channel, request) {
		t.Fatal("a channel handshake and a request sign the same bytes")
	}
	if !bytes.HasPrefix(channel, []byte(challengeDomain+"\x00")) {
		t.Errorf("the channel message does not start with its domain: %q", channel)
	}
	if !bytes.HasPrefix(request, []byte(requestDomain+"\x00")) {
		t.Errorf("the request message does not start with its domain: %q", request)
	}
}

func TestEveryPartOfARequestIsInWhatIsSigned(t *testing.T) {
	nonce := bytes.Repeat([]byte{7}, ChallengeBytes)
	base := RequestMessage("control.example.com", "k1", nonce, http.MethodPost, "/v1/console/x?a=1", []byte(`{"role":"user"}`))
	for name, changed := range map[string][]byte{
		"audience": RequestMessage("other.example.com", "k1", nonce, http.MethodPost, "/v1/console/x?a=1", []byte(`{"role":"user"}`)),
		"key id":   RequestMessage("control.example.com", "k2", nonce, http.MethodPost, "/v1/console/x?a=1", []byte(`{"role":"user"}`)),
		"nonce":    RequestMessage("control.example.com", "k1", bytes.Repeat([]byte{8}, ChallengeBytes), http.MethodPost, "/v1/console/x?a=1", []byte(`{"role":"user"}`)),
		"method":   RequestMessage("control.example.com", "k1", nonce, http.MethodDelete, "/v1/console/x?a=1", []byte(`{"role":"user"}`)),
		"path":     RequestMessage("control.example.com", "k1", nonce, http.MethodPost, "/v1/console/y?a=1", []byte(`{"role":"user"}`)),
		"query":    RequestMessage("control.example.com", "k1", nonce, http.MethodPost, "/v1/console/x?a=2", []byte(`{"role":"user"}`)),
		"body":     RequestMessage("control.example.com", "k1", nonce, http.MethodPost, "/v1/console/x?a=1", []byte(`{"role":"admin"}`)),
	} {
		if bytes.Equal(base, changed) {
			t.Errorf("changing the %s does not change what is signed", name)
		}
	}
}

func TestSignRequestSignsWhatTheServerWillSee(t *testing.T) {
	// The server rebuilds the message from the method, the request target as
	// it arrived, its own name, and the body. SignRequest has to produce a
	// signature over exactly that.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	nonce := bytes.Repeat([]byte{9}, ChallengeBytes)
	body := []byte(`{"role":"user"}`)
	req, err := http.NewRequest(http.MethodPost,
		"https://Control.Example.com:8443/v1/console/admin/users/p%2F1/roles?x=a+b", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	SignRequest(req, body, "k1", priv, nonce)

	if got := req.Header.Get(HeaderDeviceKeyID); got != "k1" {
		t.Errorf("%s = %q", HeaderDeviceKeyID, got)
	}
	if got := req.Header.Get(HeaderChallenge); got != base64.RawURLEncoding.EncodeToString(nonce) {
		t.Errorf("%s = %q", HeaderChallenge, got)
	}
	sig, err := base64.RawURLEncoding.DecodeString(req.Header.Get(HeaderSignature))
	if err != nil {
		t.Fatalf("%s is not base64url: %v", HeaderSignature, err)
	}
	want := RequestMessage("control.example.com", "k1", nonce, http.MethodPost,
		"/v1/console/admin/users/p%2F1/roles?x=a+b", body)
	if !ed25519.Verify(pub, want, sig) {
		t.Fatal("the signature is not over the request the server will see")
	}
}

func TestSignRequestUsesTheHostTheRequestIsAddressedTo(t *testing.T) {
	// req.Host is what goes on the wire as Host when it is set, so it is the
	// server the request is meant for.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	nonce := bytes.Repeat([]byte{9}, ChallengeBytes)
	req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/console/me", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Host = "control.example.com"
	SignRequest(req, nil, "k1", priv, nonce)

	sig, _ := base64.RawURLEncoding.DecodeString(req.Header.Get(HeaderSignature))
	if !ed25519.Verify(pub, RequestMessage("control.example.com", "k1", nonce, http.MethodGet, "/v1/console/me", nil), sig) {
		t.Fatal("the signature does not name the host the request is addressed to")
	}
}
