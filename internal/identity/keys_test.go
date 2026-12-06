package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"
)

// keys_test.go covers the challenge-response of AUTH-030 and the shapes
// AUTH-005 fixes for an API key.

// testAudience is the server name the challenges here are signed for.
const testAudience = "control.example.com"

func TestASignatureMadeForAnotherServerDoesNotVerify(t *testing.T) {
	// The audience is inside the signed message, so a server the client was
	// pointed at cannot relay the response to one it was not.
	pub, priv := testKeyPair(t)
	key := &DeviceKey{ID: "k1", PublicKey: pub}

	nonce, err := NewChallenge()
	if err != nil {
		t.Fatalf("NewChallenge: %v", err)
	}
	sig := SignChallenge("qalum.attacker.example", "k1", priv, nonce)
	if err := VerifyChallenge(key, testAudience, nonce, sig); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("a signature made for another server verified: %v", err)
	}
}

func testKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return pub, priv
}

func TestAChallengeSignedByTheRightKeyVerifies(t *testing.T) {
	pub, priv := testKeyPair(t)
	key := &DeviceKey{ID: "k1", PublicKey: pub}

	nonce, err := NewChallenge()
	if err != nil {
		t.Fatalf("NewChallenge: %v", err)
	}
	if len(nonce) != ChallengeBytes {
		t.Fatalf("nonce is %d bytes, want %d", len(nonce), ChallengeBytes)
	}
	if err := VerifyChallenge(key, testAudience, nonce, SignChallenge(testAudience, "k1", priv, nonce)); err != nil {
		t.Fatalf("VerifyChallenge: %v", err)
	}
}

func TestTwoChallengesDiffer(t *testing.T) {
	a, err := NewChallenge()
	if err != nil {
		t.Fatalf("NewChallenge: %v", err)
	}
	b, err := NewChallenge()
	if err != nil {
		t.Fatalf("NewChallenge: %v", err)
	}
	if string(a) == string(b) {
		t.Fatal("two challenges were the same; a replayed signature would verify")
	}
}

func TestASignatureFromAnotherKeyDoesNotVerify(t *testing.T) {
	pub, _ := testKeyPair(t)
	_, otherPriv := testKeyPair(t)
	key := &DeviceKey{ID: "k1", PublicKey: pub}

	nonce, err := NewChallenge()
	if err != nil {
		t.Fatalf("NewChallenge: %v", err)
	}
	if err := VerifyChallenge(key, testAudience, nonce, SignChallenge(testAudience, "k1", otherPriv, nonce)); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("a foreign signature verified: %v", err)
	}
}

func TestASignatureOverAnotherNonceDoesNotVerify(t *testing.T) {
	pub, priv := testKeyPair(t)
	key := &DeviceKey{ID: "k1", PublicKey: pub}

	issued, err := NewChallenge()
	if err != nil {
		t.Fatalf("NewChallenge: %v", err)
	}
	replayed, err := NewChallenge()
	if err != nil {
		t.Fatalf("NewChallenge: %v", err)
	}
	if err := VerifyChallenge(key, testAudience, issued, SignChallenge(testAudience, "k1", priv, replayed)); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("a signature over a different nonce verified: %v", err)
	}
}

func TestASignatureBoundToAnotherKeyIDDoesNotVerify(t *testing.T) {
	// The key id is inside the signed message, so a response captured for one
	// key cannot be presented as a response for another.
	pub, priv := testKeyPair(t)
	key := &DeviceKey{ID: "k1", PublicKey: pub}

	nonce, err := NewChallenge()
	if err != nil {
		t.Fatalf("NewChallenge: %v", err)
	}
	if err := VerifyChallenge(key, testAudience, nonce, SignChallenge(testAudience, "k2", priv, nonce)); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("a signature bound to another key id verified: %v", err)
	}
}

func TestTheSignedMessageIsDomainSeparated(t *testing.T) {
	// A bare nonce would be a blob whose signature could be replayed into any
	// other protocol this key signs for. The prefix makes this exchange the
	// only thing such a signature is good for.
	nonce := []byte("0123456789abcdef0123456789abcdef")
	msg := ChallengeMessage(testAudience, "k1", nonce)
	if string(msg[:len("qalum-device-key-challenge-v2")]) != "qalum-device-key-challenge-v2" {
		t.Fatalf("the signed message does not start with a domain separator: %q", msg)
	}
	if string(msg[len(msg)-len(nonce):]) != string(nonce) {
		t.Error("the nonce is not part of the signed message")
	}
}

func TestARevokedDeviceKeyIsRefusedBeforeTheSignatureIsChecked(t *testing.T) {
	// ID-035: the client must be able to tell a revocation from a transport
	// failure, so this is a distinct error and not a generic verify failure.
	pub, priv := testKeyPair(t)
	at := time.Now().UTC()
	key := &DeviceKey{ID: "k1", PublicKey: pub, RevokedAt: &at}

	nonce, err := NewChallenge()
	if err != nil {
		t.Fatalf("NewChallenge: %v", err)
	}
	if err := VerifyChallenge(key, testAudience, nonce, SignChallenge(testAudience, "k1", priv, nonce)); !errors.Is(err, ErrRevoked) {
		t.Fatalf("a revoked key verified: %v", err)
	}
}

func TestAMalformedPublicKeyIsAnErrorNotAPanic(t *testing.T) {
	key := &DeviceKey{ID: "k1", PublicKey: ed25519.PublicKey([]byte("short"))}
	nonce, err := NewChallenge()
	if err != nil {
		t.Fatalf("NewChallenge: %v", err)
	}
	if err := VerifyChallenge(key, testAudience, nonce, make([]byte, ed25519.SignatureSize)); err == nil {
		t.Fatal("a malformed public key verified")
	}
}

func TestFingerprintDistinguishesKeys(t *testing.T) {
	// AUTH-015: the console labels a device key by hostname and key id, and
	// the approval page shows the fingerprint, so a person can tell which
	// machine they are about to authorise.
	a, _ := testKeyPair(t)
	b, _ := testKeyPair(t)
	if Fingerprint(a) == Fingerprint(b) {
		t.Fatal("two different keys share a fingerprint")
	}
	if got := Fingerprint(a); got[:7] != "SHA256:" {
		t.Errorf("fingerprint %q does not carry its hash name", got)
	}
	if Fingerprint(a) != (&DeviceKey{PublicKey: a}).Fingerprint() {
		t.Error("the method and the function disagree")
	}
}

func TestLooksLikeAPIKeyOnlyMatchesThePrefix(t *testing.T) {
	secret, _, err := NewAPIKeySecret()
	if err != nil {
		t.Fatalf("NewAPIKeySecret: %v", err)
	}
	if !LooksLikeAPIKey(secret) {
		t.Error("a minted secret is not recognised")
	}
	for _, other := range []string{"", "pth_abc_def", "hunter2", "PTHK_upper"} {
		if LooksLikeAPIKey(other) {
			t.Errorf("%q was taken for an API key", other)
		}
	}
}

func TestAHandleCarriesEnoughEntropyToBeUnguessable(t *testing.T) {
	// The handle is a bearer token for one pending registration: whoever has
	// it learns whether that registration was approved.
	seen := map[string]bool{}
	for i := 0; i < 32; i++ {
		h, err := NewHandle()
		if err != nil {
			t.Fatalf("NewHandle: %v", err)
		}
		if len(h) != 43 {
			t.Fatalf("handle is %d characters, want 43 (256 bits of base64url)", len(h))
		}
		if seen[h] {
			t.Fatal("NewHandle repeated a value")
		}
		seen[h] = true
	}
}
