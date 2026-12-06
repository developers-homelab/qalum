//go:build windows && integration

package realpath

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The case filepath.EvalSymlinks gets wrong under Go 1.23+ (winsymlink=1): a
// symlink whose target runs through a directory junction, as
// %USERPROFILE%\.local\bin\qalum.exe → C:\projects\…\bin\qalum.exe with
// C:\projects a junction to D:\projects.
func TestAPathThroughAJunctionResolvesToTheRealFile(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	if err := os.MkdirAll(filepath.Join(realDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(realDir, "bin", "qalum.exe")
	if err := os.WriteFile(exe, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(root, "junction")
	// mklink /J needs no privilege. No console window: the child gets none.
	cmd := exec.Command("cmd", "/c", "mklink", "/J", junction, realDir)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000 /* CREATE_NO_WINDOW */, HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot create a junction here: %v: %s", err, out)
	}
	viaJunction := filepath.Join(junction, "bin", "qalum.exe")
	want, err := Of(exe)
	if err != nil {
		t.Fatal(err)
	}

	got, err := Of(viaJunction)
	if err != nil {
		t.Fatalf("Of through a junction: %v", err)
	}
	if !strings.EqualFold(got, want) {
		t.Fatalf("Of(%s) = %q, want %q", viaJunction, got, want)
	}

	// A symlink to the path through the junction, when this account may make one.
	link := filepath.Join(root, "link", "qalum.exe")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(viaJunction, link); err != nil {
		t.Logf("no symlink privilege, junction case only: %v", err)
		return
	}
	if got, err := Of(link); err != nil || !strings.EqualFold(got, want) {
		t.Fatalf("Of(symlink → junction) = %q, %v; want %q", got, err, want)
	}
}
