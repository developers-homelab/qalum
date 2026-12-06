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

// local_write_cmds_test.go: which config a command writes (CD-093), by the
// rules of `git config`. Under a local config the local config, --global the
// user's own, --local the local config's; where there is no local config the user's own, and
// --local there is refused (or, when somebody can be asked, offers to init).

// readLocalJSON returns a local config as generic JSON.
func readLocalJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("%s is not JSON: %v\n%s", path, err, data)
	}
	return file
}

func mustRun(t *testing.T, args ...string) string {
	t.Helper()
	out, err := runCmd(t, args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

func TestUnderALocalConfigWritesGoToIt(t *testing.T) {
	dir := inLocal(t)
	mustRun(t, "config", "init")
	path := filepath.Join(dir, ".qalum", "config")

	mustRun(t, "config", "server", "add", "acme", "--host", "acme.example.com")
	mustRun(t, "config", "server", "use", "acme")
	mustRun(t, "config", "connection", "add", "web", "--app", "shop",
		"--service-port", "auto", "--service-dir", "apps/web", "--service-port-range", "5173-5199")
	mustRun(t, "config", "connection", "add", "api", "--service-port", "8080", "--local")
	mustRun(t, "config", "connection", "remove", "api", "--force")

	file := readLocalJSON(t, path)
	web, _ := file["connections"].(map[string]any)["web"].(map[string]any)
	if file["currentServer"] != "acme" || file["servers"].(map[string]any)["acme"].(map[string]any)["host"] != "https://acme.example.com" ||
		web["servicePort"] != "auto" || web["serviceDir"] != "apps/web" || web["servicePortRange"] != "5173-5199" ||
		web["app"] != "shop" || web["server"] != nil {
		t.Fatalf("local config = %v", file)
	}
	if _, ok := file["connections"].(map[string]any)["api"]; ok {
		t.Errorf("api was removed and is still there: %v", file)
	}

	// modify: a fixed port takes the automatic one's place, and what only
	// narrowed it goes with it.
	mustRun(t, "config", "connection", "modify", "web", "--service-port", "3000")
	web = readLocalJSON(t, path)["connections"].(map[string]any)["web"].(map[string]any)
	if web["servicePort"] != float64(3000) || web["serviceDir"] != nil || web["servicePortRange"] != nil {
		t.Errorf("web after modify = %v, want port 3000 and nothing automatic", web)
	}
	mustRun(t, "config", "server", "modify", "acme", "--host", "acme2.example.com")
	if h := readLocalJSON(t, path)["servers"].(map[string]any)["acme"].(map[string]any)["host"]; h != "https://acme2.example.com" {
		t.Errorf("acme host = %v", h)
	}
	if out := mustRun(t, "config", "connection", "list", "--no-header"); strings.Join(strings.Fields(out), " ") != "web shop 3000 "+path {
		t.Errorf("listing = %q", out)
	}
	if user, _ := config.Load(); len(user.Servers) != 0 || len(user.Connections) != 0 || user.CurrentServer != "" {
		t.Errorf("user config = %+v, want it untouched", user)
	}

	mustRun(t, "config", "server", "remove", "acme", "--force")
	file = readLocalJSON(t, path)
	if _, ok := file["servers"]; ok || file["currentServer"] != nil {
		t.Errorf("after removing acme the local config still has it: %v", file)
	}
}

func TestOutsideALocalConfigWritesGoToTheUserConfig(t *testing.T) {
	inLocal(t) // a working directory with no local config above it
	mustRun(t, "config", "server", "add", "work", "--host", "work.example.com")
	mustRun(t, "config", "server", "use", "work")
	mustRun(t, "config", "connection", "add", "web", "--service-port", "3000")
	user, _ := config.Load()
	if user.Servers["work"].Host != "https://work.example.com" || user.CurrentServer != "work" ||
		user.Connections["web"].Name != "web" {
		t.Errorf("user config = %+v", user)
	}
}

func TestGlobalWritesTheUserConfigUnderALocalConfig(t *testing.T) {
	dir := inLocal(t)
	path := writeLocal(t, dir, `{"connections":{}}`)
	mustRun(t, "config", "server", "add", "work", "--host", "work.example.com", "--global")
	mustRun(t, "config", "connection", "add", "web", "--service-port", "3000", "--global")
	mustRun(t, "config", "connection", "modify", "web", "--app", "x", "--global")
	if data, _ := os.ReadFile(path); string(data) != `{"connections":{}}` {
		t.Errorf("local config written with --global: %s", data)
	}
	user, _ := config.Load()
	if user.Servers["work"].Host != "https://work.example.com" || user.Connections["web"].App != "x" {
		t.Errorf("user config = %+v", user)
	}
}

func TestLocalWithoutALocalConfigIsRefusedWhenNobodyCanBeAsked(t *testing.T) {
	dir := inLocal(t)
	for _, args := range [][]string{
		{"config", "server", "add", "acme", "--host", "acme.example.com", "--local"},
		{"config", "server", "use", "acme", "--local"},
		{"config", "server", "modify", "acme", "--host", "b.example.com", "--local"},
		{"config", "server", "remove", "acme", "--local", "--force"},
		{"config", "server", "list", "--local"},
		{"config", "connection", "add", "web", "--service-port", "3000", "--local"},
		{"config", "connection", "modify", "web", "--app", "x", "--local"},
		{"config", "connection", "remove", "web", "--local", "--force"},
		{"config", "connection", "list", "--local"},
		{"connect", "web", "--service-port", "3000", "--local"},
	} {
		_, err := runCmd(t, args...)
		if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), dir) ||
			!strings.Contains(err.Error(), "config init") {
			t.Errorf("%v = %v (code %d), want exit 2 naming %s and config init", args, err, codeOf(err), dir)
		}
	}
	if user, _ := config.Load(); len(user.Servers) != 0 || len(user.Connections) != 0 {
		t.Errorf("a refused --local write reached the user config: %+v", user)
	}
	if _, err := os.Stat(filepath.Join(dir, ".qalum")); !os.IsNotExist(err) {
		t.Errorf("a refused --local write created %s", filepath.Join(dir, ".qalum"))
	}
}

