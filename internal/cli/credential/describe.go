package credential

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/login"
)

// describe.go answers what `whoami` and `logout` ask about the device key
// stored for a server, for the CLI and the daemon API alike (D2): what is
// there, in public terms only, and how to take it away. The CLI adds what only
// it can see -- QALUM_TOKEN in its own environment -- and words the answer
// in the user's language; the daemon never reads that variable (CD-118).

// States of a stored device key, as Info.State says them.
const (
	// StateNone: nothing is stored for the server.
	StateNone = "none"
	// StatePending: a key is registered and was never approved.
	StatePending = "pending"
	// StateApproved: an approved key whose halves match.
	StateApproved = "approved"
	// StateInvalid: a key file that cannot be read or used.
	StateInvalid = "invalid"
)

// KindDeviceKey is Info.Kind for a stored device key, the word `whoami
// --json` uses.
const KindDeviceKey = "device_key"

// PendingProblem is what a registered and unapproved device key is, as
// `whoami` and `doctor` say it: not a credential this machine holds yet.
const PendingProblem = "a device key is registered but not approved yet; ask an administrator, or run qalum login again"

// Info is public metadata about the device key stored for one server. It
// carries no key material: the key id, the public key's fingerprint, and who
// the key acts for.
type Info struct {
	Server      string             `json:"server"`
	Host        string             `json:"host"`
	Stored      bool               `json:"stored"`
	State       string             `json:"state"`
	Kind        string             `json:"kind,omitempty"`
	KeyID       string             `json:"key_id,omitempty"`
	Fingerprint string             `json:"fingerprint,omitempty"`
	Account     *devicekey.Account `json:"account,omitempty"`
	Problem     string             `json:"problem,omitempty"`
}

// Describe reports the device key keyDir holds for server name at host.
func Describe(keyDir, name, host string) Info {
	key, err := devicekey.NewStore(keyDir).Load(name)
	return DescribeKey(name, host, key, err)
}

// DescribeKey is Describe for a key already loaded (err is what loading it
// returned).
func DescribeKey(name, host string, key *devicekey.Key, err error) Info {
	row := Info{Server: name, Host: host, State: StateNone}
	if errors.Is(err, devicekey.ErrNoKey) {
		return row
	}
	row.Stored, row.Kind = true, KindDeviceKey
	if err != nil || key == nil {
		row.State, row.Problem = StateInvalid, "the saved device credential could not be read; log in again"
		return row
	}
	pub, priv, err := key.Pair()
	if err != nil || key.Server != name || !bytes.Equal(priv.Public().(ed25519.PublicKey), pub) {
		row.State, row.Problem = StateInvalid, "the saved device credential is unusable; log in again"
		return row
	}
	row.State, row.KeyID, row.Account = StateApproved, key.KeyID, key.Account
	if key.KeyID == "" {
		row.State = StatePending
	}
	sum := sha256.Sum256(pub)
	row.Fingerprint = "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	return row
}

// List describes the device key of every server of state, ordered by name.
func List(state *config.State, keyDir string) []Info {
	names := make([]string, 0, len(state.Servers))
	for name := range state.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	rows := make([]Info, 0, len(names))
	for _, name := range names {
		rows = append(rows, Describe(keyDir, name, state.Servers[name].Host))
	}
	return rows
}

// LogoutResult is what Logout did for one server.
type LogoutResult struct {
	Server string
	// Attempted says a revocation was sent: a key with a server-side id was
	// stored.
	Attempted bool
	// Revoked says the server revoked the key; ServerClear says the server
	// has nothing live left for it -- revoked, or it no longer accepted the
	// key at all.
	Revoked, ServerClear bool
	// RevokeErr is why a revocation that was sent did not go through, when
	// the server did not simply refuse the key.
	RevokeErr error
	// Unreadable says a key file was there and could not be read, so nothing
	// could be revoked with it.
	Unreadable bool
	// Removed says a key file was deleted.
	Removed bool
}

// Logout revokes the device key keyDir holds for srv on its server, while the
// key is still here to sign with, then deletes it whether or not the server
// could be reached: logging out from a machine that cannot reach the server
// still ends this machine's use of the key, and the result says that the
// server may still list it. Only a failure to delete the file is an error.
func Logout(ctx context.Context, keyDir string, srv config.ServerEntry) (LogoutResult, error) {
	keys := devicekey.NewStore(keyDir)
	out := LogoutResult{Server: srv.Name}
	key, err := keys.Load(srv.Name)
	switch {
	case err == nil && key.KeyID != "":
		out.Attempted = true
		err := revoke(ctx, srv.Host, key)
		switch {
		case err == nil:
			out.Revoked, out.ServerClear = true, true
		case login.KeyRefused(err):
			out.ServerClear = true
		default:
			out.RevokeErr = err
		}
	case err != nil && !errors.Is(err, devicekey.ErrNoKey):
		out.Unreadable = true
	}
	removed, err := keys.Delete(srv.Name)
	if err != nil {
		return out, err
	}
	out.Removed = removed
	return out, nil
}

// revoke revokes key on the server at host, signed by the key. It is bounded
// on its own clock, so a logout from a machine that cannot reach the server
// still finishes promptly.
func revoke(ctx context.Context, host string, key *devicekey.Key) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	client := &devicekey.Client{HTTP: &http.Client{Timeout: 15 * time.Second}, Host: host}
	return client.Revoke(ctx, key)
}
