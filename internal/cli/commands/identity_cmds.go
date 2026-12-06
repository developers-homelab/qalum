package commands

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/diagnose"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/secret"
	"github.com/spf13/cobra"
)

// identity_cmds.go implements whoami and logout.
//
// Both printed "not yet wired" and exited 0, which is the worst of the two
// options: a script cannot tell an unimplemented command from a successful
// one.

// newWhoamiCmdImpl reports, per server, which of the two tunnel credentials
// (AUTH-001) this machine would present: its device key or the API key in
// QALUM_TOKEN.
func newWhoamiCmdImpl() *cobra.Command {
	var jsonOut bool
	c := &cobra.Command{
		Use:   "whoami",
		Short: "Show the stored credential for each server and where it lives",
		RunE: func(cmd *cobra.Command, args []string) error {
			// CD-090: a server the local config names is one this machine may be
			// asked to reach, so whether it holds a credential for it belongs
			// in the answer.
			eff, err := loadEffective()
			if err != nil {
				return err
			}
			state := eff.State
			env := envToken(state)

			type row struct {
				Server string `json:"server"`
				Host   string `json:"host"`
				Stored bool   `json:"stored"`
				// Kind is what the credential is: "device_key", or "token"
				// for the API key in QALUM_TOKEN. whoami used to consult
				// only the token store of the time, so a machine
				// that had just run `login` -- and whose device key was at
				// that moment holding a tunnel open -- was told it had no
				// credential and advised to log in again.
				Kind string `json:"kind,omitempty"`
				// KeyID identifies a device key on the server, so the row can
				// be matched against the console's device list.
				KeyID string `json:"key_id,omitempty"`
				// Account is who the device key acts for, as the server said
				// when it was approved (AUTH-016). Absent for a key from before
				// that was recorded.
				Account *devicekey.Account `json:"account,omitempty"`
				// Problem is why a credential that exists cannot be used --
				// the AUTH-093 case, most often. Absent when there simply is
				// none, which `login` is the answer to.
				Problem string `json:"problem,omitempty"`
			}
			rows := make([]row, 0, len(state.Servers))
			// The human line names the credential the way doctor does, so a
			// user comparing the two outputs reads the same words.
			human := map[string]string{}
			// Why a credential is unusable, when there is a reason worth
			// acting on. AUTH-093: `QALUM_TOKEN` set with no
			// `QALUM_HOST` used to read as "no credential (run qalum
			// login)", which sent the user to log in when the fix was one
			// export.
			reason := map[string]string{}
			for _, name := range sortedKeys(state.Servers) {
				r := row{Server: name, Host: state.Servers[name].Host}
				st := describeCredential(env, name)
				switch st.Kind {
				case credDeviceKey:
					r.Stored, r.Kind, r.KeyID, r.Account = true, "device_key", st.KeyID, st.Account
					human[name] = deviceKeyDescription(st.KeyID, st.Account)
				case credToken:
					r.Stored, r.Kind = true, "token"
					human[name] = tr("cred.envToken")
				}
				if st.Problem != "" && !r.Stored {
					reason[name] = st.Problem
					r.Problem = st.Problem
				}
				rows = append(rows, r)
			}

			if jsonOut {
				b, _ := json.MarshalIndent(rows, "", "  ")
				fmt.Println(string(b))
				return nil
			}
			if len(rows) == 0 {
				fmt.Fprintln(os.Stderr, tr("whoami.noServers.hint"))
				return exitErr{msg: tr("whoami.noServers.err"), code: exitcode.UsageConfigError}
			}
			for _, r := range rows {
				marker := ""
				if r.Server == state.CurrentServer {
					marker = " *"
				}
				switch {
				case r.Stored:
					// Name the credential, not just "logged in".
					fmt.Printf("%s\t%s\t%s%s\n", r.Server, r.Host, tr("whoami.credentialFrom", "Source", human[r.Server]), marker)
				case reason[r.Server] != "":
					fmt.Printf("%s\t%s\t%s%s\n", r.Server, r.Host, reason[r.Server], marker)
				default:
					fmt.Printf("%s\t%s\t%s%s\n", r.Server, r.Host, tr("whoami.none", "Server", r.Server), marker)
				}
			}
			// whoami stays a query: it reports what is stored and succeeds.
			// Failing when nothing is stored would make it unusable as the
			// check a script runs before deciding whether to log in.
			return nil
		},
	}
	c.Flags().BoolVar(&jsonOut, "json", false, "emit JSON output")
	return c
}