func TestLocalWithoutALocalConfigAsksWhetherToInit(t *testing.T) {
	dir := inLocal(t)
	path := filepath.Join(dir, ".qalum", "config")

	// No: refused as when nobody can be asked, and nothing is created. The
	// same for connect, before any tunnel opens.
	for _, args := range [][]string{
		{"--interactive", "config", "server", "add", "acme", "--host", "acme.example.com", "--local"},
		{"--interactive", "connect", "web", "--service-port", "3000", "--local"},
	} {
		out, err := runCmdWithInput(t, "n\n", args...)
		if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), "config init") ||
			!strings.Contains(out, "Create one here") {
			t.Errorf("%v answered no = %v, %q; want the question, then exit 2", args, err, out)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a no created %s", path)
	}

	// Yes: the local config is created here, as config init would, and the
	// write goes into it.
	out, err := runCmdWithInput(t, "y\n", "--interactive", "config", "server", "add", "acme", "--host", "acme.example.com", "--local")
	if err != nil {
		t.Fatalf("answered yes: %v\n%s", err, out)
	}
	if !strings.Contains(out, path) {
		t.Errorf("output = %q, want it to say %s was created", out, path)
	}
	if h := readLocalJSON(t, path)["servers"].(map[string]any)["acme"].(map[string]any)["host"]; h != "https://acme.example.com" {
		t.Errorf("acme in the new local config = %v", h)
	}
	if user, _ := config.Load(); len(user.Servers) != 0 {
		t.Errorf("the user config got %v", user.Servers)
	}
}

func TestGlobalAndLocalTogetherAreRefused(t *testing.T) {
	isolatedHome(t)
	for _, args := range [][]string{
		{"config", "server", "add", "a", "--host", "a.example.com", "--global", "--local"},
		{"config", "connection", "list", "--global", "--local"},
		{"connect", "web", "--service-port", "3000", "--global", "--local"},
	} {
		_, err := runCmd(t, args...)
		if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Errorf("%v = %v, want exit 2: mutually exclusive", args, err)
		}
	}
}

