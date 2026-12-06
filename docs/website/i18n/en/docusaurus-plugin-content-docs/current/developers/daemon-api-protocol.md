---
sidebar_position: 1
title: Daemon API Protocol Basics (Transport, Security & Streaming)
description: Deep dive into the Qalum Daemon owner-only local IPC transport, Windows SDDL and Unix socket permissions, endpoint derivation, version negotiation, NDJSON streaming, and error schema.
---

# Daemon API Protocol Basics (Transport, Security & Streaming)

**Who this guide is for**: Engineers who need to automate local tunnels programmatically, build custom monitoring tools, or author Qalum CLI plugins. For the complete OpenAPI 3.1 specification, download [`qalum-daemon.yaml`](/qalum-daemon.yaml).

The Qalum Daemon API follows the same design philosophy as the Docker Engine API: **HTTP/1.1 REST over local IPC** + **URL path version prefixes (`/v1.2/...`)** + **chunked NDJSON live streaming**. Whether it is the `qalum` CLI, `qalum-compose`, or Qalum Desktop, every first-party tool is simply a standard client of this protocol.

## 1. Why No TCP Port? Owner-Only Local IPC Design

The daemon **never listens on any TCP port (not even `127.0.0.1`)**, because any other user account on the same machine could connect to a loopback port. Instead, it uses each operating system's native owner-only IPC mechanism:

| Platform | IPC Endpoint Location | OS Permissions & Implementation Details |
|---|---|---|
| **Linux / macOS** | `<config-dir>/run/daemon.sock` | Creates the `run/` directory with `0700` first, then calls `bind()` (atomic mutual exclusion to prevent TOCTOU race conditions), and sets socket mode to `0600`. Path length is bounded by the kernel `sockaddr_un.sun_path` limit: **107 bytes on Linux, 103 bytes on macOS**; set a shorter `QALUM_CONFIG_HOME` if your path exceeds this limit. |
| **Windows** | `\\.\pipe\qalum-daemon-<scope>` | Named Pipe secured with a protected SDDL `D:P(A;;GA;;;<UserSID>)(A;;GA;;;SY)` (disables permission inheritance and grants full control solely to the current logged-in user SID and LocalSystem, equivalent to Unix `0600`). |

### Endpoint Derivation Formula (Required for All Clients)

The daemon has no environment variable to override its endpoint directly—**one config directory maps deterministically to one daemon** (to talk to another daemon, switch `QALUM_CONFIG_HOME`; `QALUM_HOST` is only used with API keys and never participates in endpoint derivation):

