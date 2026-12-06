//go:build !linux && !darwin && !windows

package localport

// List is not available here; an automatic port fails with ErrUnsupported
// rather than guessing.
func List() ([]Listener, error) { return nil, ErrUnsupported }
