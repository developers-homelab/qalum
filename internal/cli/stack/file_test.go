package stack

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A stack file as ST-001 shows it.
const shopFile = `name: shop
servers:
  staging:
    host: tunnel.example.com
currentServer: staging
randomFallback: reject
connections:
  api:
    app: shop-api
    servicePort: 8080
  web:
    app: shop
    servicePort: auto
    serviceDir: web
    dependsOn: [api]
  inspector:
    app: shop-debug
    servicePort: 9229
    inspect: true
    profiles: [debug]
`

func parse(t *testing.T, body string) (*File, error) {
	t.Helper()
	return Parse(filepath.Join(t.TempDir(), "repo", FileName), []byte(body))
}

func mustParse(t *testing.T, body string) *File {
	t.Helper()
	f, err := parse(t, body)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return f
}

func TestTheFileOfST001IsReadWithEveryField(t *testing.T) {
	f := mustParse(t, shopFile)
	if f.Name != "shop" || !f.NameGiven || f.CurrentServer != "staging" || f.RandomFallback != "reject" {
		t.Fatalf("file = %+v", f)
	}
	if s := f.Servers["staging"]; s.Name != "staging" || s.Host != "https://tunnel.example.com" {
		t.Fatalf("servers = %+v, want the host normalised as a local config's", f.Servers)
	}
	var names []string
	for _, c := range f.Connections {
		names = append(names, c.Name)
	}
	if strings.Join(names, ",") != "api,web,inspector" {
		t.Fatalf("connections in file order = %v", names)
	}
	web := f.Connections[1]
	if !web.Entry.ServiceAuto || web.Entry.ServicePort != 0 || web.Entry.ServiceDir != "web" || web.Entry.LocalRoot != f.Dir ||
		web.Entry.Name != "web" || strings.Join(web.DependsOn, ",") != "api" {
		t.Fatalf("web = %+v", web)
	}
	insp := f.Connections[2]
	if !insp.Entry.Inspect || insp.Entry.ServicePort != 9229 || strings.Join(insp.Profiles, ",") != "debug" {
		t.Fatalf("inspector = %+v", insp)
	}
}

func TestEveryConnectionFieldOfALocalConfigIsRead(t *testing.T) {
	f := mustParse(t, `connections:
  a:
    app: a
    serviceHost: 127.0.0.1
    servicePort: auto
    serviceDir: x
    servicePortRange: 3000-3999
    serviceProtocol: https
    serviceSni: a.test
    serviceTlsVerify: true
    randomFallback: accept
    inspect: true
    inspectMaxEntries: 10
    inspectMaxMB: 4
`)
	e := f.Connections[0].Entry
	if e.ServiceHost != "127.0.0.1" || e.ServicePortRange != "3000-3999" || e.ServiceProtocol != "https" ||
		e.ServiceSNI != "a.test" || !e.ServiceTLSVerify || e.RandomFallback != "accept" ||
		e.InspectMaxEntries != 10 || e.InspectMaxMB != 4 {
		t.Fatalf("entry = %+v", e)
	}
}

// Each refusal names the file and the line it is about (ST-001).
func TestAnInvalidFileIsRefusedWithItsPlace(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		line             int
	}{
		{"unknown top-level key", "name: a\nservices:\n  x: {}\n", `unknown key "services"`, 2},
		{"unknown connection key", "connections:\n  api:\n    servicePort: 1\n    port: 2\n", `unknown key "port"`, 4},
		{"detach", "connections:\n  api:\n    servicePort: 1\n    detach: true\n", "detach is not", 4},
		{"restart", "connections:\n  api:\n    servicePort: 1\n    restart: always\n", "restart is not", 4},
		{"a port that is a word", "connections:\n  api:\n    servicePort: eighty\n", "port number", 3},
		{"a port out of range", "connections:\n  api:\n    servicePort: 70000\n", "1-65535", 3},
		{"a bool that is a string", "connections:\n  api:\n    servicePort: 1\n    inspect: \"yes\"\n", "true or false", 4},
		{"an app that is a number", "connections:\n  api:\n    servicePort: 1\n    app: 12\n", "app must be a string", 4},
		{"dependsOn not a list", "connections:\n  api:\n    servicePort: 1\n    dependsOn: web\n", "list", 4},
		{"dependsOn nothing there", "connections:\n  api:\n    servicePort: 1\n    dependsOn: [web]\n", `depends on "web"`, 2},
		{"no servicePort", "connections:\n  api:\n    app: a\n", "no servicePort", 3},
		{"empty connections", "name: a\nconnections: {}\n", "connections is empty", 2},
		{"a bad name", "name: Shop\nconnections:\n  a:\n    servicePort: 1\n", "lower-case", 1},
		{"a key twice", "connections:\n  a:\n    servicePort: 1\n  a:\n    servicePort: 2\n", "given twice", 4},
		{"a server without host", "servers:\n  s: {}\nconnections:\n  a:\n    servicePort: 1\n", "no host", 2},
		{"a server key", "servers:\n  s:\n    url: x\nconnections:\n  a:\n    servicePort: 1\n", `unknown key "url"`, 3},
		{"a random fallback", "randomFallback: maybe\nconnections:\n  a:\n    servicePort: 1\n", "accept or reject", 1},
		{"serviceDir on a fixed port", "connections:\n  a:\n    servicePort: 1\n    serviceDir: x\n", "servicePort: auto", 3},
		{"serviceDir leaving the directory", "connections:\n  a:\n    servicePort: auto\n    serviceDir: ../x\n", "inside", 3},
		{"a YAML syntax error", "connections:\n  a: [\n", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parse(t, tc.body)
			var se *Error
			if !errors.As(err, &se) {
				t.Fatalf("err = %v, want an *Error", err)
			}
			if !strings.Contains(se.Error(), FileName) {
				t.Errorf("%q does not name the file", se.Error())
			}
			if tc.want != "" && !strings.Contains(se.Msg, tc.want) {
				t.Errorf("msg = %q, want it to say %q", se.Msg, tc.want)
			}
			if tc.line != 0 && se.Line != tc.line {
				t.Errorf("line = %d, want %d (%s)", se.Line, tc.line, se.Msg)
			}
		})
	}
}

