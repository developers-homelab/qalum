package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/interactive"
	"github.com/spf13/cobra"
)

// admin_cmds.go is the `qalum admin` family (AUTH-100, Identity §6).
//
// It authenticates with the device key this machine already holds: the request
// is signed with the private half, the server verifies against the registered
// public half, and what the caller may do comes from their roles (AUTH-070..
// AUTH-072). There is no third credential for the administrative path --
// `gh`, `kubectl` and `docker` all use whatever the client has, and management
// and ordinary operations differ in authorisation rather than in credential.
//
// The commands existed in the design and in the documentation and nowhere in
// the tree, which is how `audit export` and `audit verify` came to be written,
// tested, and reachable by nobody.

func newAdminCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "admin",
		Short: "Administer a server (requires the matching permissions)",
	}
	c.PersistentFlags().String("server", "", "server name (defaults to the current one)")
	c.PersistentFlags().Bool("json", false, "emit JSON output")

	c.AddCommand(adminUserCmd(), adminRoleCmd(), adminDeviceKeyCmd(),
		adminAPIKeyCmd(), adminSessionCmd(), adminAuditCmd(), adminRemoteCmd())
	return c
}

// The ids the admin commands take, asked for when one is missing and somebody
// can answer (prompts.go). The CLI holds no list of them, so they are typed.
var (
	askUserID   = typed("prompt.userID")
	askRole     = typed("prompt.role")
	askKeyID    = typed("prompt.keyID")
	askAPIKeyID = typed("prompt.apiKeyID")
)

// confirming gives a destructive admin command the --force CD-032 asks for.
// Without it the command asks first when somebody can answer, and refuses
// when nobody can; either way before anything reaches the server.
//
// These ran the moment they were typed: a script with a wrong id deleted the
// wrong user, and a person at a terminal was never asked either.
func confirming(c *cobra.Command, what string, question func(args []string) string) *cobra.Command {
	var force bool
	c.Flags().BoolVar(&force, "force", false, "skip confirmation")
	run := c.RunE
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if !force {
			if !canAsk(cmd) {
				return &interactive.DestructiveWithoutForceError{What: what}
			}
			if !prompterFor(cmd).Confirm(question(args)) {
				return exitErr{msg: tr("admin.cancelled"), code: exitcode.Unspecified}
			}
		}
		return run(cmd, args)
	}
	return c
}

// --- users ---

func adminUserCmd() *cobra.Command {
	c := &cobra.Command{Use: "user", Short: "Users"}

	list := &cobra.Command{
		Use: "list", Short: "List users",
		RunE: func(cmd *cobra.Command, args []string) error {
			status, _ := cmd.Flags().GetString("status")
			q := url.Values{}
			// The flag says `pending`, as Identity §6 does; the server's word
			// for the status is `pending_approval`. Passing the flag through
			// unchanged made the documented value the one that failed.
			if status == "pending" {
				status = "pending_approval"
			}
			if status != "" {
				q.Set("status", status)
			}
			return adminList(cmd, "admin/users", q, "users")
		},
	}
	list.Flags().String("status", "", "active|pending|suspended")

	show := askingArgs(&cobra.Command{
		Use: "show <id>", Short: "Show one user",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminGet(cmd, "admin/users/"+url.PathEscape(args[0]), nil)
		},
	}, askUserID)
	suspend := askingArgs(confirming(&cobra.Command{
		Use: "suspend <id>", Short: "Suspend a user and close its tunnels",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminPost(cmd, "admin/users/"+url.PathEscape(args[0])+"/suspend", nil)
		},
	}, "admin user suspend", func(a []string) string {
		return tr("admin.user.suspend.prompt", "ID", quoted(a[0]))
	}), askUserID)
	resume := askingArgs(&cobra.Command{
		Use: "resume <id>", Short: "Restore a suspended user",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminPost(cmd, "admin/users/"+url.PathEscape(args[0])+"/resume", nil)
		},
	}, askUserID)
	del := askingArgs(confirming(&cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a user; its tunnels go with it (AUTH-061)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminDelete(cmd, "admin/users/"+url.PathEscape(args[0]), nil)
		},
	}, "admin user delete", func(a []string) string {
		return tr("admin.user.delete.prompt", "ID", quoted(a[0]))
	}), askUserID)
	pending := &cobra.Command{
		Use: "pending", Short: "Registrations waiting for approval (AUTH-054)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminList(cmd, "admin/users/pending", nil, "pending")
		},
	}
	approve := askingArgs(&cobra.Command{
		Use: "approve <id>", Short: "Approve a pending registration",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminPost(cmd, "admin/users/"+url.PathEscape(args[0])+"/approve", nil)
		},
	}, askUserID)
	// Rejecting deletes the registration: the server keeps nothing to approve
	// later, so it is as final as delete.
	reject := askingArgs(confirming(&cobra.Command{
		Use: "reject <id>", Short: "Reject a pending registration",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminPost(cmd, "admin/users/"+url.PathEscape(args[0])+"/reject", nil)
		},
	}, "admin user reject", func(a []string) string {
		return tr("admin.user.reject.prompt", "ID", quoted(a[0]))
	}), askUserID)
	modify := askingArgs(&cobra.Command{
		Use:   "modify <id> --display-name <s>",
		Short: "Change a user's display name",
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("display-name") {
				return usageError(tr("admin.user.modify.nothing"))
			}
			name, _ := cmd.Flags().GetString("display-name")
			return adminSend(cmd, http.MethodPatch, "admin/users/"+url.PathEscape(args[0]),
				map[string]string{"display_name": name})
		},
	}, askUserID)
	modify.Flags().String("display-name", "", "the new display name")
	// Setting a password signs the user out of every console session, so it
	// is confirmed like the other commands that cut somebody off. The password
	// itself is never an argument: see readNewPassword.
	setPassword := askingArgs(confirming(&cobra.Command{
		Use:   "set-password <id>",
		Short: "Set a local account's password; it is signed out of the console everywhere",
		RunE: func(cmd *cobra.Command, args []string) error {
			pw, err := readNewPassword(cmd)
			if err != nil {
				return err
			}
			return adminSend(cmd, http.MethodPut, "admin/users/"+url.PathEscape(args[0])+"/password",
				map[string]string{"new_password": pw})
		},
	}, "admin user set-password", func(a []string) string {
		return tr("admin.user.setPassword.prompt", "ID", quoted(a[0]))
	}), askUserID)
	c.AddCommand(list, show, modify, setPassword, suspend, resume, del, pending, approve, reject, adminUserRemoteCmd())
	return c
}

