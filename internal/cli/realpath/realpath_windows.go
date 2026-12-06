//go:build windows

package realpath

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// finalPathFlags is FILE_NAME_NORMALIZED|VOLUME_NAME_DOS, both 0 in the Windows
// API (fileapi.h); golang.org/x/sys does not name them.
const finalPathFlags = 0

// of opens the file and asks Windows for its final, normalized path: every
// symlink and junction on the way is already resolved.
func of(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)),
		finalPathFlags)
	if err != nil {
		return "", &os.PathError{Op: "GetFinalPathNameByHandle", Path: path, Err: err}
	}
	if int(n) > len(buf) {
		buf = make([]uint16, n)
		if n, err = windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)),
			finalPathFlags); err != nil {
			return "", &os.PathError{Op: "GetFinalPathNameByHandle", Path: path, Err: err}
		}
	}
	return trimPrefix(windows.UTF16ToString(buf[:n])), nil
}

// trimPrefix turns the \\?\ form Windows returns into an ordinary path:
// \\?\C:\dir → C:\dir and \\?\UNC\server\share → \\server\share.
func trimPrefix(p string) string {
	switch {
	case strings.HasPrefix(p, `\\?\UNC\`):
		return `\\` + p[len(`\\?\UNC\`):]
	case strings.HasPrefix(p, `\\?\`):
		return p[len(`\\?\`):]
	}
	return p
}
