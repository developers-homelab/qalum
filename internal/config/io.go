package config

import (
	"bytes"
	"errors"
	"io"
	"os"

	"gopkg.in/yaml.v3"
)

// readFile is a thin wrapper so tests can stub filesystem access.
var readFile = func(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// errNotExist mirrors os.ErrNotExist for the stub.
var errNotExist = os.ErrNotExist

// parseYAML decodes data into target and refuses keys the schema does not have.
//
// It used to accept them silently. A key under the wrong section, or a section
// whose name is a typo, then did nothing at all and everything in it fell back
// to defaults -- with no error, no warning, and a config file that reads as if
// the setting were in force. That is the machinery behind an entire class of
// "I set it and it had no effect", and it is invisible from the outside: the
// only way to find out is to test the behaviour and be surprised.
//
// KnownFields makes the mistake loud at the only moment it can still be fixed
// cheaply, which is startup.
func parseYAML(data []byte, target *Config) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(target); err != nil {
		if errors.Is(err, io.EOF) {
			return nil // an empty file is a valid config: all defaults
		}
		return err
	}
	return nil
}

// DefaultPath returns the conventional config path. Kept separate so tests
// can override. Empty means "no file, use defaults".
func DefaultPath() string {
	// QALUM_SERVER_CONFIG is the documented override; absent → defaults.
	return os.Getenv("QALUM_SERVER_CONFIG")
}

// SetReadFile overrides the file reader; intended for tests. Returns a
// restore function that takes no arguments so callers can `defer restore()`.
func SetReadFile(f func(string) ([]byte, error)) func() {
	old := readFile
	readFile = f
	return func() { readFile = old }
}

var _ = errors.New