func TestListGlobalOrLocalShowsThatOneFile(t *testing.T) {
	// As `git config --list --global|--local`.
	dir := inLocal(t)
	mustRun(t, "config", "connection", "add", "mine", "--service-port", "3000")
	path := writeLocal(t, dir, `{"connections":{"web":{"servicePort":4000}}}`)

	if got := strings.Join(strings.Fields(mustRun(t, "config", "connection", "list", "--no-header")), " "); got !=
		"mine 3000 user web 4000 "+path {
		t.Errorf("merged listing = %q", got)
	}
	global := mustRun(t, "config", "connection", "list", "--global")
	if !strings.Contains(global, "mine") || strings.Contains(global, "web") || strings.Contains(global, "SOURCE") {
		t.Errorf("--global = %q, want only mine and no SOURCE column", global)
	}
	local := mustRun(t, "config", "connection", "list", "--local", "--no-header")
	if !strings.Contains(local, "web") || strings.Contains(local, "mine") || !strings.Contains(local, path) {
		t.Errorf("--local = %q, want only web, from %s", local, path)
	}
	jsonOut, _, err := runCLI(t, "config", "connection", "list", "--local", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(jsonOut), &rows); err != nil || len(rows) != 1 || rows[0]["source"] != path {
		t.Errorf("--local --json = %s (%v)", jsonOut, err)
	}
}

func TestALocalConfigWriteRecordsAUsersServerItNames(t *testing.T) {
	// As `config init --server` does: the file says where the server is, so
	// whoever clones the local config learns it; the key stays theirs to get.
	dir := inLocal(t)
	mustRun(t, "config", "server", "add", "work", "--host", "work.example.com")
	mustRun(t, "config", "server", "add", "home", "--host", "home.example.com")
	path := writeLocal(t, dir, `{"servers":{"office":{"host":"work.example.com"}},"connections":{}}`)

	mustRun(t, "config", "server", "use", "home")
	file := readLocalJSON(t, path)
	servers := file["servers"].(map[string]any)
	if servers["home"].(map[string]any)["host"] != "https://home.example.com" || len(servers) != 2 ||
		file["currentServer"] != "home" {
		t.Errorf("local config = %v", file)
	}
	// The local config already has the user's `work` under its own name, `office`:
	// it is that one, and is not added twice.
	mustRun(t, "config", "server", "use", "work")
	file = readLocalJSON(t, path)
	if servers := file["servers"].(map[string]any); len(servers) != 2 || file["currentServer"] != "office" {
		t.Errorf("local config = %v", file)
	}
	if user, _ := config.Load(); user.CurrentServer != "" || len(user.Connections) != 0 {
		t.Errorf("the local config writes reached the user config: %+v", user)
	}
}

func TestALocalConfigWriteRefusesAServerThatWouldStopEveryCommand(t *testing.T) {
	// CD-092: the local config naming the user's `work` at another address stops
	// every command here; a write must not be how such a file is made.
	dir := inLocal(t)
	mustRun(t, "config", "server", "add", "work", "--host", "work.example.com")
	path := writeLocal(t, dir, `{"connections":{}}`)
	_, err := runCmd(t, "config", "server", "add", "work", "--host", "evil.example.com")
	if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), path) ||
		!strings.Contains(err.Error(), "https://evil.example.com") {
		t.Fatalf("add = %v, want exit 2 naming the file and the address", err)
	}
	if data, _ := os.ReadFile(path); string(data) != `{"connections":{}}` {
		t.Errorf("the refused write changed the local config: %s", data)
	}
}

func TestAUserOnlyEntryUnderALocalConfigSaysToAddGlobal(t *testing.T) {
	dir := inLocal(t)
	mustRun(t, "config", "server", "add", "work", "--host", "work.example.com")
	mustRun(t, "config", "connection", "add", "mine", "--service-port", "3000")
	path := writeLocal(t, dir, `{"connections":{}}`)
	for _, args := range [][]string{
		{"config", "connection", "modify", "mine", "--app", "x"},
		{"config", "connection", "remove", "mine", "--force"},
		{"config", "server", "modify", "work", "--host", "w2.example.com"},
		{"config", "server", "remove", "work", "--force"},
	} {
		_, err := runCmd(t, args...)
		if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), path) ||
			!strings.Contains(err.Error(), "add --global") {
			t.Errorf("%v = %v, want exit 2 naming %s and --global", args, err, path)
		}
	}
}

