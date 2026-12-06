// Package devicekey holds the machine's own Ed25519 key pair (AUTH-002).
//
// The private half is a file under the config home and never leaves the
// machine (AUTH-090). What goes to the server is the public half, and what the
// server stores is only that -- a copy of its database authenticates nobody.
//
// The file is the situation of ~/.ssh/id_ed25519, and the reasoning matches:
// a program that can read it, running as the same user, could simply run
// `qalum` instead. So the protection at this layer is the file mode, not
// encryption, and there is no passphrase by default (AUTH-097) because a CLI
// that asked for one on every invocation would be unusable.
package devicekey

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/config"
)

// KeyFileMode is what the private key is created with on POSIX (AUTH-097).
// On Windows the file inherits the config directory's ACL, which is the same
// place the CLI already keeps its state.
const KeyFileMode = 0o600

// DirMode is what the key directory is created with.
const DirMode = 0o700

// ErrNoKey is returned when this machine has no key for the server.
var ErrNoKey = errors.New("devicekey: no key for this server")

// Key is one machine's key pair for one server, plus the id the server gave it
// once the registration was approved.
type Key struct {
	// KeyID is the server's identifier for this key. Empty until approval,
	// which is how a half-finished login is recognisable.
	KeyID string `json:"key_id"`
	// Server is the host this key was registered with. A key is per server:
	// the same machine talking to two deployments holds two keys, so revoking
	// it at one does not touch the other.
	Server string `json:"server"`
	// PublicKey and PrivateKey are base64url without padding.
	PublicKey  string `json:"public_key"`
	PrivateKey string `json:"private_key"`
	// Account is who this key acts for, as the server said when it was
	// approved. A key is bound to one account for its whole life, so this
	// does not go stale; it is absent for a key from before it was recorded.
	Account *Account `json:"account,omitempty"`
}

// Pair returns the parsed key material.
func (k *Key) Pair() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	pub, err := base64.RawURLEncoding.DecodeString(k.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, nil, fmt.Errorf("devicekey: stored public key is unusable")
	}
	priv, err := base64.RawURLEncoding.DecodeString(k.PrivateKey)
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		return nil, nil, fmt.Errorf("devicekey: stored private key is unusable")
	}
	return ed25519.PublicKey(pub), ed25519.PrivateKey(priv), nil
}

// Store keeps one key file per server under a directory.
type Store struct {
	// Dir is where key files live. Empty uses the default under the config
	// home.
	Dir string
}

// KeysDirName is where private keys sit under the config home:
// `~/.qalum/keys`. One home is the CLI's whole footprint (CD-019).
const KeysDirName = "keys"

// NewStore returns a store rooted at dir.
func NewStore(dir string) *Store { return &Store{Dir: dir} }

// dir is where key files live.
func (s *Store) dir() (string, error) {
	dir := s.Dir
	if dir == "" {
		// One definition of where the config home is, in package config.
		// This used to spell out ~/.qalum/keys again here, which meant
		// two places to keep in step and a QALUM_CONFIG_HOME that the
		// fallback ignored.
		home, err := config.Home()
		if err != nil {
			return "", fmt.Errorf("devicekey: config home: %w", err)
		}
		dir = filepath.Join(home, KeysDirName)
	}
	return dir, nil
}

// path is the file a server's key is written to. The server name is sanitised
// because it reaches the filesystem: a name containing a separator would
// otherwise write outside the directory.
//
// Sanitising loses information -- `https://a.example.com`, `HTTPS://A.example.com`
// and `a/b` against `a_b` come out the same -- and two servers sharing a file
// share a credential: logging out of one revoked the other's key. A name the
// sanitising changes therefore also carries a short hash of the name itself, so
// two different names never meet. A name it leaves alone (`qa`, `work.example.com`)
// keeps the file it always had.
func (s *Store) path(server string) (string, error) {
	dir, err := s.dir()
	if err != nil {
		return "", err
	}
	stem := sanitise(server)
	if stem == "" {
		return "", errors.New("devicekey: server name is empty")
	}
	if stem != server {
		sum := sha256.Sum256([]byte(server))
		stem += "-" + hex.EncodeToString(sum[:])[:8]
	}
	return filepath.Join(dir, stem+".json"), nil
}

// legacyPath is where a key for a name the sanitising changes was filed before
// the hash was added: the bare sanitised name. A key there still belongs to the
// server it names, provided its own record says so.
func (s *Store) legacyPath(server string) (string, error) {
	dir, err := s.dir()
	if err != nil {
		return "", err
	}
	stem := sanitise(server)
	if stem == "" || stem == server {
		return "", nil
	}
	return filepath.Join(dir, stem+".json"), nil
}

// existing is the file that holds this server's key now: the current path, or a
// legacy one that is recorded as this server's. When there is none it is the
// current path, which is where a key would be written.
//
// The legacy file is checked against the server named inside it, because under
// the old naming several servers could have filed to one path, and the last
// writer's key is the only one there. Reading it for a different server would
// present that server's key to this one.
func (s *Store) existing(server string) (string, error) {
	path, err := s.path(server)
	if err != nil {
		return "", err
	}
	if _, serr := os.Stat(path); serr == nil {
		return path, nil
	}
	if legacy := s.legacyFile(server); legacy != "" {
		return legacy, nil
	}
	return path, nil
}

