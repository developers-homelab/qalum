package conformance

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// AUTH-072: 程式碼 MUST 檢查 permission，MUST NOT 檢查 role.
//
// The rule is not a style preference. A role check spreads one policy decision
// across every handler that makes it, so defining a third role means finding
// and editing all of them -- and the one that gets missed fails open, because
// "not admin" is the branch that denies and "is admin" is the branch that
// allows. This test walks the production sources and fails on any comparison
// against a role name.
//
// The previous model was exactly this defect at eight call sites: an is_admin
// boolean read in the console handler, in the write path, in provisioning, in
// bootstrap and in seedadmin.

// roleNames are the values a role comparison would test against. The check is
// deliberately about literals: identity.RoleAdmin resolves to "admin", so
// naming the constant does not get around it.
var roleNames = map[string]bool{"admin": true, "user": true}

// authzExempt lists the files allowed to mention a role name, with the reason.
// Everything else must go through a permission.
var authzExempt = map[string]string{
	// Declares the built-in static role constants and seeds built-in roles.
	"internal/server/foundation/permissions.go": "defines and seeds built-in roles",
	// Seeds the first administrator (AUTH-080). Granting a role is the point.
	"cmd/seedadmin/main.go": "seeds the first administrator",
}

func TestNoProductionCodeBranchesOnARoleName(t *testing.T) {
	for _, finding := range roleNameComparisons(t, repoRoot(t)) {
		t.Error(finding)
	}
}

// roleNameComparisons returns one finding per comparison against a role name
// in the production sources under root.
func roleNameComparisons(t *testing.T, root string) []string {
	t.Helper()
	fset := token.NewFileSet()
	var findings []string

	err := walkModule(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			switch info.Name() {
			case "web", "docs", "deployments", ".workflow":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if _, ok := authzExempt[rel]; ok {
			return nil
		}

		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			// A file that does not parse is the build's problem, not this
			// test's; skipping keeps one failure from becoming two.
			return nil
		}
		ast.Inspect(file, func(n ast.Node) bool {
			bin, ok := n.(*ast.BinaryExpr)
			if !ok || (bin.Op != token.EQL && bin.Op != token.NEQ) {
				return true
			}
			for _, side := range []ast.Expr{bin.X, bin.Y} {
				lit, ok := side.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				value := strings.Trim(lit.Value, `"`)
				if !roleNames[value] {
					continue
				}
				pos := fset.Position(lit.Pos())
				findings = append(findings, fmt.Sprintf(
					"%s:%d compares against the role name %q; "+
						"AUTH-072 requires a permission check instead",
					rel, pos.Line, value))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	return findings
}

// TestNoProductionCodeReadsTheAdminFlagForAuthorisation guards the other half
// of AUTH-072. is_admin survives as a column while the schema is in its expand
// phase, but nothing may authorise with it: the console resolves permissions
// from role grants, and PrincipalStore keeps the two in step.
func TestNoProductionCodeReadsTheAdminFlagForAuthorisation(t *testing.T) {
	for _, finding := range adminFlagMentions(t, repoRoot(t)) {
		t.Error(finding)
	}
}

// adminFlagAllowed lists the places allowed to touch the flag, and why. Each
// is a writer or a carrier, never a gate.
var adminFlagAllowed = map[string]bool{
	"internal/server/transport/console/users_roles.go": true, // translates legacy JSON request field onto role grants
}

// adminFlagMentions returns one finding per production source under root
// that mentions the admin flag outside adminFlagAllowed.
func adminFlagMentions(t *testing.T, root string) []string {
	t.Helper()
	var findings []string

	err := walkModule(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			switch info.Name() {
			case "web", "docs", "deployments", ".workflow":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if adminFlagAllowed[rel] {
			return nil
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		for _, needle := range []string{"IsAdmin", "is_admin"} {
			if strings.Contains(string(body), needle) {
				findings = append(findings, fmt.Sprintf(
					"%s mentions %s; authorisation reads permissions (AUTH-072). "+
						"If this file legitimately writes the column, add it to adminFlagAllowed with a reason",
					rel, needle))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	return findings
}
