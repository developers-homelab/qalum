package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// lock.go keeps two processes from losing each other's changes to the user
// config (D3). The CLI and the daemon both write it -- the CLI for its own
// commands, the daemon for the clients of its API -- and each write is a read,
// a change and a write back: without a lock, the second of two writers saves
// the state it read before the first one's change, and that change is gone.
//
// The lock is a file of its own beside the config, never the config itself:
// the config is replaced by a rename on every write (writeAtomic), and a lock
// held on the file that was replaced protects nothing. Writers take it
// exclusively for the whole read-change-write; readers take it shared, so a
// reader never has the file open while a writer renames over it -- which
// Windows refuses -- and never reads one half written.

// LockFileName is the lock beside the config file.
const LockFileName = "config.lock"

// lockHome takes the config home's lock, exclusive or shared, and returns what
// releases it. It waits as long as another process holds it: every holder
// holds it only for one read-change-write, which takes milliseconds.
func lockHome(home string, exclusive bool) (func(), error) {
	return lockAt(home, LockFileName, "the config", exclusive)
}

// readLock is the shared lock a reader takes, or nothing when there is no
// config home yet: a question asked before anything was ever saved must not
// create the home to ask it, and there is nothing to read there anyway.
func readLock(home string) func() {
	return readLockAt(home, LockFileName, "the config")
}

// Lock takes the lock file name in the config home, exclusive or shared, for
// another file there that the CLI and the daemon both rewrite (remote.json),
// and returns what releases it. It is the mechanism above with a lock file of
// its own per guarded file, so a writer of one never waits on -- or deadlocks
// with -- a writer of another.
func Lock(home, name string, exclusive bool) (func(), error) {
	return lockAt(home, name, name, exclusive)
}

// ReadLock is Lock for a reader, with readLock's rules: nothing when the home
// does not exist yet, or when the lock cannot be taken.
func ReadLock(home, name string) func() {
	return readLockAt(home, name, name)
}

// WriteAtomic is writeAtomic for another file of the config home.
func WriteAtomic(path string, data []byte, mode os.FileMode) error {
	return writeAtomic(path, data, mode)
}

func lockAt(home, name, what string, exclusive bool) (func(), error) {
	f, err := os.OpenFile(filepath.Join(home, name), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s lock: %w", what, err)
	}
	if err := lockFile(f, exclusive); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", what, err)
	}
	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, nil
}

func readLockAt(home, name, what string) func() {
	if _, err := os.Stat(home); errors.Is(err, os.ErrNotExist) {
		return func() {}
	}
	unlock, err := lockAt(home, name, what, false)
	if err != nil {
		// A home this user cannot write -- mounted read-only, say -- still
		// reads; nobody else can be writing it either.
		return func() {}
	}
	return unlock
}

// writeAtomic replaces path with data through a temporary file in the same
// directory and a rename, so a reader sees the old file or the new one and
// never a partial write, and a crash mid-write leaves the old one in place.
func writeAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	// POSIX only; on Windows the file takes the directory's ACL, as the
	// config always has.
	_ = tmp.Chmod(mode)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
