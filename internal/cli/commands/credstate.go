package commands

// credstate.go answers one question for every command that asks it: what
// credential does this machine hold for a server?
//
// It exists because three commands answered it three different ways, and all
// three were wrong in the same direction. `whoami`, `doctor` and `logout` each
// consulted only the token store of the time, and none of them knew about
// device keys, which is what `qalum login` actually creates and what
// `connect` actually presents. So a machine that had just logged in was told it
// had no credential, twice, each time with advice to log in again; and `logout`
// reported nothing to remove while leaving the key that still opened tunnels
// sitting on disk.

import (
	"errors"

	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/secret"
)

// credentialKind is what a machine presents to a server.
type credentialKind int

const (
	credNone credentialKind = iota
	// credDeviceKey is the AUTH-002 private key under the config home. It is
	// what `login` writes and what `connect` prefers.
	credDeviceKey
	// credToken is the API key in QALUM_TOKEN, paired with QALUM_HOST
	// (AUTH-004, AUTH-092).
	credToken
)

// credentialState is what this machine holds for one server.
type credentialState struct {
	Kind credentialKind
	// KeyID is the server-side id of a device key, for credDeviceKey.
	KeyID string
	// Account is who that key acts for, when the key file recorded it.
	Account *devicekey.Account
	// Problem is a credential that exists but cannot be used -- the AUTH-093
	// case, most often. Empty when there is nothing wrong to report.
	Problem string
}

// Describe reports what is held for server, looking at both the device key and
// QALUM_TOKEN. An exported token wins, the same way it does for `connect`
// (AUTH-095): the environment overrides stored state, and a credential the
// operator exported on purpose is the one they mean.
func describeCredential(env secret.EnvToken, server string) credentialState {
	st := credentialState{}

	if _, err := env.Get(server); err == nil {
		return credentialState{Kind: credToken}
	} else if !errors.Is(err, secret.ErrNoToken) {
		// A credential that exists but cannot be used has a reason worth
		// printing; one that is simply absent has `login` as its answer.
		st.Problem = err.Error()
	}

	// The device key, as the daemon's GET /credentials describes it: one
	// implementation for both (credential.Describe).
	switch key := credential.Describe(deviceKeyDir(), server, ""); key.State {
	case credential.StatePending:
		// Registered but not approved. It cannot open anything, so it is
		// not a credential this machine holds -- `stored` said true for it,
		// and `stored` is what a script reads to decide whether this
		// machine can connect.
		if st.Kind == credNone && st.Problem == "" {
			st.Problem = credential.PendingProblem
		}
	case credential.StateApproved:
		return credentialState{Kind: credDeviceKey, KeyID: key.KeyID, Account: key.Account, Problem: st.Problem}
	}
	return st
}