// readNewPassword reads the password `admin user set-password` sends. Never
// from an argument or a flag: those are visible in the process table to every
// other user of the machine and land in shell history.
//
// At a terminal it is asked for twice without echo, and the two must match.
// Otherwise it is one line of stdin, which is how a script supplies it
// (`... | qalum admin user set-password <id> --force`). The line is read a
// byte at a time, like the prompter's, so a confirmation answered on the same
// input is not swallowed with it.
func readNewPassword(cmd *cobra.Command) (string, error) {
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok && f == os.Stdin && interactive.IsStdinTTY() {
		first, err := interactive.ReadPassword(tr("prompt.newPassword") + " ")
		if err != nil {
			return "", err
		}
		again, err := interactive.ReadPassword(tr("prompt.newPasswordAgain") + " ")
		if err != nil {
			return "", err
		}
		if first != again {
			return "", usageError(tr("admin.user.setPassword.mismatch"))
		}
		return first, nil
	}
	var line []byte
	b := make([]byte, 1)
	for {
		n, err := in.Read(b)
		if n == 1 {
			if b[0] == '\n' {
				break
			}
			line = append(line, b[0])
		}
		if err != nil {
			break
		}
	}
	pw := strings.TrimRight(string(line), "\r")
	if pw == "" {
		return "", usageError(tr("admin.user.setPassword.none"))
	}
	return pw, nil
}

// --- roles ---

