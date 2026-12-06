package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Load reads the CLI state under the config home. A missing file returns the
// defaults (not an error). It holds the config lock shared while it reads, so
// it never sees a write half done (lock.go).
func Load() (*State, error) {
	home, err := Home()
	if err != nil {
		return nil, err
	}
	unlock := readLock(home)
	defer unlock()
	return load(home)
}

func load(home string) (*State, error) {
	path := filepath.Join(home, FileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("read config: %w", err)
		}
		// Nothing at the new path. An install predating the move to
		// ~/.qalum keeps its servers and connections instead of silently
		// coming up blank.
		adopted, aerr := adoptLegacy(path)
		if aerr != nil || adopted == nil {
			return DefaultState(), nil
		}
		data = adopted
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if s.Servers == nil {
		s.Servers = map[string]ServerEntry{}
	}
	if s.Connections == nil {
		s.Connections = map[string]ConnectionEntry{}
	}
	if s.RandomFallback == "" {
		s.RandomFallback = "reject"
	}
	// An address saved before addresses were normalized reads in the one form
	// from here on. One that cannot be normalized is left as it was: it is the
	// user's to fix, and rewriting it would hide what they typed.
	for name, e := range s.Servers {
		if host, err := NormalizeServerURL(e.Host); err == nil && host != e.Host {
			e.Host = host
			s.Servers[name] = e
		}
	}
	return &s, nil
}

// Save persists the state under the config home with mode 0600, replacing the
// file whole (writeAtomic) under the config lock.
//
// Save writes what the caller read, whenever it read it: a change another
// process saved in between is lost. A read-change-write is Update.
func Save(s *State) error {
	home, err := EnsureHome()
	if err != nil {
		return err
	}
	unlock, err := lockHome(home, true)
	if err != nil {
		return err
	}
	defer unlock()
	return save(home, s)
}

func save(home string, s *State) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(home, FileName), data, 0o600)
}

// StoreError is Update failing to read or to write the config, as opposed to
// the change it was asked to make refusing: Op is "load" or "save".
type StoreError struct {
	Op  string
	Err error
}

func (e *StoreError) Error() string { return e.Op + " config: " + e.Err.Error() }
func (e *StoreError) Unwrap() error { return e.Err }

// Update is the one way to change the user config: it takes the config lock,
// reads the state as it is now, hands it to change, and writes it back if
// change returns nil -- all while no other process (CLI or daemon) can read or
// write it. An error from change is returned as it is and nothing is written;
// failing to read or write is a *StoreError.
//
// change must not wait on anything but the state it is given: whoever else
// wants the config waits for it to return. Nor may it call Load, Save or
// Update: the lock is not reentrant, and they would wait for it forever.
func Update(change func(*State) error) error {
	home, err := EnsureHome()
	if err != nil {
		return &StoreError{Op: "save", Err: err}
	}
	unlock, err := lockHome(home, true)
	if err != nil {
		return &StoreError{Op: "save", Err: err}
	}
	defer unlock()
	s, err := load(home)
	if err != nil {
		return &StoreError{Op: "load", Err: err}
	}
	if err := change(s); err != nil {
		return err
	}
	if err := save(home, s); err != nil {
		return &StoreError{Op: "save", Err: err}
	}
	return nil
}

// --- Server CRUD ---

// AddServer saves a server. The name must be usable, the address is stored in
// its normalized form, and an address another saved server already has is
// refused.
func (s *State) AddServer(e ServerEntry) error {
	if err := ValidateServerName(e.Name); err != nil {
		return err
	}
	if _, ok := s.Servers[e.Name]; ok {
		return ErrAlreadyExists
	}
	host, err := NormalizeServerURL(e.Host)
	if err != nil {
		return err
	}
	if err := s.CheckHostFree(host, ""); err != nil {
		return err
	}
	e.Host = host
	s.Servers[e.Name] = e
	return nil
}

// SetServerHost changes a saved server's address, normalized, refusing one
// another saved server has.
func (s *State) SetServerHost(name, host string) error {
	e, ok := s.Servers[name]
	if !ok {
		return ErrNotFound
	}
	norm, err := NormalizeServerURL(host)
	if err != nil {
		return err
	}
	if err := s.CheckHostFree(norm, name); err != nil {
		return err
	}
	e.Host = norm
	s.Servers[name] = e
	return nil
}

func (s *State) RemoveServer(name string) error {
	if _, ok := s.Servers[name]; !ok {
		return ErrNotFound
	}
	delete(s.Servers, name)
	if s.CurrentServer == name {
		s.CurrentServer = ""
	}
	return nil
}

