package remote

import "github.com/developers-homelab/qalum/internal/cli/config"

// rename.go moves what remote.json keeps by a connection's name when the
// connection is renamed (`config connection rename`, `POST
// /connections/{name}/rename`): the servers a connection of the user config is
// excluded from, by name, and a local config connection's approval, by
// directory and name.
//
// It takes two steps around the config's own rename, so that at no moment is
// the renamed connection operable where it was not before:
//
//  1. BeginRename, before the config changes, only ever takes permission
//     away: the new name is excluded from every server the old one is, and a
//     leftover approval of the new name in that directory is dropped (one
//     whose host and port matched would otherwise allow the renamed
//     connection).
//  2. FinishRename, once the config has the new name, drops the old name's
//     exclusions and moves the approval to the new name.
//
// A daemon reads remote.json and the config every few seconds (RM-030); with
// the exclusions copied first, none of its reads sees the renamed connection
// without them. Exclusions the new name already had stay: an exclusion is
// never dropped on the strength of a rename.

// BeginRename is step 1 for the connection old being renamed newName: in the
// user config when dir is empty, else in the local config whose root is dir.
// undo takes back the exclusions it added, for a rename that then failed;
// the approval it dropped was a leftover and stays dropped. Nothing is
// written when there is nothing to change.
func BeginRename(old, newName, dir string) (undo func() error, err error) {
	var added []string
	_, err = updateIfChanged(func(f *File) bool {
		changed := false
		if dir == "" {
			for _, e := range f.Excluded {
				if e.Name == old && f.Exclude(newName, e.Server) {
					added = append(added, e.Server)
					changed = true
				}
			}
			return changed
		}
		for {
			i := f.Find(newName, dir)
			if i < 0 {
				return changed
			}
			f.Approvals = append(f.Approvals[:i], f.Approvals[i+1:]...)
			changed = true
		}
	})
	undo = func() error {
		if len(added) == 0 {
			return nil
		}
		_, err := updateIfChanged(func(f *File) bool {
			changed := false
			for _, server := range added {
				if f.Include(newName, server) {
					changed = true
				}
			}
			return changed
		})
		return err
	}
	if err != nil {
		return func() error { return nil }, err
	}
	return undo, nil
}

// FinishRename is step 2: the old name's exclusions go (the new name has had
// them since BeginRename), and a local config connection's approval follows
// it to the new name, keeping its id and the target the owner approved.
func FinishRename(old, newName, dir string) error {
	_, err := updateIfChanged(func(f *File) bool {
		if dir == "" {
			kept := f.Excluded[:0]
			for _, e := range f.Excluded {
				if e.Name != old {
					kept = append(kept, e)
				}
			}
			changed := len(kept) != len(f.Excluded)
			f.Excluded = kept
			return changed
		}
		changed := false
		for i := range f.Approvals {
			if f.Approvals[i].Name == old && config.SamePath(f.Approvals[i].Dir, dir) {
				f.Approvals[i].Name = newName
				changed = true
			}
		}
		return changed
	})
	return err
}
