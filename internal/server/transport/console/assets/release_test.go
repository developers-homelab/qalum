package assets

import (
	"io/fs"
	"os"
	"strings"
	"testing"
)

// release_test.go is the CN-072 check.
//
// CN-071 makes the console optional at build time so the Go module stays
// buildable with no Node toolchain. This test is opt-in by QALUM_RELEASE=1 so
// release builds fail fast if the frontend assets were omitted.

const releaseEnv = "QALUM_RELEASE"

func TestAReleaseBuildShipsTheConsole(t *testing.T) {
	if os.Getenv(releaseEnv) == "" {
		t.Skipf("set %s=1 to check that this binary would ship a built console (CN-072)", releaseEnv)
	}
	if !Built() {
		t.Fatalf("no console frontend is embedded: run `cd web/console && npm ci && npm run build` before building a release (CN-072)")
	}

	files, _ := FS()
	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		t.Fatalf("index.html: %v", err)
	}
	if !strings.Contains(string(index), "/console/assets/") {
		t.Fatalf("index.html references no built asset; this is not a real build:\n%s", index)
	}

	entries, err := fs.ReadDir(files, "assets")
	if err != nil {
		t.Fatalf("assets/: %v", err)
	}
	var js, css int
	for _, e := range entries {
		switch {
		case strings.HasSuffix(e.Name(), ".js"):
			js++
		case strings.HasSuffix(e.Name(), ".css"):
			css++
		}
	}
	if js == 0 {
		t.Error("the embedded build has no JavaScript")
	}
	if css == 0 {
		t.Error("the embedded build has no stylesheet")
	}
}

func TestThePlaceholderSaysHowToBuild(t *testing.T) {
	for _, want := range []string{"not built", "npm ci", "npm run build", "go build"} {
		if !strings.Contains(PlaceholderPage, want) {
			t.Errorf("the placeholder page does not mention %q", want)
		}
	}
}

func TestAReleaseBuildShipsAppearanceAssets(t *testing.T) {
	if os.Getenv(releaseEnv) == "" {
		t.Skipf("set %s=1 to verify appearance assets", releaseEnv)
	}
	files, ok := FS()
	if !ok {
		t.Fatal("build the console before checking appearance assets")
	}
	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	bootstrap := strings.Index(string(index), `<script src="/console/appearance-init.js"></script>`)
	stylesheet := strings.Index(string(index), `rel="stylesheet"`)
	if bootstrap < 0 || stylesheet < bootstrap {
		t.Fatal("blocking appearance bootstrap must precede the application stylesheet")
	}
	if data, err := fs.ReadFile(files, "appearance-init.js"); err != nil || len(data) == 0 {
		t.Fatalf("missing appearance initialization: %v", err)
	}
	for _, path := range []string{
		"burrow/dawn-backdrop.webp", "burrow/dawn-pangolin.webp",
		"burrow/day-backdrop.webp", "burrow/day-pangolin.webp",
		"burrow/dusk-backdrop.webp", "burrow/dusk-pangolin.webp",
		"burrow/night-backdrop.webp", "burrow/night-pangolin.webp",
		"logo/qalum-mark.webp",
	} {
		data, err := fs.ReadFile(files, path)
		if err != nil || len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
			t.Errorf("missing or invalid appearance asset %s: %v", path, err)
		}
	}
}

func TestTheEmbedIsAlwaysUsable(t *testing.T) {
	files, ok := FS()
	if ok && files == nil {
		t.Fatal("FS reported a build but returned nothing")
	}
	if !ok && Built() {
		t.Fatal("Built and FS disagree")
	}
}
