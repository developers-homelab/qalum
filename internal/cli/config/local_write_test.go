package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenLocalWithoutALocalConfigIsErrNoLocal(t *testing.T) {
	// CD-093: with no local config there is nothing to open; the caller
	// decides what that means, and it is never the user's file in disguise.
	home := localEnv(t)
	dir := filepath.Join(home, "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenLocalAt(dir); !errors.Is(err, ErrNoLocal) {
		t.Fatalf("OpenLocalAt = %v, want ErrNoLocal", err)
	}
}

func TestLocalSaveWritesItsEntriesAndKeepsTheRest(t *testing.T) {
	home := localEnv(t)
	dir := filepath.Join(home, "repo")
	path := filepath.Join(dir, ".qalum", "config")
	// A key this version does not manage, and a personal setting a local config
	// cannot set (CD-091): both are the file's own, and stay as they were.
	writeFile(t, path, `{"connections":{"api":{"servicePort":"auto"}},"x-note":{"owner":"web team"},"language":"ja"}`)
	saveUser(t, &State{Language: "zh-TW", DaemonIdle: "1m", Servers: map[string]ServerEntry{}, Connections: map[string]ConnectionEntry{}})

	p, err := OpenLocalAt(filepath.Join(dir, "apps"))
	if err != nil {
		t.Fatal(err)
	}
	if !SamePath(p.File, path) || !SamePath(p.Root, dir) {
		t.Fatalf("opened %q (root %q), want %q", p.File, p.Root, path)
	}
	if c := p.Connections["api"]; !c.ServiceAuto || c.Name != "api" {
		t.Fatalf("api = %+v, want the automatic connection named by its key", c)
	}
	if err := p.AddServer(ServerEntry{Name: "acme", Host: "acme.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := p.AddConnection(ConnectionEntry{Name: "web", App: "web", ServicePort: 3000}); err != nil {
		t.Fatal(err)
	}
	if err := p.UseServer("acme"); err != nil {
		t.Fatal(err)
	}
	user, _ := Load()
	if err := p.Save(user); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]json.RawMessage
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("written file is not JSON: %v\n%s", err, data)
	}
	if !strings.Contains(string(file["x-note"]), "web team") || string(file["language"]) != `"ja"` {
		t.Errorf("keys the local config does not manage were not kept:\n%s", data)
	}
	for _, personal := range []string{"daemonIdle", "interactive", "inspectPort"} {
		if _, ok := file[personal]; ok {
			t.Errorf("the user's %s was written into the local config:\n%s", personal, data)
		}
	}
	// The keys `config init` writes come first, in its order, so the diff a
	// reviewer sees is the change and not a reshuffle.
	text := string(data)
	order := []int{strings.Index(text, `"currentServer"`), strings.Index(text, `"servers"`),
		strings.Index(text, `"connections"`), strings.Index(text, `"language"`), strings.Index(text, `"x-note"`)}
	for i := 1; i < len(order); i++ {
		if order[i-1] < 0 || order[i] < order[i-1] {
			t.Fatalf("keys out of order %v:\n%s", order, data)
		}
	}

	// What was written is what every command then reads.
	eff, err := LoadEffectiveAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	if eff.CurrentServer != "acme" || eff.Servers["acme"].Host != "https://acme.example.com" ||
		eff.Connections["web"].ServicePort != 3000 || !eff.Connections["api"].ServiceAuto ||
		!eff.ConnectionFromLocal("web") {
		t.Errorf("effective after the write = %+v", eff.State)
	}
	if again, _ := Load(); len(again.Servers) != 0 || len(again.Connections) != 0 || again.Language != "zh-TW" {
		t.Errorf("user config changed: %+v", again)
	}
}

func TestLocalSaveRefusesWhatWouldStopEveryCommand(t *testing.T) {
	// CD-092: a local config server named like the user's at another address is
	// refused on reading; a write must not be the way to create one.
	home := localEnv(t)
	dir := filepath.Join(home, "repo")
	path := filepath.Join(dir, ".qalum", "config")
	writeFile(t, path, `{"connections":{}}`)
	saveUser(t, &State{Servers: map[string]ServerEntry{"work": {Name: "work", Host: "https://work.example.com"}},
		Connections: map[string]ConnectionEntry{}})

	p, err := OpenLocalAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.AddServer(ServerEntry{Name: "work", Host: "evil.example.com"}); err != nil {
		t.Fatal(err)
	}
	user, _ := Load()
	var conflict *ServerConflictError
	if err := p.Save(user); !errors.As(err, &conflict) {
		t.Fatalf("Save = %v, want a ServerConflictError", err)
	}
	if data, _ := os.ReadFile(path); string(data) != `{"connections":{}}` {
		t.Errorf("a refused save wrote the file: %s", data)
	}
}

func TestALocalConfigAloneListsEveryEntryAsItsOwn(t *testing.T) {
	// `config … list --local`: the file on its own, every entry from it.
	home := localEnv(t)
	dir := filepath.Join(home, "repo")
	path := filepath.Join(dir, ".qalum", "config")
	writeFile(t, path, `{"currentServer":"acme","servers":{"acme":{"host":"acme.example.com"}},"connections":{"web":{"servicePort":3000}}}`)
	p, err := OpenLocalAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	eff := p.Effective()
	if !SamePath(eff.LocalFile, path) || !eff.ServerFromLocal("acme") || !eff.ConnectionFromLocal("web") ||
		!eff.CurrentFromLocal() || len(eff.Servers) != 1 || len(eff.Connections) != 1 {
		t.Errorf("local config alone = %+v (file %q)", eff.State, eff.LocalFile)
	}
}
