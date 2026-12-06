---
sidebar_position: 8
title: CLI Quick Reference (Commands, Completion, Admin, and Files)
description: "Fast lookup for Qalum users: full command index, global flags, shell Tab completion, multilingual CLI, qalum admin commands, exit codes, and file locations."
---

# CLI Quick Reference

Designed for folks who already know Qalum and just want to look up a command, flag, exit code, or config path in ten seconds.

## Everyday Preferences: Tab Completion and Display Language

### Enable Terminal Tab Completion

```bash
qalum completion install               # Auto-detect your current shell (bash / zsh / fish / powershell)
qalum completion install zsh           # Or specify a shell explicitly
qalum completion install --uninstall   # Cleanly remove completion config
```

Open a new terminal window, type `qalum`, and press Tab to autocomplete subcommands and flags. Running `install` again safely overwrites the existing snippet without duplicating blocks.

### Switch Display Language (`en`, `zh-TW`, `ja`)

```bash
qalum config lang zh-TW                # Switch permanently to Traditional Chinese
qalum config lang                      # Show the currently active language
qalum --lang ja ps                     # Display in Japanese for this run only
```

Precedence: `--lang` → `QALUM_LANG` env var → config file → OS locale → `en` (JSON keys from `--json` always stay in English).

---

## Global Flags (Supported by All Commands and Plugins)

| Flag | What it does |
|---|---|
| `--lang <en\|zh-TW\|ja>` | Override the display language for this command only |
| `--interactive` | Force interactive mode even when stdin isn't a TTY (allows piping line-by-line input) |
| `--no-interactive` | Disable all prompts; missing arguments or destructive actions without `--force` fail immediately with exit code `2` |

---

## Full Command Index

| Category | Commands | Common Flags |
|---|---|---|
| **Login & keys** | `qalum login <server>`<br/>`qalum whoami`<br/>`qalum logout [<server>]` | `--name`, `--label`, `--no-browser`, `--qrcode`, `--new-key`, `--timeout`, `--json` |
| **Server config** | `qalum config server add\|list\|use\|modify\|remove` | `--host`, `--global`, `--local`, `--force`, `--json`, `--no-header` |
| **Connection config** | `qalum config init [<name>]`<br/>`qalum config connection add\|list\|modify\|rename\|remove` | `--app`, `--service-host`, `--service-port <port\|auto>`, `--service-dir`, `--service-port-range`, `--service-protocol`, `--service-sni`, `--service-tls-verify`, `--detach`, `--restart <no\|always\|unless-stopped>`, `--inspect`, `--inspect-max-entries`, `--inspect-max-mb`, `--global`, `--local`, `--force` |
| **Tunnels** | `qalum connect [<name>]`<br/>`qalum ps`<br/>`qalum logs <name>`<br/>`qalum disconnect <name> \| --all` | `-d`/`--detach`, `--server`, `--no-check`, `--random`, `--no-random`, `--save`, `--no-save`, `-f` (logs), `--json`, `--no-header` |
| **Inspect & replay** | `qalum inspect [<name> [<id>]]`<br/>`qalum replay <name> <id>` | `--status`, `--path`, `-n`, `-f`, `--enable`, `--disable`, `--clear`, `--body req\|resp`, `--raw`, `--curl`, `--web`, `--port`, `--no-open`, `--revoke`, `--yes`, `--method`, `-H`, `--remove-header`, `--body-file` |
| **Remote control** | `qalum remote on\|off\|allow\|disallow\|manage\|status` | `--server`, `--global`, `--local`, `--yes`, `--json` |
| **Daemon & diagnostics** | `qalum daemon status\|start\|stop\|restart`<br/>`qalum daemon autostart enable\|disable\|status`<br/>`qalum doctor` | `--dry-run`, `--json` |
| **Utilities & plugins** | `qalum version`<br/>`qalum completion install`<br/>`qalum compose ...` / `qalum desktop` | See [Compose Commands](../compose/commands) and [Desktop](../desktop/getting-started) |

