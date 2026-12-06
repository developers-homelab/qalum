package stack

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheRegistryIsEmptyUntilWrittenAndReadBackSorted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "home", RegistryFileName)
	got, err := LoadRegistry(path)
	if err != nil || len(got) != 0 {
		t.Fatalf("LoadRegistry before any write = %v, %v", got, err)
	}
	want := []Entry{{Name: "web", File: "/w/qalum-compose.yaml", Dir: "/w"}, {Name: "api", File: "/a/f.yaml", Dir: "/a"}}
	if err := SaveRegistry(path, want); err != nil {
		t.Fatal(err)
	}
	got, err = LoadRegistry(path)
	if err != nil || len(got) != 2 || got[0].Name != "api" || got[1] != want[0] {
		t.Fatalf("LoadRegistry = %+v, %v", got, err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "\r") || !strings.Contains(string(data), `"stacks"`) {
		t.Fatalf("file = %q", data)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".*")); len(left) != 0 {
		t.Fatalf("temporary files left behind: %v", left)
	}
}

func TestARegistryThatIsNotJSONIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), RegistryFileName)
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRegistry(path); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("err = %v", err)
	}
}

// ST-010: a name is one file's; the same file again is what it is.
func TestAddKeepsNamesUniqueAndTheSameFileOnce(t *testing.T) {
	shop := Entry{Name: "shop", File: filepath.Join("r", "a", FileName), Dir: filepath.Join("r", "a")}
	es, got, added, err := Add(nil, shop)
	if err != nil || !added || got != shop || len(es) != 1 {
		t.Fatalf("first add = %v %v %v %v", es, got, added, err)
	}
	again := shop
	again.Name = "renamed"
	es2, got, added, err := Add(es, again)
	if err != nil || added || got != shop || len(es2) != 1 {
		t.Fatalf("the same file again = %v %v %v %v, want the entry it is", es2, got, added, err)
	}
	other := Entry{Name: "shop", File: filepath.Join("r", "b", FileName), Dir: filepath.Join("r", "b")}
	_, _, _, err = Add(es, other)
	var ex *ExistsError
	if !errors.As(err, &ex) || ex.File != shop.File {
		t.Fatalf("another file under the name: err = %v", err)
	}
	if e, ok := Lookup(es, "shop"); !ok || e != shop {
		t.Fatalf("Lookup = %v %v", e, ok)
	}
	if rest := Remove(es, "shop"); len(rest) != 0 {
		t.Fatalf("Remove = %v", rest)
	}
}
