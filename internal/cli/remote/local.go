package remote

import (
	"context"
	"errors"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// local.go is allowing and withdrawing a local config connection (RM-050):
// `remote allow --local` and `remote disallow --local` in the CLI, and the
// daemon API's `PUT /remote/{server}/connections/{name}?dir=&scope=local`.
// What is approved is where the connection points now, shown to the owner
// first; both clients take it from here, so they approve the same thing.

var (
	// ErrAutoPort: an automatic port is found rather than given, and v1
	// cannot approve one (RM-052).
	ErrAutoPort = errors.New("remote: an automatic port cannot be operated remotely")
	// ErrTooManyApprovals: remote.json already holds
	// protocol.RemoteMaxConnections approvals.
	ErrTooManyApprovals = errors.New("remote: too many approvals")
)

// UnresolvedError is a connection's host that did not resolve when it was to
// be approved.
type UnresolvedError struct {
	Host string
	Err  error
}

func (e *UnresolvedError) Error() string { return "remote: " + e.Host + ": " + e.Err.Error() }
func (e *UnresolvedError) Unwrap() error { return e.Err }

// LocalTarget is what allowing the local config connection Name at Root
// approves: its host as configured, what that resolves to now, and its port.
type LocalTarget struct {
	Name, Root string
	Connection config.ConnectionEntry
	Host       string
	Addresses  []string
	Port       int
}

// ResolveLocalTarget is the target `remote allow --local` shows before it
// asks. Refusals: ErrConnectionGone (no such connection in the local config
// at root), ErrAutoPort, *UnresolvedError, *ForbiddenError (RM-052), or the
// config's own error.
func ResolveLocalTarget(ctx context.Context, name, root string) (LocalTarget, error) {
	r, err := ResolveConnection(name, protocol.RemoteScopeLocal, root, "")
	if err != nil {
		return LocalTarget{}, err
	}
	c := r.Connection
	if c.ServiceAuto {
		return LocalTarget{}, ErrAutoPort
	}
	host := TargetHost(c)
	ips, err := Resolve(ctx, host)
	if err != nil {
		return LocalTarget{}, &UnresolvedError{Host: host, Err: err}
	}
	if err := CheckForbidden(host, ips); err != nil {
		return LocalTarget{}, err
	}
	return LocalTarget{Name: name, Root: root, Connection: c, Host: host, Addresses: Strings(ips), Port: c.ServicePort}, nil
}

// AllowLocal records t as approved, for every server (RM-050). Allowed again
// after its target changed, it is the same approval, under the same id, so the
// console keeps addressing it the same way. A new one past
// protocol.RemoteMaxConnections is ErrTooManyApprovals.
func AllowLocal(t LocalTarget, now time.Time) (Approval, error) {
	a := Approval{Name: t.Name, Scope: protocol.RemoteScopeLocal, Dir: t.Root,
		Host: t.Host, Addresses: t.Addresses, Port: t.Port,
		ApprovedAt: now.UTC().Format(time.RFC3339)}
	err := Update(func(f *File) error {
		if i := f.Find(t.Name, t.Root); i >= 0 {
			a.ID = f.Approvals[i].ID
			f.Approvals[i] = a
			return nil
		}
		if len(f.Approvals) >= protocol.RemoteMaxConnections {
			return ErrTooManyApprovals
		}
		a.ID = NewID()
		f.Approvals = append(f.Approvals, a)
		return nil
	})
	return a, err
}

// DisallowLocal withdraws the approval of the local config connection name
// at root, found by name and directory under the lock; removed is false when
// there was none.
func DisallowLocal(name, root string) (removed bool, err error) {
	err = Update(func(f *File) error {
		if i := f.Find(name, root); i >= 0 {
			f.Approvals = append(f.Approvals[:i], f.Approvals[i+1:]...)
			removed = true
		}
		return nil
	})
	return removed, err
}

// LocalAllowed reports whether the local config connection name at root is
// approved and still points where it did when it was (Approval.Resolve).
func (f *File) LocalAllowed(name, root string) bool {
	i := f.Find(name, root)
	if i < 0 {
		return false
	}
	_, err := f.Approvals[i].Resolve("")
	return err == nil
}
