//go:build !windows

package remote

import "os"

// openShared is os.Open: elsewhere a file can be deleted while it is open.
func openShared(path string) (*os.File, error) {
	return os.Open(path)
}