1. Resolve the config directory: `QALUM_CONFIG_HOME` (if unset, defaults to `~/.qalum`, or `%USERPROFILE%\.qalum` on Windows).
2. Convert it to a **normalized absolute path** (equivalent to Go's `filepath.Clean(filepath.Abs(home))`: strip trailing slashes while preserving original casing).
3. **Compute `<scope>` on Windows**: UTF-8 encode the normalized path, take its **SHA-256** digest, and use the **first 4 bytes (8 lowercase hexadecimal characters)**.

Verify the local endpoint quickly:

```bash
qalum daemon status --json
# Even when the daemon is stopped, the response's socket field prints the exact path
```

## 2. CSRF & Rebinding Protection Middleware

Every incoming HTTP request passes through three middleware layers (see `internal/cli/daemon/server.go`):

1. **Activity timer (`activity`)**: Any in-flight request pauses the idle shutdown countdown until the response finishes, at which point the timer restarts.
2. **Host and origin check (`checkOrigin`, modeled on Tailscale LocalAPI)**:
   - The `Host` header (with any port stripped) **must match `qalum-daemon` exactly**; otherwise the daemon responds with **`403 Forbidden`** (`error_code: "forbidden"`).
   - **`Origin` and `Referer` headers are forbidden**: If either header is present, the daemon always returns **`403 Forbidden`** to prevent malicious web pages from issuing cross-origin calls over a forwarded socket.
3. **Version prefix stripping (`versioned`)**: Parses `/v<major>.<minor>/...` and verifies that the requested version is within the daemon's supported range.

```bash title="Testing directly with curl on Linux / macOS"
SOCK="$(qalum daemon status --json | jq -r .socket)"
curl --unix-socket "$SOCK" -H "Host: qalum-daemon" http://qalum-daemon/v1.2/info
```

## 3. API Version Negotiation & Forward Compatibility

The daemon currently supports **`Min-API-Version: 1.0`** through **`API-Version: 1.2`**:

1. On startup, the client calls **`GET /_ping`** (without a version prefix) and reads `API-Version` and `Min-API-Version` from the response headers.
2. Pick the highest version supported by both sides as the path prefix for all subsequent calls (for example, `/v1.2/tunnels`); out-of-range versions return `400 api_version_unsupported`.
3. **Schema evolution rules**: Adding new JSON fields does **not** bump the API version, so clients **must ignore unknown fields** during deserialization. Only removing fields or changing semantics triggers a version bump.

| Version | Key Additions |
|---|---|
| `1.0` | System info, tunnel lifecycle, live events, logs, request inspection & replay, local inspector web UI, login stream, Remote toggle |
| `1.1` | User config CRUD (servers, connections, rename), diagnostics (`/diagnostics`), credential management (`DELETE /credentials/{server}`), Remote pairing & per-connection permissions, `config`/`credentials`/`remote` events |
| `1.2` | Local config (`dir`/`scope` parameters and `/local-config`), automatic ports & multiple candidates (`candidates`/`pid`), full stack endpoints (`/stacks`), per-launch connection overrides (`overrides`), `Status` reporting `language`/`interactive` |

## 4. NDJSON Streaming & Event Backpressure

All long-lived endpoints respond with `Content-Type: application/x-ndjson` (one standalone JSON object per line, flushed immediately after each write):

- **Closing the connection cancels / stops**: For non-detached (`detach: false`) tunnel creation or stack `up` streams, closing the HTTP connection tells the daemon to immediately close the tunnels opened by that request. For `/logins` or `/pairings` streams, closing the connection aborts the flow without writing any credential.
- **Event subscription backpressure (`GET /events`)**:
  - Subscribing does **not** replay historical snapshots—the race-free synchronization pattern is: **open `/events` first → call `GET /tunnels` (and other list endpoints) → apply subsequent events**.
  - Each subscriber has a bounded buffer of **256 events**. If a slow consumer lets the buffer overflow, the daemon actively drops the subscription rather than delivering a stream with silent gaps. Upon detecting a disconnect, clients should reconnect and re-fetch the snapshot.
  - While at least one client is subscribed to `/events`, the daemon automatically pauses its idle auto-shutdown countdown (`idle_paused` in `GET /info` reports `"subscribers"`).

## 5. Unified Error Model (`APIError`)

Every error—including `404` and `405 Method Not Allowed` (with an `Allow` header)—returns the same JSON envelope:

```json
{
  "error": "\"demo\" is already connected; run qalum disconnect demo first",
  "error_code": "already_running",
  "exit_code": 2,
  "tunnel": { "name": "demo", "state": "connected", "local": 3000 }
}
```

- `error`: Human-readable English message for debugging and logs.
- `error_code`: Stable machine-readable identifier; localized clients should map this code to translated UI strings.
- `exit_code`: Corresponding CLI exit code (`0`–`6`).
- **Contextual fields**: `tunnel` (conflicting or failed tunnel), `exchange` (failed replay record), `web` (includes `free_port` when a port is occupied), `candidates` (candidate local services for `auto_port_ambiguous`), `connection` (the failing connection in a stack), `server` (on `401 not_logged_in` for a stack, carries the missing-credential server's `name` and `host`, ready to pass to `POST /logins`).

### Complete `error_code` Index

| Category | Error Codes |
|---|---|
| **Protocol & Routing** | `bad_request`, `api_version_unsupported`, `forbidden`, `not_found` |
| **Tunnels & Local Ports** | `already_running`, `no_such_tunnel`, `not_connected`, `tunnel_running`, `local_port_not_listening`, `auto_port_needs_local_config`, `auto_port_ambiguous` |
| **Config & Local Config** | `config_unreadable`, `config_unwritable`, `server_not_found`, `server_exists`, `server_host_taken`, `connection_not_found`, `connection_exists`, `local_config_not_found`, `local_config_exists` |
| **Login & Credentials** | `not_logged_in`, `no_credential`, `invalid_credential`, `credential_busy`, `login_in_progress`, `no_such_login`, `no_question` |
| **Inspection & Replay** | `no_such_exchange`, `not_replayable`, `replay_failed`, `port_in_use` |
| **Remote** | `not_paired`, `pairing_in_progress`, `remote_target_unavailable` |
| **Stacks** | `stack_not_found`, `stack_exists`, `stack_invalid`, `stack_file_not_found`, `stack_name_changed` |

:::note About the Client-to-Server Tunnel Wire Protocol
The WebSocket control channel (`/connect`) between the daemon and `qalum-server` currently supports wire protocol versions 2 and 3 (negotiated automatically during the handshake):
- Maximum single body chunk: **32 KiB**; maximum single frame: **256 KiB**.
- **Wire Protocol v3 (0.7.0+)** sends bodies with a 4-byte binary header (`0x01 | flags | uint16_be(sidLen) | sid | rawPayload`), eliminating the 33% Base64 overhead, and introduces per-stream flow control windows (`StreamWindow = 4 MiB`, `WindowGrant = 1 MiB`) so a single slow download cannot stall other requests sharing the tunnel.
:::
