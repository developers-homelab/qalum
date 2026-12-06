//go:build windows

package realpath

import "testing"

func TestTheWindowsPrefixIsDropped(t *testing.T) {
	for in, want := range map[string]string{
		`\\?\C:\projects\bin\qalum.exe`: `C:\projects\bin\qalum.exe`,
		`\\?\UNC\nas\share\qalum.exe`:   `\\nas\share\qalum.exe`,
		`D:\already\plain`:              `D:\already\plain`,
	} {
		if got := trimPrefix(in); got != want {
			t.Errorf("trimPrefix(%q) = %q, want %q", in, got, want)
		}
	}
}
