// Package realpath finds where a file really is, through symlinks and, on
// Windows, directory junctions.
//
// filepath.EvalSymlinks is not enough on Windows: since Go 1.23 (GODEBUG
// winsymlink=1, the default for this module) it fails with "The system cannot
// find the path specified" on a path that passes through a directory junction,
// such as C:\projects junctioned to D:\projects. Windows itself knows the final
// path of an open file, so that is what is asked there.
package realpath

// Of returns the final path of the existing file at path.
func Of(path string) (string, error) { return of(path) }
