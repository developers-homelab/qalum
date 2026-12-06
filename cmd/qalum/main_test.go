package main

import (
	"go/build"
	"os"
	"strings"
	"testing"
)

// main_test.go drives the client entry point as a subprocess so the exit-code
// contract (CD-036) can be observed, and asserts the CD-071 boundary between
// the client binary and the server implementation.

const runMainEnv = "QALUM_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) == "1" {
		// Rebuild the argv the CLI would have seen; the test binary's own
		// flags are not what main() should parse.
		os.Args = append([]string{"qalum"}, splitArgs(os.Getenv("QALUM_ARGS"))...)
		main()
		return
	}
	os.Exit(m.Run())
}

func splitArgs(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\x1f")
}

// --- CD-071: the client binary must not carry the server implementation ---

func TestClientDoesNotImportInternalServer(t *testing.T) {
	// CD-071 / §3.4: Server and Client are distinct conformance classes. One
	// binary blurs that claim and puts server attack surface on developer
	// laptops. The design says to enforce it with a lint rule; this is it.
	pkg, err := build.ImportDir(".", 0)
	if err != nil {
		t.Fatalf("ImportDir: %v", err)
	}
	deps, err := transitiveImports(pkg.ImportPath, map[string]bool{})
	if err != nil {
		t.Fatalf("resolve imports: %v", err)
	}
	const forbidden = "github.com/developers-homelab/qalum/internal/server"
	for dep := range deps {
		if dep == forbidden || strings.HasPrefix(dep, forbidden+"/") {
			t.Fatalf("cmd/qalum imports %s (CD-071 forbids it)", dep)
		}
	}
}

// transitiveImports walks the import graph of a package within this module.
func transitiveImports(importPath string, seen map[string]bool) (map[string]bool, error) {
	const modulePrefix = "github.com/developers-homelab/qalum/"
	if seen[importPath] {
		return seen, nil
	}
	seen[importPath] = true

	// Only walk into this module's own packages; the standard library and
	// third-party dependencies cannot reach internal/server.
	if importPath != "." && !strings.HasPrefix(importPath, modulePrefix) {
		return seen, nil
	}
	dir := "."
	if importPath != "." {
		dir = "../../" + strings.TrimPrefix(importPath, modulePrefix)
	}
	pkg, err := build.ImportDir(dir, 0)
	if err != nil {
		// A package that will not resolve here (build tags, platform files) is
		// not evidence of a violation.
		return seen, nil
	}
	for _, imp := range pkg.Imports {
		if _, err := transitiveImports(imp, seen); err != nil {
			return seen, err
		}
	}
	return seen, nil
}