func adminRoleCmd() *cobra.Command {
	c := &cobra.Command{Use: "role", Short: "Roles and what they permit"}

	list := &cobra.Command{
		Use: "list", Short: "List roles and their permissions",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminList(cmd, "admin/roles", nil, "roles")
		},
	}
	grant := askingArgs(&cobra.Command{
		Use: "grant <user-id> <role>", Short: "Assign a role",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminPost(cmd, "admin/users/"+url.PathEscape(args[0])+"/roles",
				map[string]string{"role": args[1]})
		},
	}, askUserID, askRole)
	revoke := askingArgs(confirming(&cobra.Command{
		Use: "revoke <user-id> <role>", Short: "Remove a role",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminDelete(cmd, "admin/users/"+url.PathEscape(args[0])+
				"/roles/"+url.PathEscape(args[1]), nil)
		},
	}, "admin role revoke", func(a []string) string {
		return tr("admin.role.revoke.prompt", "Role", quoted(a[1]), "ID", quoted(a[0]))
	}), askUserID, askRole)
	create := askingArgs(&cobra.Command{
		Use: "create <name> [--description <s>]", Short: "Create a custom role",
		RunE: func(cmd *cobra.Command, args []string) error {
			body := map[string]string{"name": args[0]}
			if cmd.Flags().Changed("description") {
				body["description"], _ = cmd.Flags().GetString("description")
			}
			return adminPost(cmd, "admin/roles", body)
		},
	}, askRole)
	create.Flags().String("description", "", "what the role is for")
	update := askingArgs(&cobra.Command{
		Use:   "update <role> [--name <s>] [--description <s>]",
		Short: "Rename a custom role or change its description",
		RunE: func(cmd *cobra.Command, args []string) error {
			body := map[string]string{}
			for _, f := range []string{"name", "description"} {
				if cmd.Flags().Changed(f) {
					body[f], _ = cmd.Flags().GetString(f)
				}
			}
			if len(body) == 0 {
				return usageError(tr("admin.role.update.nothing"))
			}
			return adminSend(cmd, http.MethodPatch, "admin/roles/"+url.PathEscape(args[0]), body)
		},
	}, askRole)
	update.Flags().String("name", "", "the new name")
	update.Flags().String("description", "", "the new description")
	del := askingArgs(confirming(&cobra.Command{
		Use:   "delete <role>",
		Short: "Delete a custom role; its holders lose it and its permissions go with it",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminDelete(cmd, "admin/roles/"+url.PathEscape(args[0]), nil)
		},
	}, "admin role delete", func(a []string) string {
		return tr("admin.role.delete.prompt", "Role", quoted(a[0]))
	}), askRole)
	c.AddCommand(list, create, update, del, grant, revoke)
	return c
}

// --- credentials ---

func adminDeviceKeyCmd() *cobra.Command {
	c := &cobra.Command{Use: "devicekey", Short: "Device keys"}
	revoke := &cobra.Command{
		Use:   "revoke <user-id> <key-id>",
		Short: "Revoke a device key and close what it holds open",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminDelete(cmd, "admin/users/"+url.PathEscape(args[0])+
				"/devicekeys/"+url.PathEscape(args[1]), revokeBody(cmd))
		},
	}
	withRevokeReason(revoke)
	c.AddCommand(askingArgs(&cobra.Command{
		Use: "list <user-id>", Short: "List a user's device keys",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminList(cmd, "admin/users/"+url.PathEscape(args[0])+"/devicekeys", nil, "device_keys")
		},
	}, askUserID), askingArgs(confirming(revoke, "admin devicekey revoke", func(a []string) string {
		return tr("admin.devicekey.revoke.prompt", "Key", quoted(a[1]), "ID", quoted(a[0]))
	}), askUserID, askKeyID))
	return c
}

func adminAPIKeyCmd() *cobra.Command {
	c := &cobra.Command{Use: "apikey", Short: "API keys"}
	revoke := &cobra.Command{
		Use:   "revoke <user-id> <key-id>",
		Short: "Revoke an API key and close what it holds open",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminDelete(cmd, "admin/users/"+url.PathEscape(args[0])+
				"/apikeys/"+url.PathEscape(args[1]), revokeBody(cmd))
		},
	}
	withRevokeReason(revoke)
	c.AddCommand(askingArgs(&cobra.Command{
		Use: "list <user-id>", Short: "List a user's API keys",
		RunE: func(cmd *cobra.Command, args []string) error {
			return adminList(cmd, "admin/users/"+url.PathEscape(args[0])+"/apikeys", nil, "api_keys")
		},
	}, askUserID), askingArgs(confirming(revoke, "admin apikey revoke", func(a []string) string {
		return tr("admin.apikey.revoke.prompt", "Key", quoted(a[1]), "ID", quoted(a[0]))
	}), askUserID, askAPIKeyID))
	return c
}

// withRevokeReason gives a key revocation its --reason: why the key was
// revoked, kept on the key and in the audit trail.
func withRevokeReason(cmd *cobra.Command) {
	cmd.Flags().String("reason", "", "why the key is revoked; kept on the key and in the audit trail")
}

// revokeBody is the request body a revocation sends: the reason when one was
// given, and no body at all otherwise, so the server records its default.
func revokeBody(cmd *cobra.Command) any {
	reason, _ := cmd.Flags().GetString("reason")
	if strings.TrimSpace(reason) == "" {
		return nil
	}
	return map[string]string{"reason": reason}
}

// --- sessions and audit ---

