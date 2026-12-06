package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestEndpointIsDerivedFromTheConfigHomeAsTheAPISays(t *testing.T) {
	// The Windows scope is the first 4 bytes of SHA-256 over the path's UTF-8:
	// sha256("C:\Users\me\.qalum") starts 6e444bb9.
	got, err := endpointFor("windows", `C:\Users\me\.qalum`)
	if err != nil || got != `\\.\pipe\qalum-daemon-6e444bb9` {
		t.Errorf("windows: %q, %v", got, err)
	}
	for _, goos := range []string{"linux", "darwin"} {
		got, err := endpointFor(goos, "/home/me/.qalum")
		if err != nil || got != "/home/me/.qalum/run/daemon.sock" {
			t.Errorf("%s: %q, %v", goos, got, err)
		}
	}
}

func TestEndpointRefusesASocketPathPastThePlatformLimit(t *testing.T) {
	suffix := len("/run/daemon.sock")
	for goos, limit := range map[string]int{"linux": 107, "darwin": 103} {
		fits := "/" + strings.Repeat("a", limit-suffix-1)
		if p, err := endpointFor(goos, fits); err != nil || len(p) != limit {
			t.Errorf("%s: a %d-byte path: %q, %v", goos, limit, p, err)
		}
		if _, err := endpointFor(goos, fits+"a"); err == nil || !strings.Contains(err.Error(), "QALUM_CONFIG_HOME") {
			t.Errorf("%s: a %d-byte path: %v, want a refusal naming QALUM_CONFIG_HOME", goos, limit+1, err)
		}
	}
}

func TestConfigHomeIsTheVariableOrDotQalumAbsoluteAndCleaned(t *testing.T) {
	home := func() (string, error) { return testDir("users", "me"), nil }
	vars := map[string]string{}
	getenv := func(k string) string { return vars[k] }

	got, err := configHome(getenv, home)
	if err != nil || got != testDir("users", "me", ".qalum") {
		t.Errorf("without QALUM_CONFIG_HOME: %q, %v", got, err)
	}

	vars["QALUM_CONFIG_HOME"] = testDir("data", "x", "..", "ph") + string(filepath.Separator)
	got, err = configHome(getenv, home)
	if err != nil || got != testDir("data", "ph") {
		t.Errorf("QALUM_CONFIG_HOME: %q, %v", got, err)
	}

	delete(vars, "QALUM_CONFIG_HOME")
	if _, err := configHome(getenv, func() (string, error) { return "", errors.New("no home") }); err == nil {
		t.Error("no home directory and no QALUM_CONFIG_HOME must be an error")
	}
}
