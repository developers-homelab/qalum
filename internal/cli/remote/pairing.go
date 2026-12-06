package remote

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

// pairing.go is the pairing with one server (RM-012): which device this
// machine is to that server, and the two keys the Remote channel needs -- its
// own, to open the channel, and the server's, to check every command.
//
// It lives beside the device keys, in the same directory and with the same
// file mode, because it is the same kind of secret: whoever copies it can
// open the Remote channel as this device.

// ErrNotPaired means no pairing is stored for the server.
var ErrNotPaired = errors.New("remote: this machine is not paired with that server")

// Pairing is remote-<audience>.json.
type Pairing struct {
	DeviceID       string `json:"device_id"`
	PairingVersion int    `json:"pairing_version"`
	// Server is the address paired with, for a person reading the file; the
	// file name is what finds it.
	Server string `json:"server"`
	// DeviceKeyID is the device key the pairing was made with. A pairing
	// outlives nothing that key does not (RM-013): after a new login it is
	// made again rather than tried and refused.
	DeviceKeyID string `json:"device_key_id"`
	// PrivateKey is the Remote key, base64url without padding (an Ed25519
	// private key). It never leaves this machine.
	PrivateKey string `json:"private_key"`
	// ServerPublicKey is the key the server signs commands with, as it said
	// at pairing time.
	ServerPublicKey string `json:"server_public_key"`
	PairedAt        string `json:"paired_at"`
}

// Keys parses the Remote private key and the server's public key.
func (p *Pairing) Keys() (ed25519.PrivateKey, ed25519.PublicKey, error) {
	priv, err := protocol.DecodeKey(p.PrivateKey)
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		return nil, nil, errors.New("remote: the pairing's Remote key is unusable")
	}
	pub, err := protocol.DecodeKey(p.ServerPublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, nil, errors.New("remote: the pairing's server key is unusable")
	}
	return ed25519.PrivateKey(priv), ed25519.PublicKey(pub), nil
}

// PairingPath is the pairing file for the server at serverHost, in keyDir:
// remote-<audience>.json, the audience being what both sides bind signatures
// to (protocol.Audience). A character the file system would read otherwise
// is replaced, and then a short hash of the audience keeps two from meeting.
func PairingPath(keyDir, serverHost string) (string, error) {
	aud := protocol.Audience(serverHost)
	if aud == "" || keyDir == "" {
		return "", errors.New("remote: no server address or key directory")
	}
	stem := sanitise(aud)
	if stem != aud {
		sum := sha256.Sum256([]byte(aud))
		stem += "-" + hex.EncodeToString(sum[:])[:8]
	}
	return filepath.Join(keyDir, "remote-"+stem+".json"), nil
}

func sanitise(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return strings.Trim(b.String(), "._")
}

// LoadPairing reads the pairing with the server at serverHost.
func LoadPairing(keyDir, serverHost string) (*Pairing, error) {
	p, err := PairingPath(keyDir, serverHost)
	if err != nil {
		return nil, err
	}
	// Opened so that DeletePairing still works while it is read: a revoke
	// has to forget the pairing whoever is looking (RM-013).
	f, err := openShared(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotPaired
	}
	if err != nil {
		return nil, fmt.Errorf("remote: read pairing: %w", err)
	}
	b, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		return nil, fmt.Errorf("remote: read pairing: %w", err)
	}
	var out Pairing
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("remote: the pairing file %s is unreadable: %w", p, err)
	}
	if out.DeviceID == "" {
		return nil, fmt.Errorf("remote: the pairing file %s names no device", p)
	}
	return &out, nil
}

// SavePairing writes the pairing, owner-only, through a temporary file.
func SavePairing(keyDir, serverHost string, p *Pairing) error {
	path, err := PairingPath(keyDir, serverHost)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b)
}

// DeletePairing removes the pairing and reports whether there was one.
func DeletePairing(keyDir, serverHost string) (bool, error) {
	p, err := PairingPath(keyDir, serverHost)
	if err != nil {
		return false, err
	}
	if err := os.Remove(p); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
