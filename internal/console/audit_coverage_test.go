package console

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// audit_coverage_test.go is CN-086's tripwire. The 2026-11-11 inventory found
// five state changes that left no audit row; each had been added without
// anybody asking which event it writes. Every write route registered in
// handler.go must be a row of CN-086's table, and every row must still be a
// route, so a new route cannot arrive without its event being decided and
// written down.

// methodsCheckedInside are routes whose method is enforced in the handler
// rather than at registration, so handler.go does not say it. Only the ones
// that change state are listed; the rest are reads.
var methodsCheckedInside = map[string][]string{
	"/auth/login":         {"POST"},
	"/auth/refresh":       {"POST"},
	"/auth/logout":        {"POST"},
	"/auth/oidc/callback": {"GET"}, // a GET that signs somebody in
	"/auth/oidc/create":   {"POST"},
	"/auth/oidc/bind":     {"POST"},
	// Both dispatch on the method inside one handler.
	"/admin/permission-grants": {"PUT"},
	"/settings":                {"PUT"},
}

var (
	registration = regexp.MustCompile(`mux\.HandleFunc\(PathPrefix\+"([^"]+)"`)
	writeMethod  = regexp.MustCompile(`http\.Method(Post|Put|Patch|Delete)\b`)
	tableRow     = regexp.MustCompile("(?m)^\\| (GET|POST|PUT|PATCH|DELETE) \\| `([^`]+)` \\|")
)

func writeRoutesInHandler(t *testing.T) []string {
	t.Helper()
	src, err := os.ReadFile("handler.go")
	if err != nil {
		t.Fatalf("read handler.go: %v", err)
	}
	text := string(src)
	locs := registration.FindAllStringSubmatchIndex(text, -1)
	var routes []string
	for i, loc := range locs {
		end := len(text)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		path := "/" + text[loc[2]:loc[3]]
		if methods, ok := methodsCheckedInside[path]; ok {
			for _, m := range methods {
				routes = append(routes, m+" "+path)
			}
			continue
		}
		for _, m := range writeMethod.FindAllStringSubmatch(text[loc[0]:end], -1) {
			routes = append(routes, strings.ToUpper(m[1])+" "+path)
		}
	}
	return routes
}

func cn086Rows(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("../../docs/design/DESIGN.qalum-console.md")
	if err != nil {
		t.Fatalf("read the console design: %v", err)
	}
	doc := string(raw)
	start := strings.Index(doc, "**CN-086**")
	if start < 0 {
		t.Fatal("the console design has no CN-086")
	}
	section := doc[start:]
	if end := strings.Index(section, "\n### "); end >= 0 {
		section = section[:end]
	}
	if end := strings.Index(section, "\n## "); end >= 0 {
		section = section[:end]
	}
	var rows []string
	for _, m := range tableRow.FindAllStringSubmatch(section, -1) {
		rows = append(rows, m[1]+" "+m[2])
	}
	return rows
}

func TestEveryWriteRouteHasAnAuditEvent(t *testing.T) {
	routes := writeRoutesInHandler(t)
	rows := cn086Rows(t)
	if len(routes) < 30 || len(rows) < 30 {
		t.Fatalf("found %d write routes and %d table rows; the parse has stopped matching", len(routes), len(rows))
	}
	inTable := map[string]bool{}
	for _, r := range rows {
		inTable[r] = true
	}
	registered := map[string]bool{}
	for _, r := range routes {
		registered[r] = true
	}
	var missing, stale []string
	for r := range registered {
		if !inTable[r] {
			missing = append(missing, r)
		}
	}
	for r := range inTable {
		if !registered[r] {
			stale = append(stale, r)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("write routes with no row in CN-086's table (decide the audit event, then add the row): %v", missing)
	}
	if len(stale) > 0 {
		t.Errorf("CN-086 rows naming no registered write route: %v", stale)
	}
}
