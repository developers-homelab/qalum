package devicekey

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	qrcode "github.com/skip2/go-qrcode"
)

func TestThePrivateKeyFileIsOwnerOnly(t *testing.T) {
	// AUTH-097: 0600 on POSIX. On Windows the file inherits the config
	// directory's ACL, which is where the rest of the CLI state already lives.
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes do not apply on Windows")
	}
	dir := t.TempDir()
	s := NewStore(dir)
	if _, err := s.Generate("work.example.com"); err != nil {
		t.Fatalf("Generate: %v", err)
	}

	matches, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("glob = %v, %v", matches, err)
	}
	info, err := os.Stat(matches[0])
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != KeyFileMode {
		t.Errorf("key file mode = %04o, want %04o", perm, KeyFileMode)
	}

	ok, mode, err := s.CheckMode("work.example.com")
	if err != nil {
		t.Fatalf("CheckMode: %v", err)
	}
	if !ok {
		t.Errorf("CheckMode reports a readable key at %04o", mode)
	}
}

func TestALooseKeyFileIsReported(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes do not apply on Windows")
	}
	dir := t.TempDir()
	s := NewStore(dir)
	if _, err := s.Generate("work.example.com"); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if err := os.Chmod(matches[0], 0o644); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	ok, mode, err := s.CheckMode("work.example.com")
	if err != nil {
		t.Fatalf("CheckMode: %v", err)
	}
	if ok {
		t.Errorf("a world-readable key at %04o was reported as fine", mode)
	}
}

func TestOneKeyPerServer(t *testing.T) {
	// A machine talking to two deployments holds two keys, so revoking it at
	// one does not touch the other.
	s := NewStore(t.TempDir())
	work, err := s.Generate("work.example.com")
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	staging, err := s.Generate("staging.example.com")
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if work.PrivateKey == staging.PrivateKey {
		t.Fatal("two servers got the same key")
	}

	back, err := s.Load("work.example.com")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if back.PrivateKey != work.PrivateKey {
		t.Error("the loaded key is not the one that was written")
	}
	if removed, err := s.Delete("work.example.com"); err != nil || !removed {
		t.Fatalf("Delete = (%v, %v), want (true, nil)", removed, err)
	}
	if _, err := s.Load("work.example.com"); !errors.Is(err, ErrNoKey) {
		t.Errorf("Load after Delete = %v, want ErrNoKey", err)
	}
	if _, err := s.Load("staging.example.com"); err != nil {
		t.Errorf("deleting one server's key removed another: %v", err)
	}
}

func TestASeparatorInAServerNameCannotEscapeTheKeyDirectory(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if _, err := s.Generate("../../escaped"); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	matches, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("the key was not written inside the key directory: %v, %v", matches, err)
	}
}

func TestDeletingAKeyThatIsNotThereIsFine(t *testing.T) {
	// Not an error, and not a removal: logout reports the difference.
	if removed, err := NewStore(t.TempDir()).Delete("nothing"); err != nil || removed {
		t.Fatalf("Delete = (%v, %v), want (false, nil)", removed, err)
	}
}

// --- the flow ---

func TestLoginPrintsTheURLAsWellAsOpeningIt(t *testing.T) {
	// AUTH-012: printing is the primary path, not a fallback. The person who
	// approves may be at a different machine entirely, and copying the URL is
	// how they get there.
	var out strings.Builder
	opened := ""
	c := &Client{
		Out:  &out,
		Open: func(u string) error { opened = u; return nil },
	}
	c.Announce(&Registration{
		LoginURL:    "https://qalum.example.com/console/#/devices/approve?handle=abc",
		Fingerprint: "SHA256:deadbeef",
	})

	if !strings.Contains(out.String(), "https://qalum.example.com/console/#/devices/approve?handle=abc") {
		t.Fatalf("the URL was not printed: %q", out.String())
	}
	if opened == "" {
		t.Error("the browser was not opened")
	}
	if !strings.Contains(out.String(), "SHA256:deadbeef") {
		t.Error("the fingerprint was not shown; the approver cannot tell which machine this is")
	}
}

func TestAMachineWithNoBrowserStillGetsTheURL(t *testing.T) {
	var out strings.Builder
	c := &Client{Out: &out, Open: func(string) error { return errors.New("no display") }}
	c.Announce(&Registration{LoginURL: "https://qalum.example.com/x"})

	if !strings.Contains(out.String(), "https://qalum.example.com/x") {
		t.Fatal("a machine that cannot open a browser was left with nothing to copy")
	}
}

// halfBlocks are the glyphs a QR code is drawn with (CD-110).
const halfBlocks = "█▀▄"

