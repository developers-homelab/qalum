package realpath

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAPlainFileIsItsOwnRealPath(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "qalum.exe")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(file) // no junction here: the temp dir's own final form
	if err != nil {
		t.Fatal(err)
	}
	got, err := Of(file)
	if err != nil {
		t.Fatalf("Of(%s): %v", file, err)
	}
	if !strings.EqualFold(got, want) {
		t.Fatalf("Of(%s) = %q, want %q", file, got, want)
	}
}

func TestAMissingFileIsAnError(t *testing.T) {
	if _, err := Of(filepath.Join(t.TempDir(), "nothing")); err == nil {
		t.Fatal("Of a missing file succeeded")
	}
}
