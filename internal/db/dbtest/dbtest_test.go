package dbtest

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestSchemaNamesCarryTheProcessSoParallelPackagesDoNotCollide(t *testing.T) {
	// go test runs each package as its own process; two of them reading the
	// same clock tick named their first database alike ("database exists").
	a, b := uniqueName(), uniqueName()
	if a == b {
		t.Fatalf("two names in one process are equal: %q", a)
	}
	pid := "_" + strconv.Itoa(os.Getpid()) + "_"
	if !strings.Contains(a, pid) {
		t.Fatalf("name %q does not carry this process's id %q", a, pid)
	}
	if len(a) > 63 {
		t.Fatalf("name %q is longer than PostgreSQL's 63-byte identifier limit", a)
	}
}
