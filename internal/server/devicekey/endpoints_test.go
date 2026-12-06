package devicekey

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func testPublicKey(t *testing.T) (ed25519.PublicKey, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return pub, base64.StdEncoding.EncodeToString(pub)
}

func TestEveryBase64AlphabetIsAccepted(t *testing.T) {
	// A client that pads, one that does not, and one that uses the URL
	// alphabet all hold the same key. Rejecting any of them turns a working
	// key into an unexplainable failure.
	pub, _ := testPublicKey(t)
	for name, encoded := range map[string]string{
		"standard padded":   base64.StdEncoding.EncodeToString(pub),
		"standard unpadded": base64.RawStdEncoding.EncodeToString(pub),
		"url padded":        base64.URLEncoding.EncodeToString(pub),
		"url unpadded":      base64.RawURLEncoding.EncodeToString(pub),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := DecodePublicKey(encoded)
			if err != nil {
				t.Fatalf("DecodePublicKey: %v", err)
			}
			if !got.Equal(pub) {
				t.Error("the decoded key is not the one that was encoded")
			}
		})
	}
}