func TestTheQRCodeDrawsTheURLBetweenItAndTheFingerprint(t *testing.T) {
	// CD-110: seen through a remote desktop the URL cannot be copied out, so
	// it is also drawn for a phone to read -- after the URL, which is still
	// printed (AUTH-012), and before the fingerprint the approver checks.
	const loginURL = "https://qalum.example.com/console/devices/approve?handle=h-123"
	var out strings.Builder
	c := &Client{Out: &out, QR: true}
	c.Announce(&Registration{LoginURL: loginURL, Fingerprint: "SHA256:deadbeef"})
	text := out.String()

	urlAt := strings.Index(text, loginURL)
	codeAt := strings.IndexAny(text, halfBlocks)
	fpAt := strings.Index(text, "SHA256:deadbeef")
	if urlAt < 0 || codeAt < 0 || fpAt < 0 || urlAt > codeAt || codeAt > fpAt {
		t.Fatalf("want the URL, then the code, then the fingerprint; got:\n%s", text)
	}

	// Read the drawing back, module by module, and hold it against the URL's
	// own symbol: dark modules are the blanks, so it reads right on a dark
	// terminal, and the quiet zone is there.
	q, err := qrcode.New(loginURL, qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	want := q.Bitmap()
	got := modulesFromHalfBlocks(codeLines(text))
	if len(got) < len(want) {
		t.Fatalf("drew %d rows of modules, want %d:\n%s", len(got), len(want), text)
	}
	for y := range want {
		if len(got[y]) != len(want[y]) {
			t.Fatalf("row %d is %d modules wide, want %d", y, len(got[y]), len(want[y]))
		}
		for x := range want[y] {
			if got[y][x] != want[y][x] {
				t.Fatalf("module (%d,%d) is dark=%v, want dark=%v", x, y, got[y][x], want[y][x])
			}
		}
	}
	for x, dark := range want[0] {
		if dark {
			t.Fatalf("module (%d,0) is dark: the code has no quiet zone", x)
		}
	}
}

func TestAURLTooLongForAQRCodeIsStillPrinted(t *testing.T) {
	// A code that cannot be drawn costs the login only a line saying so: the
	// URL is there either way.
	long := "https://qalum.example.com/" + strings.Repeat("a", 4000)
	var out strings.Builder
	c := &Client{Out: &out, QR: true}
	c.Announce(&Registration{LoginURL: long})

	if !strings.Contains(out.String(), long) {
		t.Fatal("the URL was not printed")
	}
	if strings.ContainsAny(out.String(), halfBlocks) {
		t.Error("a code was drawn for a URL too long to encode")
	}
	if !strings.Contains(out.String(), "QR code") {
		t.Errorf("nothing said the code could not be drawn: %q", out.String())
	}
}

func TestWithoutQRTheAnnouncementHasNoCode(t *testing.T) {
	var out strings.Builder
	c := &Client{Out: &out}
	c.Announce(&Registration{LoginURL: "https://qalum.example.com/x", Fingerprint: "SHA256:deadbeef"})
	if strings.ContainsAny(out.String(), halfBlocks) {
		t.Errorf("a code was drawn without being asked for:\n%s", out.String())
	}
}

// codeLines are the lines of text made only of blanks and half blocks, with at
// least one block: the drawing of a QR code.
func codeLines(text string) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if strings.ContainsAny(line, halfBlocks) && strings.Trim(line, " "+halfBlocks) == "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// modulesFromHalfBlocks reads half-block lines back into modules, true for
// dark: each character is two modules, the upper above the lower, and a drawn
// half is a light module.
func modulesFromHalfBlocks(lines []string) [][]bool {
	var rows [][]bool
	for _, line := range lines {
		var upper, lower []bool
		for _, r := range line {
			upper = append(upper, r == ' ' || r == '▄')
			lower = append(lower, r == ' ' || r == '▀')
		}
		rows = append(rows, upper, lower)
	}
	return rows
}

func TestTheDefaultKeyDirectoryIsUnderTheConfigHome(t *testing.T) {
	// CD-019: one config home is the CLI's whole footprint. This fallback
	// used to spell ~/.qalum/keys out for itself, which meant it ignored
	// QALUM_CONFIG_HOME entirely -- an isolated environment would still
	// have written its private keys into the real home.
	home := filepath.Join(t.TempDir(), "isolated")
	t.Setenv("QALUM_CONFIG_HOME", home)

	s := NewStore("")
	got, err := s.path("work")
	if err != nil {
		t.Fatalf("path: %v", err)
	}
	if want := filepath.Join(home, "keys", "work.json"); got != want {
		t.Fatalf("key path = %q, want %q", got, want)
	}
}

func TestNewKeyWritesNothing(t *testing.T) {
	// A registration that is never approved must not cost the machine the
	// credential it already has. The key used to be written the moment it was
	// made -- before it was registered, let alone approved -- so a login
	// abandoned at the URL prompt left the machine unable to connect, with the
	// working key gone and the server still listing it as live.
	dir := t.TempDir()
	s := NewStore(dir)

	key, err := NewKey("work")
	if err != nil {
		t.Fatalf("NewKey: %v", err)
	}
	if key.PublicKey == "" || key.PrivateKey == "" {
		t.Fatal("NewKey returned an empty key")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("NewKey wrote %d file(s) into the key directory", len(entries))
	}
	if _, err := s.Load("work"); err == nil {
		t.Fatal("NewKey left a loadable key behind")
	}
}

func TestAnUnapprovedLoginLeavesTheWorkingKeyAlone(t *testing.T) {
	// The sequence that broke it: a machine with an approved key runs login
	// again, and that login does not finish.
	dir := t.TempDir()
	s := NewStore(dir)

	working, err := s.Generate("work")
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	working.KeyID = "9e77e2543d609b73d707c1ed53e1c888"
	if err := s.Save(working); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// A second login makes its key and gets no further.
	if _, err := NewKey("work"); err != nil {
		t.Fatalf("NewKey: %v", err)
	}

	back, err := s.Load("work")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if back.KeyID != working.KeyID {
		t.Errorf("key id = %q, want the working key %q", back.KeyID, working.KeyID)
	}
	if back.PrivateKey != working.PrivateKey {
		t.Error("the working private key was replaced by an unapproved one")
	}
}
