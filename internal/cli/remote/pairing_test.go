package remote

import (
	"errors"
	"testing"
)

func TestAPairingBeingReadCanStillBeDeleted(t *testing.T) {
	// RM-013: a revoke forgets the pairing whoever is reading it at that
	// moment -- the daemon answering a status request, `remote status` in
	// another process. Windows refuses to delete a file while one of its
	// handles does not share deletion.
	dir := t.TempDir()
	const host = "https://work.example.com"
	if err := SavePairing(dir, host, &Pairing{DeviceID: "rd_1"}); err != nil {
		t.Fatal(err)
	}
	p, _ := PairingPath(dir, host)
	reader, err := openShared(p) // what LoadPairing opens, held open
	if err != nil {
		t.Fatal(err)
	}
	removed, err := DeletePairing(dir, host)
	_ = reader.Close()
	if !removed || err != nil {
		t.Fatalf("a pairing being read could not be deleted: %v, %v", removed, err)
	}
	if _, err := LoadPairing(dir, host); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("after the delete: %v, want ErrNotPaired", err)
	}
}
