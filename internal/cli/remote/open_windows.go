//go:build windows

package remote

import (
	"os"

	"golang.org/x/sys/windows"
)

// openShared opens path for reading as os.Open does, but lets the file be
// deleted while it is open. os.Open leaves out FILE_SHARE_DELETE, and Windows
// then refuses the delete: a revoke deleting the pairing while the daemon or
// `remote status` read it failed, and the device kept a pairing the server
// will never accept again (RM-013). Renaming another file over it is still
// refused while it is open.
func openShared(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}