// newLogoutCmdImpl removes the stored credential for a server, or for every
// server when given no name.
func newLogoutCmdImpl() *cobra.Command {
	c := &cobra.Command{
		Use:   "logout [<server>]",
		Short: "Remove a stored credential",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			state, err := config.Load()
			if err != nil {
				return wrap("error.loadConfig", err)
			}
			targets := sortedKeys(state.Servers)
			if len(args) == 1 {
				found, ok := state.FindServer(args[0])
				if !ok {
					return usageError(tr("error.noSuchServer", "Name", quoted(args[0])))
				}
				targets = []string{found.Name}
			}
			if len(targets) == 0 {
				fmt.Fprintln(os.Stderr, tr("logout.noServers"))
				return nil
			}
			env := envToken(state)
			for _, name := range targets {
				removed := false

				// Revoked on the server first, while the key is still here to
				// sign with; removing only the file left it live there. The
				// server has nothing live left for it when the revocation goes
				// through or it no longer accepts the key at all. A server that
				// cannot be reached does not keep the key here: logout still
				// removes it, and says it is still live. The same code as the
				// daemon's DELETE /credentials/{server} (credential.Logout).
				//
				// The device key first, because it is the credential `login`
				// creates and `connect` presents. logout used to leave it on
				// disk and report that there was nothing to remove, so a user
				// who logged out kept opening tunnels afterwards.
				// Nothing removed is not an error -- QALUM_TOKEN may still
				// name this server -- but it is not a removal either.
				srv := state.Servers[name]
				srv.Name = name
				res, err := credential.Logout(cmd.Context(), deviceKeyDir(), srv)
				if res.RevokeErr != nil {
					fmt.Fprintln(os.Stderr, tr("logout.revokeFailed", "Name", quoted(name), "Err", res.RevokeErr.Error()))
				}
				if err != nil {
					return wrap("logout.removeKeyFailed", err, "Name", quoted(name))
				}
				gone, revoked, serverClear := res.Removed, res.Revoked, res.ServerClear
				switch {
				case gone && revoked:
					removed = true
					fmt.Fprintln(os.Stderr, tr("logout.revokedKey", "Name", quoted(name)))
				case gone:
					removed = true
					fmt.Fprintln(os.Stderr, tr("logout.removedKey", "Name", quoted(name)))
				}

				// logout cannot unset the caller's environment. Silently
				// "succeeding" would leave the caller believing a credential
				// is gone when QALUM_TOKEN still supplies it on the next
				// command.
				if _, err := env.Get(name); err == nil {
					removed = true
					fmt.Fprintln(os.Stderr, tr("logout.envToken", "Name", quoted(name)))
				}

				if !removed {
					fmt.Fprintln(os.Stderr, tr("logout.none", "Name", quoted(name)))
					continue
				}
				// The key is gone from this machine; unless it was revoked,
				// the server still lists it until somebody revokes it there.
				// Saying so is the difference between "logged out" and "this
				// machine can no longer be used to connect", which are not the
				// same thing.
				if !serverClear {
					fmt.Fprintln(os.Stderr, tr("logout.mayStillList"))
				}
			}
			return nil
		},
	}
	return c
}

// envToken reads QALUM_TOKEN with the name-to-host resolver AUTH-092
// needs: commands ask about the name a user gave a server, and QALUM_HOST
// is an address.
//
// It is one function rather than a literal at each call site because a site
// that forgot the resolver would compare a name against an address, never
// match, and quietly report "no credential" for a server that has one.
func envToken(state *config.State) secret.EnvToken {
	if state == nil {
		return secret.EnvToken{}
	}
	return secret.EnvToken{
		HostOf: func(server string) (string, bool) {
			e, ok := state.Servers[server]
			if !ok || e.Host == "" {
				return "", false
			}
			return e.Host, true
		},
	}
}

// deviceKeyDescription names a device key for whoami and doctor: what it is,
// and enough of which one to match against the console.
func deviceKeyDescription(keyID string, account *devicekey.Account) string {
	return diagnose.DeviceKeyDescription(tr, keyID, account)
}