func adminSessionCmd() *cobra.Command {
	c := &cobra.Command{Use: "session", Short: "Tunnel sessions"}

	list := &cobra.Command{
		Use: "list", Short: "List sessions",
		RunE: func(cmd *cobra.Command, args []string) error {
			active, _ := cmd.Flags().GetBool("active")
			if active {
				for _, name := range []string{"user", "since", "until"} {
					if v, _ := cmd.Flags().GetString(name); v != "" || cmd.Flags().Changed(name) {
						return usageError(fmt.Sprintf("--active cannot be combined with --%s", name))
					}
				}
				// ID-060: "who is using it right now", which is a different
				// question from the history and is answered by the live view.
				return adminList(cmd, "admin/connections", nil, "connections")
			}
			q := url.Values{}
			// --user is the flag Identity §6 names; the endpoint's parameter
			// is `principal`. Sent as `user`, every filtered listing was
			// refused as an unknown parameter.
			for flag, param := range map[string]string{"user": "principal", "since": "since", "until": "until"} {
				if v, _ := cmd.Flags().GetString(flag); v != "" {
					q.Set(param, v)
				}
			}
			return adminList(cmd, "admin/sessions", q, "sessions")
		},
	}
	list.Flags().Bool("active", false, "only tunnels open right now (ID-060)")
	list.Flags().String("user", "", "limit to one user")
	list.Flags().String("since", "", "RFC3339 lower bound")
	list.Flags().String("until", "", "RFC3339 upper bound")

	c.AddCommand(list)
	return c
}

func adminAuditCmd() *cobra.Command {
	c := &cobra.Command{Use: "audit", Short: "The audit trail"}

	export := &cobra.Command{
		Use: "export", Short: "Export audit records as JSON Lines (AUD-014)",
		RunE: func(cmd *cobra.Command, args []string) error {
			q := url.Values{}
			for _, name := range []string{"since", "until", "type", "principal"} {
				if v, _ := cmd.Flags().GetString(name); v != "" {
					q.Set(name, v)
				}
			}
			return adminAuditExport(cmd, q)
		},
	}
	export.Flags().String("since", "", "RFC3339 lower bound")
	export.Flags().String("until", "", "RFC3339 upper bound")
	export.Flags().String("type", "", "event type")
	export.Flags().String("principal", "", "limit to one principal")

	verify := &cobra.Command{
		Use: "verify", Short: "Recompute the hash chain and report the first break (AUD-011)",
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := adminRequest(cmd, http.MethodGet, "admin/audit/verify", nil, nil)
			if err != nil {
				return err
			}
			var out struct {
				Intact             bool   `json:"intact"`
				FirstBrokenID      string `json:"first_broken_id"`
				BrokenAtSeq        int64  `json:"broken_at_seq"`
				Reason             string `json:"reason"`
				StartsAtSeq        int64  `json:"starts_at_seq"`
				ArchivedThroughSeq int64  `json:"archived_through_seq"`
				Archives           *struct {
					Files           int    `json:"files"`
					Intact          bool   `json:"intact"`
					FirstBrokenFile string `json:"first_broken_file"`
					Reason          string `json:"reason"`
				} `json:"archives"`
			}
			if err := json.Unmarshal(body, &out); err != nil {
				return fmt.Errorf("verify: the server did not answer JSON: %w", err)
			}
			w := cmd.OutOrStdout()
			if jsonOut, _ := cmd.Flags().GetBool("json"); jsonOut {
				fmt.Fprintln(w, string(body))
			} else {
				if !out.Intact {
					switch {
					case out.FirstBrokenID != "" && out.BrokenAtSeq > 0 && out.Reason != "":
						fmt.Fprintf(w, "the audit chain breaks at %s (seq %d): %s\n", out.FirstBrokenID, out.BrokenAtSeq, out.Reason)
					case out.FirstBrokenID != "" && out.BrokenAtSeq > 0:
						fmt.Fprintf(w, "the audit chain breaks at %s (seq %d)\n", out.FirstBrokenID, out.BrokenAtSeq)
					case out.FirstBrokenID != "" && out.Reason != "":
						fmt.Fprintf(w, "the audit chain breaks at %s: %s\n", out.FirstBrokenID, out.Reason)
					case out.FirstBrokenID != "":
						fmt.Fprintf(w, "the audit chain breaks at %s\n", out.FirstBrokenID)
					case out.BrokenAtSeq > 0 && out.Reason != "":
						fmt.Fprintf(w, "the audit chain breaks at seq %d: %s\n", out.BrokenAtSeq, out.Reason)
					case out.BrokenAtSeq > 0:
						fmt.Fprintf(w, "the audit chain breaks at seq %d\n", out.BrokenAtSeq)
					case out.Reason != "":
						fmt.Fprintf(w, "the audit chain does not verify: %s\n", out.Reason)
					default:
						fmt.Fprintln(w, "the audit chain does not verify")
					}
				} else if out.ArchivedThroughSeq > 0 {
					fmt.Fprintf(w, "the audit chain is intact (it starts at seq %d, after records archived through seq %d)\n",
						out.StartsAtSeq, out.ArchivedThroughSeq)
				} else {
					fmt.Fprintln(w, "the audit chain is intact")
				}
				// ID-066: the archives are part of the trail the check covers.
				if a := out.Archives; a != nil {
					if a.Intact {
						fmt.Fprintf(w, "the archives check out (%d files)\n", a.Files)
					} else {
						reason := a.Reason
						if reason == "" {
							reason = "verification failed"
						}
						if a.FirstBrokenFile != "" {
							fmt.Fprintf(w, "the archive %s does not check out: %s\n", a.FirstBrokenFile, reason)
						} else {
							fmt.Fprintf(w, "the archives do not check out: %s\n", reason)
						}
					}
				}
			}
			if !out.Intact {
				// A broken chain is the finding this command exists to make.
				// Exiting zero would let it pass unnoticed in the cron job
				// that is the only place anybody runs it regularly.
				return exitErr{msg: "the audit trail does not verify", code: exitcode.Unspecified}
			}
			return nil
		},
	}

	// ID-067: archive on demand. Moving records out of the trail is
	// confirmed like the other commands that remove something; a dry run
	// changes nothing and is not.
	var before string
	var dryRun, force bool
	archive := &cobra.Command{
		Use:   "archive [--before <t>] [--dry-run]",
		Short: "Archive the records before a date to the server's audit.archive.dir, then move them out of the trail (ID-067)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if !dryRun && !force {
				if !canAsk(cmd) {
					return &interactive.DestructiveWithoutForceError{What: "admin audit archive"}
				}
				when := tr("admin.audit.archive.window")
				if before != "" {
					when = before
				}
				if !prompterFor(cmd).Confirm(tr("admin.audit.archive.prompt", "Before", when)) {
					return exitErr{msg: tr("admin.cancelled"), code: exitcode.Unspecified}
				}
			}
			return adminPost(cmd, "admin/audit/archive", map[string]interface{}{"before": before, "dry_run": dryRun})
		},
	}
	archive.Flags().StringVar(&before, "before", "", "RFC3339: archive the records that occurred before this; default: the retention window's cutoff")
	archive.Flags().BoolVar(&dryRun, "dry-run", false, "only say what would be done; change nothing")
	archive.Flags().BoolVar(&force, "force", false, "skip confirmation")
	c.AddCommand(export, verify, archive)
	return c
}