func (s *State) UseServer(name string) error {
	if _, ok := s.Servers[name]; !ok {
		return ErrNotFound
	}
	s.CurrentServer = name
	return nil
}

// --- Connection CRUD ---

func (s *State) AddConnection(c ConnectionEntry) error {
	if _, ok := s.Connections[c.Name]; ok {
		return ErrAlreadyExists
	}
	s.Connections[c.Name] = c
	return nil
}

func (s *State) RemoveConnection(name string) error {
	if _, ok := s.Connections[name]; !ok {
		return ErrNotFound
	}
	delete(s.Connections, name)
	// Invariant 11: removing a connection never releases a hostname. The
	// server registry (apps) is untouched here; only the local shortcut is
	// gone. No server API call is made from this function.
	return nil
}

// ErrInvalidConnectionName is a connection name that cannot be one: empty,
// or nothing but spaces -- what `config connection add` and the daemon API's
// `POST /connections` refuse.
var ErrInvalidConnectionName = errors.New("config: invalid connection name")

// ValidateConnectionName reports whether name can name a saved connection,
// by the rule the daemon API's `POST /connections` applies.
func ValidateConnectionName(name string) error {
	if strings.TrimSpace(name) == "" {
		return ErrInvalidConnectionName
	}
	return nil
}

// RenameConnection gives the connection old the name newName, keeping every
// setting. A name already saved is ErrAlreadyExists -- newName equal to old
// included -- and a missing old ErrNotFound. Only this file changes: what
// other files keep by the connection's name (remote.json, daemon-state.json)
// is moved by daemon.RenameConnection, which is what a command calls.
func (s *State) RenameConnection(old, newName string) error {
	if err := ValidateConnectionName(newName); err != nil {
		return err
	}
	c, ok := s.Connections[old]
	if !ok {
		return ErrNotFound
	}
	if _, ok := s.Connections[newName]; ok {
		return ErrAlreadyExists
	}
	delete(s.Connections, old)
	c.Name = newName
	s.Connections[newName] = c
	return nil
}

// adoptLegacy copies a pre-move config home into the new one and returns the
// state file's contents, or (nil, nil) when there is nothing to adopt.
//
// The whole home, not just the state file. Carrying `config` alone would leave
// the device key in `keys/` behind: the user would come up with all their
// servers listed and no way to reach any of them, and `login` -- which
// regenerates a key and needs an administrator to approve it -- would look like
// the remedy for what is really a moved file.
//
// Except `tokens.enc`, the encrypted token file of the credential store the
// 2026-09-06 redesign removed. Nothing reads it, so copying it would only put a
// second copy of old secrets where nothing manages them.
//
// A copy, not a move: an older build run afterwards still finds its files where
// it expects them. The two diverge from that point, which is the honest
// outcome and what the release note says.
func adoptLegacy(newPath string) ([]byte, error) {
	old := legacyHome()
	if old == "" {
		return nil, nil
	}
	if _, err := os.Stat(old); err != nil {
		return nil, nil
	}
	newHome := filepath.Dir(newPath)
	// `config.json` is excluded because it is not copied, it is renamed --
	// see below. Copying it as well would leave a stray file in the new home
	// under the old name, which is exactly the confusion the move is meant to
	// end.
	if err := copyTree(old, newHome, "config.json", "tokens.enc"); err != nil {
		return nil, err
	}
	// The state file was `config.json` there and is `config` here.
	if data, err := os.ReadFile(filepath.Join(old, "config.json")); err == nil {
		if err := os.WriteFile(newPath, data, 0o600); err != nil {
			return nil, err
		}
		return data, nil
	}
	data, err := os.ReadFile(newPath)
	if err != nil {
		return nil, nil
	}
	return data, nil
}

// copyTree copies src into dst, never overwriting a file that is already
// there. Anything already in the new home was put there by this version and
// is more current than what it is being migrated from.
func copyTree(src, dst string, skip ...string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	skipped := map[string]bool{}
	for _, n := range skip {
		skipped[n] = true
	}
	for _, e := range entries {
		if skipped[e.Name()] {
			continue
		}
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		if e.IsDir() {
			if err := copyTree(from, to); err != nil {
				return err
			}
			continue
		}
		if _, err := os.Stat(to); err == nil {
			continue
		}
		data, err := os.ReadFile(from)
		if err != nil {
			// One unreadable file must not abort the migration: the rest of
			// the home is still worth carrying across.
			continue
		}
		// 0600 regardless of what it had: these are private keys and tokens.
		if err := os.WriteFile(to, data, 0o600); err != nil {
			return err
		}
	}
	return nil
}
