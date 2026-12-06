package commands

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/interactive"
	"github.com/spf13/cobra"
)

// admin_remote_cmds.go is the administrator's side of Qalum Remote
// (RM-063): the system default, each account's own setting, and every paired
// device. They call the console's admin endpoints (DESIGN.qalum-remote.md,
// appendix A) through the same signed request as the rest of `admin`.
//
// A change to deny revokes pairings (RM-002) -- every account it reaches has to
// pair again -- so it is confirmed like the other commands that cut somebody
// off, and needs --force where nobody can be asked. Allow and follow take
// nothing away and are not.

var askRemoteDeviceID = typed("prompt.remoteDeviceID")

// The values RM-001 gives the system default and an account's own setting.
var (
	remoteDefaults = []string{"allow", "deny"}
	remoteAccesses = []string{"follow", "allow", "deny"}
)

func adminRemoteCmd() *cobra.Command {
	c := &cobra.Command{Use: "remote", Short: "Qalum Remote: the system default and the paired devices"}

	var force bool
	def := &cobra.Command{
		Use:   "default [allow|deny]",
		Short: "Show, or set, whether accounts that follow the system default may use Remote",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return adminGet(cmd, "admin/remote/policy", nil)
			}
			v := args[0]
			if err := oneOf(v, remoteDefaults); err != nil {
				return err
			}
			if v == "deny" {
				if err := confirmRemoteDeny(cmd, force, "admin remote default deny",
					tr("admin.remote.default.prompt")); err != nil {
					return err
				}
			}
			return adminSend(cmd, http.MethodPut, "admin/remote/policy", map[string]string{"default": v})
		},
	}
	def.Flags().BoolVar(&force, "force", false, "skip confirmation")

	devices := &cobra.Command{
		Use:   "devices [--seen-before <time>]",
		Short: "List every paired device, optionally only those not seen since a time",
		RunE: func(cmd *cobra.Command, args []string) error {
			q := url.Values{}
			if v, _ := cmd.Flags().GetString("seen-before"); v != "" {
				q.Set("seen_before", v)
			}
			return adminList(cmd, "admin/remote/devices", q, "devices")
		},
	}
	devices.Flags().String("seen-before", "", "RFC3339: only devices last seen before this")

	revoke := askingArgs(confirming(&cobra.Command{
		Use:   "revoke <device-id>",
		Short: "Revoke a device's pairing and delete the device",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminDelete(cmd, "admin/remote/devices/"+url.PathEscape(args[0]), nil)
		},
	}, "admin remote revoke", func(a []string) string {
		return tr("admin.remote.revoke.prompt", "ID", quoted(a[0]))
	}), askRemoteDeviceID)

	c.AddCommand(def, devices, revoke)
	return c
}

// adminUserRemoteCmd is `admin user remote <id> follow|allow|deny` (RM-001).
func adminUserRemoteCmd() *cobra.Command {
	var force bool
	c := askingArgs(&cobra.Command{
		Use:   "remote <id> follow|allow|deny",
		Short: "Set whether a user may use Remote: follow the system default, allow or deny",
		RunE: func(cmd *cobra.Command, args []string) error {
			v := args[1]
			if err := oneOf(v, remoteAccesses); err != nil {
				return err
			}
			if v == "deny" {
				if err := confirmRemoteDeny(cmd, force, "admin user remote deny",
					tr("admin.user.remote.prompt", "ID", quoted(args[0]))); err != nil {
					return err
				}
			}
			return adminSend(cmd, http.MethodPut, "admin/users/"+url.PathEscape(args[0])+"/remote",
				map[string]string{"access": v})
		},
	}, askUserID, func(cmd *cobra.Command) (string, error) {
		return prompterFor(cmd).Choose(tr("prompt.remoteAccess"), remoteAccesses)
	})
	c.Flags().BoolVar(&force, "force", false, "skip confirmation")
	return c
}

// oneOf refuses a value the endpoint would refuse, before anything is sent.
func oneOf(v string, allowed []string) error {
	for _, a := range allowed {
		if v == a {
			return nil
		}
	}
	return usageError(tr("admin.remote.badValue", "Value", quoted(v), "Allowed", strings.Join(allowed, ", ")))
}

// confirmRemoteDeny asks before a change to deny, which revokes pairings.
func confirmRemoteDeny(cmd *cobra.Command, force bool, what, question string) error {
	if force {
		return nil
	}
	if !canAsk(cmd) {
		return &interactive.DestructiveWithoutForceError{What: what}
	}
	if !prompterFor(cmd).Confirm(question) {
		return exitErr{msg: tr("admin.cancelled"), code: exitcode.Unspecified}
	}
	return nil
}