// --- transport ---

// adminRequest signs a request with this machine's device key and returns the
// body (AUTH-100).
func adminRequest(cmd *cobra.Command, method, path string, query url.Values, body any) ([]byte, error) {
	_, raw, err := adminRequestWithHeader(cmd, method, path, query, body)
	return raw, err
}

// adminRequestWithHeader is adminRequest for the one caller that reads a
// response header: the audit export, whose body is records only.
func adminRequestWithHeader(cmd *cobra.Command, method, path string, query url.Values, body any) (http.Header, []byte, error) {
	// CD-090: the current server may be the local config's choice.
	eff, err := loadEffective()
	if err != nil {
		return nil, nil, err
	}
	state := eff.State
	serverName, _ := cmd.Flags().GetString("server")
	if serverName == "" {
		serverName = state.CurrentServer
	}
	if serverName == "" {
		return nil, nil, exitErr{msg: "no server selected; pass --server or run qalum login",
			code: exitcode.UsageConfigError}
	}
	entry, ok := state.FindServer(serverName)
	if !ok || entry.Host == "" {
		return nil, nil, exitErr{msg: fmt.Sprintf("server %q is not configured", serverName),
			code: exitcode.UsageConfigError}
	}
	return signedConsoleRequest(cmd.Context(), entry, method, path, query, body)
}