// legacyFile is the old-named file holding this server's key, or "" when there
// is none or it records another server.
func (s *Store) legacyFile(server string) string {
	legacy, err := s.legacyPath(server)
	if err != nil || legacy == "" {
		return ""
	}
	body, err := os.ReadFile(legacy)
	if err != nil {
		return ""
	}
	var key Key
	if json.Unmarshal(body, &key) != nil || key.Server != server {
		return ""
	}
	return legacy
}

func sanitise(server string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(strings.ToLower(server)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return strings.Trim(b.String(), "._")
}

// NewKey makes a key pair in memory and writes nothing.
//
// Nothing is written because a registration that is never approved must not
// cost the machine the credential it already has. `Generate` used to write the
// new key the moment it was made -- before it had been registered, let alone
// approved -- so a `login` the user abandoned at the URL prompt, or one an
// administrator had not got to yet, left the machine unable to connect with a
// key file whose id was empty. The credential it replaced was gone, and the
// server still listed it as live.
func NewKey(server string) (*Key, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("devicekey: generate: %w", err)
	}
	return &Key{
		Server:     server,
		PublicKey:  base64.RawURLEncoding.EncodeToString(pub),
		PrivateKey: base64.RawURLEncoding.EncodeToString(priv),
	}, nil
}

// Generate makes a new key pair for a server and writes it, unapproved.
//
// Kept for callers that want a key on disk immediately -- the tests that stand
// in for a completed login. `login` itself uses NewKey and saves only once the
// registration is approved.
func (s *Store) Generate(server string) (*Key, error) {
	key, err := NewKey(server)
	if err != nil {
		return nil, err
	}
	if err := s.Save(key); err != nil {
		return nil, err
	}
	return key, nil
}

// Save writes the key, creating the directory if needed.
func (s *Store) Save(key *Key) error {
	path, err := s.path(key.Server)
	if err != nil {
		return err
	}
	legacy := s.legacyFile(key.Server)
	if err := os.MkdirAll(filepath.Dir(path), DirMode); err != nil {
		return fmt.Errorf("devicekey: create key directory: %w", err)
	}
	body, err := json.MarshalIndent(key, "", "  ")
	if err != nil {
		return err
	}
	// Written through a temporary file in the same directory and renamed, so
	// an interrupted write cannot leave a truncated key behind -- which would
	// lock the machine out with no way to tell why.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".key-*")
	if err != nil {
		return fmt.Errorf("devicekey: create key file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if err := tmp.Chmod(KeyFileMode); err != nil && runtime.GOOS != "windows" {
		_ = tmp.Close()
		return fmt.Errorf("devicekey: set key file mode: %w", err)
	}
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("devicekey: write key: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("devicekey: write key: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("devicekey: install key: %w", err)
	}
	// A key that was filed under the old name is now filed under the new one;
	// leaving both would keep a second copy of a private key.
	if legacy != "" {
		_ = os.Remove(legacy)
	}
	return nil
}

// Load reads the key for a server.
func (s *Store) Load(server string) (*Key, error) {
	path, err := s.existing(server)
	if err != nil {
		return nil, err
	}
	body, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNoKey
		}
		return nil, fmt.Errorf("devicekey: read key: %w", err)
	}
	var key Key
	if err := json.Unmarshal(body, &key); err != nil {
		return nil, fmt.Errorf("devicekey: key file is unreadable: %w", err)
	}
	if key.Server == "" {
		key.Server = server
	}
	return &key, nil
}

// Delete removes the key for a server and reports whether there was one.
// Removing one that is not there is not an error: the caller asked for a
// state, and that state already holds. It is not a removal either, and
// `logout` used to report it as one.
func (s *Store) Delete(server string) (removed bool, err error) {
	path, err := s.existing(server)
	if err != nil {
		return false, err
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("devicekey: remove key: %w", err)
	}
	return true, nil
}

// CheckMode reports a private key file that is readable by more than its
// owner. It is a warning rather than a refusal, for the reason ssh gives the
// other way round: refusing to start is worse than saying so on a machine
// where the mode is a deployment artefact and not a mistake.
func (s *Store) CheckMode(server string) (ok bool, mode os.FileMode, err error) {
	if runtime.GOOS == "windows" {
		// Windows has no POSIX mode to check; the file inherits the config
		// directory's ACL, which is the same protection the rest of the CLI
		// state has.
		return true, 0, nil
	}
	path, perr := s.existing(server)
	if perr != nil {
		return false, 0, perr
	}
	info, serr := os.Stat(path)
	if serr != nil {
		if errors.Is(serr, os.ErrNotExist) {
			return true, 0, nil
		}
		return false, 0, serr
	}
	m := info.Mode().Perm()
	return m&0o077 == 0, m, nil
}
