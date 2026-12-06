// Package credential answers where this machine's device keys live and which
// one it holds for a server (AUTH-002). The CLI and the daemon both ask, and
// asking the same code is what keeps their answers the same: the daemon opens
// tunnels with stored keys for clients that hold none of their own (the
// desktop app, plugins), and the CLI checks before it asks, to say what is
// missing in the user's language.
package credential

import (
	"errors"
	"path/filepath"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
)

// ErrNoStoredKey means no device key is stored for the server: `qalum
// login <server>` has not been run, or `logout` removed it.
var ErrNoStoredKey = errors.New("credential: no device key is stored for this server")

// ErrUnapprovedKey means a key is stored and was never approved: the login
// was started and not finished. It is not "no credential", and telling the
// user to set QALUM_TOKEN would send them past what is actually wrong.
var ErrUnapprovedKey = errors.New("credential: the stored device key was never approved")

// KeyDir is where this config home keeps device keys (CD-019), made absolute:
// a relative QALUM_CONFIG_HOME means the same directory to the CLI and to
// the daemon it started, because the daemon inherits the CLI's working
// directory, and an absolute path keeps meaning it.
func KeyDir() string {
	home, err := config.Home()
	if err != nil || home == "" {
		return ""
	}
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	return filepath.Join(home, "keys")
}

// StoredKey reports the id of the approved device key stored in keyDir for
// server, or why there is none.
func StoredKey(keyDir, server string) (string, error) {
	key, err := devicekey.NewStore(keyDir).Load(server)
	if err != nil || key == nil {
		return "", ErrNoStoredKey
	}
	if key.KeyID == "" {
		return "", ErrUnapprovedKey
	}
	return key.KeyID, nil
}
