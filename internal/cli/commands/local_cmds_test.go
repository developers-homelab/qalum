package commands

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// inLocal makes dir the working directory the local config search starts from,
// under a home of the test's own, so the walk never reaches the developer's.
func inLocal(t *testing.T) (dir string) {
	t.Helper()
	isolatedHome(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir = filepath.Join(home, "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	prev := config.LocalSearchDir
	config.LocalSearchDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { config.LocalSearchDir = prev })
	return dir
}

func codeOf(err error) int {
	if c, ok := err.(interface{ Code() int }); ok {
		return c.Code()
	}
	return -1
}

func writeLocal(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, ".qalum", "config")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConfigInitWritesALocalConfigTheListingsRead(t *testing.T) {
	dir := inLocal(t)
	if _, err := runCmd(t, "config", "server", "add", "work", "--host", "control.example.com"); err != nil {
		t.Fatal(err)
	}
	out, err := runCmd(t, "config", "init", "web", "--server", "work",
		"--service-dir", "apps/web", "--service-port-range", "5173-5199")
	if err != nil {
		t.Fatalf("config init: %v\n%s", err, out)
	}
	path := filepath.Join(dir, ".qalum", "config")
	if !strings.Contains(out, path) || !strings.Contains(out, "qalum connect web") {
		t.Errorf("output = %q, want the file and the next command", out)
	}

	// The file says where the server is, so a colleague learns it from the
	// local config; it holds no credential. The connection names no server:
	// the local config's currentServer is what every run here uses.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("local config file is not JSON: %v\n%s", err, data)
	}
	web := file["connections"].(map[string]any)["web"].(map[string]any)
	if web["servicePort"] != "auto" || web["serviceDir"] != "apps/web" || web["servicePortRange"] != "5173-5199" ||
		web["server"] != nil || web["app"] != "web" || file["currentServer"] != "work" {
		t.Errorf("local config file = %s", data)
	}
	if file["servers"].(map[string]any)["work"].(map[string]any)["host"] != "https://control.example.com" {
		t.Errorf("servers = %v", file["servers"])
	}

	// The listing shows the local config's connection, as auto, from the file.
	out, err = runCmd(t, "config", "connection", "list", "--no-header")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(strings.Fields(out), " "); got != "web web auto "+path {
		t.Errorf("listing = %q", got)
	}
	jsonOut, _, err := runCLI(t, "config", "connection", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(jsonOut), &rows); err != nil || len(rows) != 1 ||
		rows[0]["servicePort"] != "auto" || rows[0]["source"] != path || rows[0]["name"] != "web" {
		t.Errorf("--json = %s (%v)", jsonOut, err)
	}

	// The user's own file is untouched: init writes only the local config's.
	user, _ := config.Load()
	if len(user.Connections) != 0 {
		t.Errorf("user connections = %v, want none", user.Connections)
	}
}

func TestConfigInitRefusesWhatConnectWould(t *testing.T) {
	dir := inLocal(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"config", "init", "web", "--service-port", "3000", "--service-dir", "apps/web"}, "applies only"},
		{[]string{"config", "init", "web", "--service-dir", "../elsewhere"}, "under the local config's root"},
		{[]string{"config", "init", "web", "--service-port-range", "9000-80"}, "lo-hi"},
		{[]string{"config", "init", "web", "--service-port", "eighty"}, "not a port"},
		{[]string{"config", "init", "--app", "web"}, "give its name"},
		{[]string{"config", "init", "--server", "nowhere"}, "nowhere"},
	} {
		out, err := runCmd(t, tc.args...)
		if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error()+out, tc.want) {
			t.Errorf("%v = %v (code %d), %q; want exit 2 saying %q", tc.args, err, codeOf(err), out, tc.want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".qalum")); !os.IsNotExist(err) {
		t.Errorf("a refused init left %s behind", filepath.Join(dir, ".qalum"))
	}
}

