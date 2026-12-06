package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// The daemon's IPC endpoint, derived as the API document's "Finding the
// endpoint" says: from the config home alone, QALUM_CONFIG_HOME or
// ~/.qalum, made absolute and cleaned. Nothing overrides it, and nothing
// here reads the config home: only its path is used.

// configHomeDirName is the config home under the user's home directory.
const configHomeDirName = ".qalum"

// errNoDaemon is a dial that found no daemon behind the endpoint.
var errNoDaemon = errors.New("the qalum daemon is not running")

// configHome is QALUM_CONFIG_HOME, or ~/.qalum, absolute and cleaned.
func configHome(getenv func(string) string, userHomeDir func() (string, error)) (string, error) {
	home := getenv("QALUM_CONFIG_HOME")
	if home == "" {
		dir, err := userHomeDir()
		if err != nil {
			return "", fmt.Errorf("config home: %w", err)
		}
		home = filepath.Join(dir, configHomeDirName)
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return "", fmt.Errorf("config home %s: %w", home, err)
	}
	return filepath.Clean(abs), nil
}

// endpointFor is the daemon's endpoint for an absolute, cleaned config home on
// goos: `\\.\pipe\qalum-daemon-<scope>` on Windows, where scope is the first
// 8 hex digits of the SHA-256 of the path as UTF-8; `<home>/run/daemon.sock`
// elsewhere, refused past the platform's socket path limit (107 bytes on
// Linux, 103 on macOS) as the daemon refuses it.
func endpointFor(goos, home string) (string, error) {
	if goos == "windows" {
		sum := sha256.Sum256([]byte(home))
		return `\\.\pipe\qalum-daemon-` + hex.EncodeToString(sum[:4]), nil
	}
	p := strings.TrimSuffix(home, "/") + "/run/daemon.sock"
	limit := 103
	if goos == "linux" {
		limit = 107
	}
	if len(p) > limit {
		return "", fmt.Errorf("daemon socket path is %d bytes, over this platform's %d-byte limit: %s; use a shorter QALUM_CONFIG_HOME",
			len(p), limit, p)
	}
	return p, nil
}