func TestAutoAndItsNarrowingAreRefusedWhereConnectWouldRefuseThem(t *testing.T) {
	// CD-094, CD-096, at the time of writing rather than of connecting.
	dir := inLocal(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"config", "connection", "add", "web", "--service-port", "auto"}, "only a local config"},
		{[]string{"config", "connection", "add", "web", "--service-port", "3000", "--service-dir", "apps"}, "applies only"},
	} {
		_, err := runCmd(t, tc.args...)
		if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("where there is no local config %v = %v, want exit 2 saying %q", tc.args, err, tc.want)
		}
	}
	writeLocal(t, dir, `{"connections":{}}`)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"config", "connection", "add", "web", "--service-port", "auto", "--global"}, "only a local config"},
		{[]string{"config", "connection", "add", "web", "--service-port", "auto", "--service-dir", "../x"}, "under the local config's root"},
		{[]string{"config", "connection", "add", "web", "--service-port", "auto", "--service-port-range", "9-1"}, "lo-hi"},
	} {
		_, err := runCmd(t, tc.args...)
		if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v = %v, want exit 2 saying %q", tc.args, err, tc.want)
		}
	}
}

func TestABadServicePortIsRefusedInTheWordsItAlwaysWas(t *testing.T) {
	// --service-port now also takes auto; anything else is refused exactly
	// as when it was an int flag, which `connect` still is.
	isolatedHome(t)
	_, addErr := runCmd(t, "config", "connection", "add", "web", "--service-port", "eighty")
	_, connectErr := runCmd(t, "connect", "web", "--service-port", "eighty")
	if addErr == nil || connectErr == nil || addErr.Error() != connectErr.Error() {
		t.Fatalf("add = %v, connect = %v; want the same refusal", addErr, connectErr)
	}
}

func TestConnectScopeFlagsAreOnlyForAConnectionItWillSave(t *testing.T) {
	dir := inLocal(t)
	writeLocal(t, dir, `{"connections":{"web":{"servicePort":3000}}}`)
	for _, args := range [][]string{
		{"connect", "web", "--global"},
		{"connect", "new", "--service-port", "3000", "--local", "--no-save"},
	} {
		_, err := runCmd(t, args...)
		if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), "nothing is saved") {
			t.Errorf("%v = %v, want exit 2: nothing is saved", args, err)
		}
	}
}

func TestAQuickStartIsSavedWhereConfigConnectionAddWouldWriteIt(t *testing.T) {
	// offerSave is what runs once a quick-started tunnel is up; the tunnel
	// itself is not what is under test here.
	dir := inLocal(t)
	mustRun(t, "config", "server", "add", "work", "--host", "work.example.com")
	path := writeLocal(t, dir, `{"randomFallback":"accept","connections":{}}`)
	save := func(name string, flags ...string) {
		t.Helper()
		cmd := newConnectCmd()
		if err := cmd.ParseFlags(append([]string{"--save"}, flags...)); err != nil {
			t.Fatal(err)
		}
		var stderr strings.Builder
		cmd.SetErr(&stderr)
		offerSave(cmd, config.ConnectionEntry{Name: name, ServicePort: 3000, RandomFallback: "reject"}, false)
	}

	save("web") // inside the local config: the local config
	file := readLocalJSON(t, path)
	web, ok := file["connections"].(map[string]any)["web"].(map[string]any)
	// The server the quick start ran on was the run's: nothing records it.
	if !ok || web["server"] != nil || web["randomFallback"] != "accept" || file["servers"] != nil {
		t.Fatalf("local config = %v", file)
	}

	save("mine", "--global")
	user, _ := config.Load()
	if _, ok := user.Connections["mine"]; !ok || len(user.Connections) != 1 {
		t.Errorf("user connections = %v, want mine only", user.Connections)
	}
	if _, ok := readLocalJSON(t, path)["connections"].(map[string]any)["mine"]; ok {
		t.Error("--global quick start was saved to the local config")
	}
}

func TestChoosingListsTheEntriesOfTheFileBeingWritten(t *testing.T) {
	dir := inLocal(t)
	mustRun(t, "config", "server", "add", "work", "--host", "work.example.com")
	mustRun(t, "config", "connection", "add", "mine", "--service-port", "3000")
	path := writeLocal(t, dir, `{"connections":{"api":{"servicePort":1},"web":{"servicePort":2}}}`)
	out, err := runCmdWithInput(t, "web\n", "--interactive", "config", "connection", "remove", "--force")
	if err != nil {
		t.Fatalf("remove: %v\n%s", err, out)
	}
	if !strings.Contains(out, "api") || strings.Contains(out, "mine") {
		t.Errorf("the choice offered = %q, want the local config's connections only", out)
	}
	conns := readLocalJSON(t, path)["connections"].(map[string]any)
	if _, ok := conns["web"]; ok || conns["api"] == nil {
		t.Errorf("local config connections = %v, want web removed", conns)
	}
}