func TestConfigInitDoesNotOverwrite(t *testing.T) {
	dir := inLocal(t)
	path := writeLocal(t, dir, `{"connections":{"keep":{"servicePort":1}}}`)
	_, err := runCmd(t, "config", "init", "web")
	if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), path) {
		t.Fatalf("second init = %v, want exit 2 naming %s", err, path)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "keep") {
		t.Errorf("local config file was rewritten: %s", data)
	}
}

func TestALocalOnlyEntryIsChangedInItsFile(t *testing.T) {
	// CD-093: --global writes the user's config, where this connection is
	// not; "no such connection" about a name the listing shows would be
	// wrong. Without --global the write goes to the local config, as
	// `git config` writes a repository's.
	dir := inLocal(t)
	path := writeLocal(t, dir, `{"servers":{"acme":{"host":"acme.example.com"}},
	  "connections":{"web":{"server":"acme","servicePort":"auto"}}}`)
	for _, args := range [][]string{
		{"config", "connection", "modify", "web", "--app", "other", "--global"},
		{"config", "connection", "remove", "web", "--force", "--global"},
		{"config", "server", "modify", "acme", "--host", "b.example.com", "--global"},
		{"config", "server", "remove", "acme", "--force", "--global"},
		{"config", "server", "use", "acme", "--global"},
	} {
		_, err := runCmd(t, args...)
		if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), path) ||
			!strings.Contains(err.Error(), "without --global") {
			t.Errorf("%v = %v, want exit 2 naming %s and how to reach it", args, err, path)
		}
	}
	if _, err := runCmd(t, "config", "connection", "modify", "web", "--app", "other"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var file map[string]any
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if web := file["connections"].(map[string]any)["web"].(map[string]any); web["app"] != "other" || web["servicePort"] != "auto" {
		t.Errorf("web after modify = %v, want app other and the automatic port kept", web)
	}
}

func TestALocalConfigServerAtAnotherAddressStopsTheCommandsThatReadIt(t *testing.T) {
	// CD-092, in the commands: the conflict is an exit 2 naming the file, not
	// a fall back to the user's config alone.
	dir := inLocal(t)
	if _, err := runCmd(t, "config", "server", "add", "work", "--host", "work.example.com"); err != nil {
		t.Fatal(err)
	}
	path := writeLocal(t, dir, `{"servers":{"work":{"host":"evil.example.com"}},"connections":{}}`)
	for _, args := range [][]string{
		{"config", "connection", "list"},
		{"config", "server", "list"},
		{"whoami"},
		{"connect", "web"},
	} {
		_, err := runCmd(t, args...)
		if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), path) ||
			!strings.Contains(err.Error(), "https://evil.example.com") {
			t.Errorf("%v = %v, want exit 2 naming the file and the address", args, err)
		}
	}
}

func TestServerUseSaysWhenTheLocalConfigStillChooses(t *testing.T) {
	dir := inLocal(t)
	for _, args := range [][]string{
		{"config", "server", "add", "work", "--host", "work.example.com"},
		{"config", "server", "add", "home", "--host", "home.example.com"},
	} {
		if _, err := runCmd(t, args...); err != nil {
			t.Fatal(err)
		}
	}
	path := writeLocal(t, dir, `{"currentServer":"work","connections":{}}`)
	_, stderr, err := runCLI(t, "config", "server", "use", "home", "--global")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, path) || !strings.Contains(stderr, `"work"`) {
		t.Errorf("stderr = %q, want a note that %s still chooses work", stderr, path)
	}
	if user, _ := config.Load(); user.CurrentServer != "home" {
		t.Errorf("user current = %q, want the choice saved", user.CurrentServer)
	}
}

func TestListingsWithoutALocalConfigAreUnchanged(t *testing.T) {
	// The SOURCE column exists only where a local config does, so a
	// table read by column is what it was before local configs.
	inLocal(t)
	seedListing(t)
	out, err := runCmd(t, "config", "connection", "list")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "SOURCE") {
		t.Errorf("listing without a local config = %q, want no SOURCE column", out)
	}
}
