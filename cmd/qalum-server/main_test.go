package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestParseMigrationOnly(t *testing.T) {
	args, err := parseArgs([]string{"-migrate"}, new(bytes.Buffer))
	if err != nil || !args.migrateOnly || args.showVersion {
		t.Fatalf("parse -migrate: %+v, %v", args, err)
	}
}

// main_test.go drives the server entry point as a subprocess so the os.Exit
// paths can be observed. CFG-003 requires a fail-fast with a specific,
// actionable message rather than a degraded start, and that is an exit-code
// contract as much as a log line.

const (
	runMainEnv = "QALUM_TEST_RUN_MAIN"
	// runArgsEnv carries the argv the child should hand to main(). It cannot
	// be passed on the command line: the child is this test binary, so its own
	// -test.* flags are already in os.Args and main()'s flag set would reject
	// them.
	runArgsEnv = "QALUM_TEST_ARGS"
	argsSep    = ""
)

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) == "1" {
		argv := []string{os.Args[0]}
		if raw := os.Getenv(runArgsEnv); raw != "" {
			argv = append(argv, strings.Split(raw, argsSep)...)
		}
		os.Args = argv
		main()
		return
	}
	os.Exit(m.Run())
}
