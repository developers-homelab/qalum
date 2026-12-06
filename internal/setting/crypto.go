package setting

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
)

// crypter seals encrypted setting values (ABP's ISettingEncryptionService)
// with AES-256-GCM. The value's name, provider and key are the additional
// data, so a sealed value cannot be moved to another setting or account and
// still open.
type crypter struct{ aead cipher.AEAD }

func newCrypter(key []byte) (*crypter, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("setting: the encryption key must be 32 bytes, not %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &crypter{aead: aead}, nil
}

func additional(name, provider, key string) []byte {
	return []byte(name + "\x00" + provider + "\x00" + key)
}

func (c *crypter) seal(name, provider, key, plain string) (string, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := c.aead.Seal(nonce, nonce, []byte(plain), additional(name, provider, key))
	return base64.RawStdEncoding.EncodeToString(out), nil
}

func (c *crypter) open(name, provider, key, sealed string) (string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(sealed)
	if err != nil {
		return "", errors.New("sealed value is not base64")
	}
	n := c.aead.NonceSize()
	if len(raw) < n {
		return "", errors.New("sealed value is too short")
	}
	plain, err := c.aead.Open(nil, raw[:n], raw[n:], additional(name, provider, key))
	if err != nil {
		return "", errors.New("sealed value does not open with this key")
	}
	return string(plain), nil
}
