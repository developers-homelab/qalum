package conformance

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The existing check runs one way: every test the checklist names must exist.
// That catches a citation pointing at nothing. It cannot catch a requirement
// that was never written down, because a row that does not exist has no
// citation to check — and an absent row can never fail.
//
// Both requirements this project shipped unimplemented went out that way.
// `connect` background-by-default was in the C3 milestone list and not in the
// checklist. LIM-001 is in a milestone list and has no row here either: the
// LIM rows cover LIM-002 twice and LIM-004 once, and stop. Nobody skipped a
// check in either case. The line was never transcribed, so the gate had
// nothing to look at and reported success.
//
// This test runs the other way: every requirement ID in the specifications
// must appear somewhere in the checklist.

var (
	reqID    = regexp.MustCompile(`\*\*([A-Z]{2,4}-\d{3})\*\*`)
	specDirs = "docs/design"
	specs    = []string{
		"QALUM-Edge-Proxy-Specification-v0.1.md",
		"DESIGN.qalum-cli.md",
		"DESIGN.qalum-identity.md",
		"DESIGN.qalum-console.md",
		"DESIGN.qalum-remote.md",
		"DESIGN.qalum-settings.md",
	}
)

// TestEveryRequirementAppearsInTheChecklist is the inverse of
// TestEveryTestNamedInTheChecklistExists.
//
// A requirement may legitimately be recorded as unimplemented or as a
// deployment obligation — what it may not be is absent, because absence is
// indistinguishable from an oversight and reads as coverage.
func TestEveryRequirementAppearsInTheChecklist(t *testing.T) {
	root := repoRoot(t)
	checklist := readFile(t, filepath.Join(root, specDirs, "CONFORMANCE-CHECKLIST.md"))

	// A requirement counts as recorded if the checklist mentions its ID, or if
	// a document the checklist points at records it as open. Both are honest;
	// silence is not.
	extra := ""
	for _, f := range []string{"OPEN-QUESTIONS.md"} {
		p := filepath.Join(root, specDirs, f)
		if _, err := os.Stat(p); err == nil {
			extra += readFile(t, p)
		}
	}
	recorded := checklist + extra

	var missing []string
	seen := map[string]bool{}
	for _, spec := range specs {
		body := readFile(t, filepath.Join(root, specDirs, spec))
		for _, m := range reqID.FindAllStringSubmatch(body, -1) {
			id := m[1]
			if seen[id] {
				continue
			}
			seen[id] = true
			if !strings.Contains(recorded, id) {
				missing = append(missing, id)
			}
		}
	}
	sort.Strings(missing)

	if len(missing) == 0 {
		return
	}
	byPrefix := map[string][]string{}
	for _, id := range missing {
		byPrefix[strings.SplitN(id, "-", 2)[0]] = append(byPrefix[strings.SplitN(id, "-", 2)[0]], id)
	}
	prefixes := make([]string, 0, len(byPrefix))
	for p := range byPrefix {
		prefixes = append(prefixes, p)
	}
	sort.Strings(prefixes)

	var b strings.Builder
	fmt.Fprintf(&b, "%d of %d requirements have no row in CONFORMANCE-CHECKLIST.md.\n\n", len(missing), len(seen))
	for _, p := range prefixes {
		fmt.Fprintf(&b, "  %-5s %3d  %s\n", p, len(byPrefix[p]), strings.Join(byPrefix[p], " "))
	}
	b.WriteString("\nA requirement with no row cannot fail a check, so the checklist reports " +
		"success for work that was never done. Give each one a row — including the ones " +
		"that are unimplemented, deferred, or a deployment obligation, which are all " +
		"honest answers. Silence is not.")
	t.Fatal(b.String())
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}
