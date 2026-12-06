package conformance

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

// permission_text_test.go keeps the console's words for the permissions in
// step with the server's definitions (AUTH-074). The server names a permission
// and its group and scope; what they are called in each of the three languages
// is web/console/src/locales/roles.ts. A permission added on the server without
// its words would show on the roles page as a bare code.

func TestEveryDefinedPermissionHasConsoleTextInEveryLanguage(t *testing.T) {
	path := filepath.Join(repoRoot(t), "web", "console", "src", "locales", "roles.ts")
	text := readFile(t, path)
	const languages = 3
	for _, d := range identity.PermissionDefinitions() {
		if n := strings.Count(text, "'"+string(d.Name)+"': {"); n != languages {
			t.Errorf("permission %s has text in %d of the %d languages in roles.ts", d.Name, n, languages)
		}
		if n := strings.Count(text, "  "+d.Group+": '"); n < languages {
			t.Errorf("group %s of %s has a name in %d of the %d languages", d.Group, d.Name, n, languages)
		}
		if n := strings.Count(text, " "+string(d.Scope)+": '"); n < languages {
			t.Errorf("scope %s of %s has a name in %d of the %d languages", d.Scope, d.Name, n, languages)
		}
		action := strings.TrimSuffix(string(d.Name)[strings.Index(string(d.Name), ":")+1:], ".any")
		if n := strings.Count(text, " "+action+": '"); n < languages {
			t.Errorf("action %s of %s has a name in %d of the %d languages", action, d.Name, n, languages)
		}
	}
}