// signedConsoleRequest sends one console request to entry signed with this
// machine's device key for it (AUTH-100), and turns what the server answers
// into the CLI's exit codes. The admin commands and Remote pairing (RM-010,
// RM-012) both go through it.
func signedConsoleRequest(parent context.Context, entry config.ServerEntry, method, path string, query url.Values, body any) (http.Header, []byte, error) {
	// The saved name, not what was typed: the device key is filed under it.
	serverName := entry.Name

	keys := devicekey.NewStore(deviceKeyDir())
	key, err := keys.Load(serverName)
	if err != nil || key.KeyID == "" {
		return nil, nil, exitErr{
			msg:  fmt.Sprintf("this machine has no approved device key for %q; run qalum login", serverName),
			code: exitcode.AuthFailed,
		}
	}
	_, priv, err := key.Pair()
	if err != nil {
		return nil, nil, exitErr{msg: err.Error(), code: exitcode.AuthFailed}
	}

	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()

	var payload []byte
	if body != nil {
		if payload, err = json.Marshal(body); err != nil {
			return nil, nil, err
		}
	}
	// AUTH-100: the signature covers this request -- its method, target and
	// body -- and the server it is addressed to, so it cannot be lifted onto
	// another request or relayed to another server.
	client := &devicekey.Client{HTTP: &http.Client{Timeout: 30 * time.Second}, Host: entry.Host}
	status, header, raw, err := client.SignedRequestWithHeader(ctx, method, path, query, payload, key.KeyID, priv)
	var refused *devicekey.ChallengeError
	switch {
	case errors.As(err, &refused) && devicekey.Transient(refused.Err):
		// The server could not issue a challenge just now (503): nothing was
		// said about the key, and trying again later can work.
		return nil, nil, exitErr{msg: err.Error(), code: exitcode.ServerUnreachable}
	case errors.As(err, &refused):
		// No challenge for this key: unknown or revoked. The credential is
		// the problem, and retrying will not change that.
		return nil, nil, exitErr{msg: err.Error(), code: exitcode.AuthFailed}
	case err != nil:
		return nil, nil, exitErr{msg: err.Error(), code: exitcode.ServerUnreachable}
	}
	switch {
	case status == http.StatusUnauthorized:
		return nil, nil, exitErr{msg: "this device key was not accepted; run qalum login",
			code: exitcode.AuthFailed}
	case status == http.StatusForbidden:
		// The permission the endpoint wanted is in the message, which is what
		// makes the fix "grant this" rather than a guess at which role.
		return nil, nil, exitErr{msg: messageOf(raw, "you do not have permission for that"),
			code: exitcode.AuthFailed}
	case status/100 != 2:
		return nil, nil, exitErr{msg: messageOf(raw, fmt.Sprintf("%d %s", status, http.StatusText(status))), code: exitcode.Unspecified}
	}
	return header, raw, nil
}

// messageOf pulls the envelope's message out, falling back to the raw body.
func messageOf(raw []byte, fallback string) string {
	var env struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err == nil {
		if env.Message != "" {
			return env.Message
		}
		if env.Error != "" {
			return env.Error
		}
	}
	if s := strings.TrimSpace(string(raw)); s != "" && fallback == "" {
		return s
	}
	return fallback
}

func adminGet(cmd *cobra.Command, path string, query url.Values) error {
	body, err := adminRequest(cmd, http.MethodGet, path, query, nil)
	if err != nil {
		return err
	}
	return printAdmin(cmd, body)
}

func adminPost(cmd *cobra.Command, path string, body any) error {
	raw, err := adminRequest(cmd, http.MethodPost, path, nil, body)
	if err != nil {
		return err
	}
	return printAdmin(cmd, raw)
}

// adminSend is adminPost for the other methods with a body: PATCH and PUT.
func adminSend(cmd *cobra.Command, method, path string, body any) error {
	raw, err := adminRequest(cmd, method, path, nil, body)
	if err != nil {
		return err
	}
	return printAdmin(cmd, raw)
}

func adminDelete(cmd *cobra.Command, path string, body any) error {
	raw, err := adminRequest(cmd, http.MethodDelete, path, nil, body)
	if err != nil {
		return err
	}
	return printAdmin(cmd, raw)
}

// printAdmin renders a response. The default is indented JSON rather than a
// table: these are administrative queries whose fields vary by endpoint, and a
// table would either lose fields or need one renderer per endpoint.
func printAdmin(cmd *cobra.Command, body []byte) error {
	out := cmd.OutOrStdout()
	if out == nil {
		out = os.Stdout
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, body, "", "  "); err != nil {
		_, err := out.Write(body)
		return err
	}
	_, err := fmt.Fprintln(out, pretty.String())
	return err
}