---

## Administrator Commands (`qalum admin`)

Administrators can manage the server directly from the terminal using their already-approved device key (no separate admin key required; supports `--server` and `--json`, and destructive commands require `--force` in scripts):

```bash
# User management and registration approvals
qalum admin user list [--status active|pending|suspended]
qalum admin user show <id>
qalum admin user modify <id> --display-name "New Name"
qalum admin user set-password <id>         # Hidden prompt twice in TTY, or pipe one line via stdin with --force
qalum admin user suspend <id>              # Suspend account and close all its open tunnels immediately
qalum admin user resume <id>
qalum admin user delete <id>
qalum admin user pending | approve <id> | reject <id>

# Roles and permissions
qalum admin role list
qalum admin role create <name> [--description "..."]
qalum admin role update <role> [--name "..."] [--description "..."]
qalum admin role delete <role>
qalum admin role grant <user-id> <role>
qalum admin role revoke <user-id> <role>

# Credential lookup and emergency revocation (--reason up to 200 chars, recorded in audit log)
qalum admin devicekey list <user-id>
qalum admin devicekey revoke <user-id> <key-id> [--reason "Lost laptop"]
qalum admin apikey list <user-id>
qalum admin apikey revoke <user-id> <key-id> [--reason "Key rotation"]

# Sessions and audit trail
qalum admin session list --active
qalum admin session list --user <user-id> --since 2026-09-01T00:00:00Z
qalum admin audit export [--since ...] [--until ...] [--type ...] [--principal ...] > audit.jsonl
qalum admin audit verify                   # Recompute the entire hash chain (including archives)
qalum admin audit archive [--before ...] [--dry-run]

# Remote governance
qalum admin remote default [allow|deny]
qalum admin user remote <user-id> <follow|allow|deny>
qalum admin remote devices [--seen-before ...]
qalum admin remote revoke <device-id>
```

---

## Exit Codes

| Exit Code | Meaning |
|---|---|
| `0` | Success |
| `1` | General runtime error |
| `2` | Invalid arguments, corrupted or conflicting config, missing required values or `--force` in non-interactive mode, or multiple auto-port candidates when unable to prompt |
| `3` | Authentication failed (key rejected or revoked, not logged in, or confirmation code failed) |
| `4` | Server unreachable (retryable) |
| `5` | Tunnel setup failed (for example, public name rejected) |
| `6` | Local service is not listening (or did not respond during replay) |
| `130` | Interrupted by `Ctrl-C` |

---

## Files on Disk and Environment Variables

Across all three operating systems, your personal Qalum files live under **`~/.qalum/`** (on Windows, `C:\Users\<you>\.qalum`; deleting this folder clears all Qalum state on this machine):

- `~/.qalum/config`: User config (servers, personal connections, display language, and preferences)
- `~/.qalum/keys/`: Device key private keys and Remote pairing files (POSIX permissions `0600`)
- `~/.qalum/remote.json`: Remote allow and disallow rules
- `~/.qalum/daemon-state.json`: Persistent daemon state across restarts (restart policies and Remote toggle)
- `~/.qalum/stacks.json`: Registered stacks
- `~/.qalum/cli-plugins/`: User-installed CLI plugins

| Environment Variable | Purpose |
|---|---|
| `QALUM_CONFIG_HOME` | Use a separate, isolated config directory (also gives you an independent daemon) |
| `QALUM_HOST` / `QALUM_TOKEN` | Server address and API key for CI and automation (must be set as a pair) |
| `QALUM_LANG` | Override the display language |
| `QALUM_NO_INTERACTIVE` | Disable all interactive prompts when set to `1` or `true` |
| `QALUM_DAEMON_IDLE` | Adjust daemon idle-shutdown timeout when no tunnels are open (for example, `5m`) |
| `NO_COLOR` | Disable colored terminal output |