func TestAFileWithNoConnectionsIsRefused(t *testing.T) {
	for _, body := range []string{"", "name: a\n", "connections:\n"} {
		if _, err := parse(t, body); err == nil {
			t.Errorf("%q was accepted", body)
		}
	}
}

func TestACycleIsRefusedAndNamed(t *testing.T) {
	_, err := parse(t, `connections:
  a:
    servicePort: 1
    dependsOn: [c]
  b:
    servicePort: 2
    dependsOn: [a]
  c:
    servicePort: 3
    dependsOn: [b]
`)
	var se *Error
	if !errors.As(err, &se) || !strings.Contains(se.Msg, "cycle: a -> c -> b -> a") {
		t.Fatalf("err = %v", err)
	}
}

// ST-003: a name, or the directory's.
func TestTheNameRules(t *testing.T) {
	for _, tc := range []struct {
		name string
		ok   bool
	}{{"shop", true}, {"shop-2_a", true}, {"0shop", true}, {"", false}, {"Shop", false}, {"-shop", false}, {"_a", false}, {"a b", false}, {"商店", false}} {
		if ValidName(tc.name) != tc.ok {
			t.Errorf("ValidName(%q) = %v", tc.name, !tc.ok)
		}
	}
	for dir, want := range map[string]string{
		"My Shop":   "myshop",
		"--Web.App": "webapp",
		"_a-b":      "a-b",
		"商店":        "",
	} {
		if got := NameFromDir(filepath.Join("x", dir)); got != want {
			t.Errorf("NameFromDir(%q) = %q, want %q", dir, got, want)
		}
	}
}

func TestANameNotWrittenIsTheDirectorysAndOneThatCannotBeIsRefused(t *testing.T) {
	body := "connections:\n  a:\n    servicePort: 1\n"
	f, err := Parse(filepath.Join(t.TempDir(), "My Shop", FileName), []byte(body))
	if err != nil || f.Name != "myshop" || f.NameGiven {
		t.Fatalf("f = %+v, err = %v", f, err)
	}
	_, err = Parse(filepath.Join(t.TempDir(), "商店", FileName), []byte(body))
	if err == nil || !strings.Contains(err.Error(), "name:") {
		t.Fatalf("err = %v, want it to ask for a name", err)
	}
}

func TestTheTunnelNameIsStackDashConnection(t *testing.T) {
	if got := TunnelName("shop", "web"); got != "shop-web" {
		t.Fatalf("TunnelName = %q", got)
	}
}

// ST-002: the nearest file from the start up, the home not included.
func TestFindWalksUpToTheNearestFileAndStopsBelowTheHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	repo := filepath.Join(home, "repo")
	deep := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Find(deep); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nothing there: err = %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, FileName), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Find(deep); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the home's own file was found: err = %v", err)
	}
	want := filepath.Join(repo, FileName)
	if err := os.WriteFile(want, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := Find(deep); err != nil || got != want {
		t.Fatalf("Find = %q, %v; want %q", got, err, want)
	}
}

func TestReadSaysAFileIsGone(t *testing.T) {
	if _, err := Read(filepath.Join(t.TempDir(), FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}
