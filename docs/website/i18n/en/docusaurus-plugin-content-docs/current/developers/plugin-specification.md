---
sidebar_position: 3
title: CLI Plugin Specification & Security Boundaries
description: "Full technical contract for Qalum CLI plugins: naming rules, discovery precedence, metadata JSON schema, argument and signal forwarding, and mandatory security boundaries."
---

# CLI Plugin Specification & Security Boundaries

Qalum's CLI plugin architecture follows **Docker `cli-plugins`**, and both the official `qalum-compose` and `qalum-desktop` binaries conform strictly to this specification. Any team or third party can build custom `qalum <name>` commands in their preferred language (Go, .NET, Rust, Python, and so on).

## 1. Naming & Discovery Precedence

- **Executable naming**: `qalum-<name>` on Linux/macOS (an executable regular file, or a symlink pointing to a regular file), and `qalum-<name>.exe` on Windows.
- **Name constraints**: Must match `^[a-z][a-z0-9]*$` (starts with a lowercase ASCII letter, followed by lowercase ASCII letters or digits).
- **Built-in commands take precedence**: Any plugin whose name collides with a built-in command or alias (including `help` and `completion`) is marked invalid (`builtin`) and never executed.

The CLI searches directories in the following fixed order (**it never scans `PATH`** and has no shared system-wide directory):

```mermaid
flowchart LR
  D1["1. cliPluginsExtraDirs in ~/.qalum/config<br/>(absolute paths only; disallowed in local config)"] --> D2["2. &lt;config-dir&gt;/cli-plugins<br/>(personal custom plugins)"]
  D2 --> D3["3. &lt;qalum binary real dir&gt;/cli-plugins<br/>(symlinks resolved first; official install location)"]
```

**First match wins (no fallback)**: When multiple directories contain an executable with the same name, only the first one found is considered. Even if its metadata is invalid, the CLI will **not** fall back to later directories, preventing accidental shadowing or version confusion.

## 2. Metadata Handshake Contract (`qalum-cli-plugin-metadata`)

Before printing `qalum --help` or launching a plugin, the CLI invokes the executable directly with the single argument `qalum-cli-plugin-metadata` (no shell, no stdin, no console window flash on Windows) and reads a JSON object from stdout under a **10-second timeout** and a **1 MiB stdout cap** (4 KiB stderr cap):

```json
{
  "SchemaVersion": "0.1.0",
  "Version": "0.9.0",
  "ShortDescription": "Open and manage stacks from qalum-compose.yaml",
  "ShortDescriptions": {
    "en": "Open and manage stacks from qalum-compose.yaml",
    "zh-TW": "依 qalum-compose.yaml 開啟與管理連線組",
    "ja": "qalum-compose.yaml からスタックを開いて管理する"
  },
  "Hidden": false
}
```

| Field | Required | Specification |
|---|---|---|
| `SchemaVersion` | **Yes** | Must match `MAJOR.MINOR.PATCH` with major version `0` or `1` (`"0.1.0"` recommended) |
| `Version` | No | Plugin version string |
| `ShortDescription` | No | Default English summary (used when the CLI's locale is not present in `ShortDescriptions`) |
| `ShortDescriptions` | No | Localized summaries keyed by `en`, `zh-TW`, `ja`; malformed entries are silently ignored without invalidating the plugin |
| `Hidden` | No | When `true`, omits the plugin from `qalum --help` while still allowing direct invocation |

:::tip Windows Development Note
When emitting metadata JSON, escape non-ASCII characters as `\uXXXX` to keep output pure ASCII and immune to Windows console code page differences. For GUI binaries (such as .NET Desktop apps), respond to the metadata probe **without initializing the windowing framework** so it returns in milliseconds.
:::

Valid plugins appear in `qalum --help` alongside built-in commands with a trailing `*`. Any invalid executable or unreadable directory is reported in an `Invalid Plugins:` section at the bottom with the exact reason (`name`, `builtin`, `metadata-failed`, `metadata-invalid`, `schema-version`, `relative-dir`, `unreadable-dir`, `executable-dir`).

## 3. Arguments, Standard Streams & Signal Forwarding

When a user runs `qalum --lang ja myplugin subcmd --flag`:
- **`argv[1:]` is forwarded verbatim**: Your executable receives all leading global flags plus the plugin name itself (`["--lang", "ja", "myplugin", "subcmd", "--flag"]`). Support both invocation via `qalum <name>` and direct execution as `qalum-<name>`.
- **I/O and environment pass-through**: `stdin`, `stdout`, `stderr`, and environment variables are inherited as-is.
- **Faithful signal and exit-code propagation**: The CLI catches termination signals and forwards them to the plugin child process; the plugin's exit code becomes `qalum`'s exit code (`128 + signal` if terminated by a signal).

## 4. Mandatory Architectural Boundaries (Plugin Boundary Contract)

To prevent concurrent file corruption, private key leaks, or behavioral drift across binaries, every Qalum plugin should uphold five rules (enforced automatically via static tests in the official repository: `cmd/qalum-compose/boundary_test.go` and `desktop/tests/Qalum.Desktop.Tests/PluginBoundaryTests.cs`):

1. **Route all operations through the [Daemon API](./daemon-api-protocol)**: Never parse `.qalum/config` or `qalum-compose.yaml` yourself—pass directory or file paths to the daemon via API calls.
2. **Never read or write any file under `~/.qalum/`**: If your plugin needs to persist its own UI preferences, store them in a dedicated directory (for example, Desktop uses `QALUM_DESKTOP_HOME`).
3. **Never spawn the `qalum` CLI as a subprocess**: If the daemon is not running, print a friendly message prompting the user to run `qalum daemon start` and exit non-zero.
4. **Derive the IPC endpoint and negotiate versions directly**: Compute the Unix socket or Windows Named Pipe from `QALUM_CONFIG_HOME` / `~/.qalum`, then call `GET /_ping` on startup to check `API-Version` and `Min-API-Version`.
5. **Inherit the CLI's language and interactivity settings**: Respect `--lang`, `--interactive`, and `--no-interactive` on the command line first; when unspecified, fall back to the `language` and `interactive` fields from `GET /v1.2/info`.
