package remote

import "testing"

// The config's rename sits between BeginRename and FinishRename; these hold
// the two steps to what remote.json may say at each point.

func TestBeginRenameOnlyAddsExclusionsAndUndoTakesBackItsOwn(t *testing.T) {
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	if err := Update(func(f *File) error {
		f.Exclude("web", "work")
		f.Exclude("web", "home")
		f.Exclude("shop", "home") // the new name's own, from before
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	undo, err := BeginRename("web", "shop", "")
	if err != nil {
		t.Fatal(err)
	}
	f, _ := Load()
	for _, s := range []string{"work", "home"} {
		if !f.IsExcluded("web", s) || !f.IsExcluded("shop", s) {
			t.Fatalf("after BeginRename %s: %+v, want both names excluded", s, f.Excluded)
		}
	}
	if err := undo(); err != nil {
		t.Fatal(err)
	}
	f, _ = Load()
	if f.IsExcluded("shop", "work") || !f.IsExcluded("shop", "home") || !f.IsExcluded("web", "work") {
		t.Fatalf("after undo: %+v, want only what BeginRename added taken back", f.Excluded)
	}

	if _, err := BeginRename("web", "shop", ""); err != nil {
		t.Fatal(err)
	}
	if err := FinishRename("web", "shop", ""); err != nil {
		t.Fatal(err)
	}
	f, _ = Load()
	if f.IsExcluded("web", "work") || f.IsExcluded("web", "home") || !f.IsExcluded("shop", "work") || !f.IsExcluded("shop", "home") {
		t.Fatalf("after FinishRename: %+v", f.Excluded)
	}
}
