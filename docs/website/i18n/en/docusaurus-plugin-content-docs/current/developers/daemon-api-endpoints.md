---
sidebar_position: 2
title: Daemon API v1.2 Endpoint Reference
description: "Complete quick reference for Qalum Daemon API v1.2 endpoints: system & events, tunnels, request inspection & replay, config & local config, stacks, logins & credentials, and Remote."
---

# Daemon API v1.2 Endpoint Reference

Prefix all paths with the negotiated version (for example, `/v1.2/...`) and include `Host: qalum-daemon`. For full schema types and examples, see the OpenAPI 3.1 specification: [`qalum-daemon.yaml`](/qalum-daemon.yaml).

> **About `?dir=<absolute-path>&scope=local|global` (v1.2)**: The daemon process never relies on its own working directory. Without `dir`, endpoints read and write only the user config. When you pass an existing absolute path in `dir`, the daemon walks upward to locate `.qalum/config` and applies the same merge and safety rules as the CLI.

## 1. System, Version, Events & Diagnostics

| Method | Path | Response | Description |
|---|---|---|---|
| `GET` | `/_ping` | `200 text/plain` (`OK`) | Liveness check and version negotiation via the `API-Version` and `Min-API-Version` headers |
| `GET` | `/v1.2/version` | `VersionInfo` | Returns `api_version`, `min_api_version`, `version`, `os`, `arch` |
| `GET` | `/v1.2/info` | `Status` | Returns `pid`, `socket`, `config_home`, `tunnels`, `idle_in_ms`, `idle_paused`, `subscribers`, `language`, `interactive`, `version`, `since` |
| `GET` | `/v1.2/events` | **NDJSON** `DaemonEvent` | Streams live events: `tunnel` (`created`/`state`/`removed`/`warning`), `daemon` (`stopping`), `config` (`changed`, with `resource: servers\|connections\|stacks`), `credentials` (`changed`), `remote` (`changed`) |
| `POST` | `/v1.2/shutdown` | `204` | Responds `204` first, then closes all tunnels and exits the daemon |
| `GET` | `/v1.2/diagnostics` | `DiagnosticResult[]` | Supports `?dir=&scope=`; runs the same checks as `qalum doctor --json` (does not read `QALUM_TOKEN`) |

## 2. Tunnel Management & Logs

| Method | Path | Response | Description |
|---|---|---|---|
| `GET` | `/v1.2/tunnels` | `200 TunnelInfo[]` | Lists all tunnels sorted by name (includes `origin`, `instance_id`, `scope`, `dir`, `stack`, `stack_connection`) |
| `POST` | `/v1.2/tunnels` | `201 TunnelInfo` (detached)<br/>`200` **NDJSON** `ConnectMessage` (foreground) | Opens a tunnel from `TunnelSpec`; returns `409 already_running` if active, `502 not_connected` if the handshake fails |
| `DELETE` | `/v1.2/tunnels` | `200 TunnelInfo[]` | Closes all tunnels and returns the closed list |
| `GET` | `/v1.2/tunnels/{name}` | `200 TunnelInfo` | Fetches a single tunnel's status (`404 no_such_tunnel`) |
| `DELETE` | `/v1.2/tunnels/{name}` | `200 TunnelInfo` | Waits until the tunnel is fully closed and returns its final state |
| `GET` | `/v1.2/tunnels/{name}/logs` | **NDJSON** `LogLine` | Emits in-memory buffered logs; add `?follow=true` to stream new lines continuously |

```json title="POST /v1.2/tunnels example (defaults to stored device key; private keys never cross IPC)"
{
  "name": "demo",
  "server": "work",
  "credential": { "kind": "stored" },
  "app": "demo",
  "accept_random": false,
  "service_host": "127.0.0.1",
  "service_port": 3000,
  "service_protocol": "http",
  "detach": true,
  "inspect": { "enabled": true, "max_entries": 200, "max_bytes": 52428800 }
}
```

To authenticate with an API key instead, set `credential` to `{ "kind": "token", "token": "pthk_...", "server_host": "https://control.example.com" }` (tokens are never echoed in responses, events, or logs).

## 3. Request Inspection, Replay & Local Inspector UI

| Method | Path | Response | Description |
|---|---|---|---|
| `GET` | `/v1.2/tunnels/{name}/exchanges` | `ExchangeList` or **NDJSON** `ExchangeMessage` | Supports `?full=true` (full payloads) and `?follow=true` (sends historical summaries and a `stats` boundary first, then live events) |
| `DELETE` | `/v1.2/tunnels/{name}/exchanges` | `200 Stats` | Clears all recorded requests for the tunnel |
| `GET` | `/v1.2/tunnels/{name}/exchanges/{id}` | `200 ExchangeDetail` | Retrieves full headers, body (`utf8` or `base64`), header rewrite diffs, and WebSocket messages for a single exchange |
| `POST` | `/v1.2/tunnels/{name}/exchanges/{id}/replay` | `201 Exchange` | Accepts `ReplaySpec` (`{}` replays as-is); returns `409 not_replayable` if not replayable or `502 replay_failed` if the local upstream is unreachable |
| `PUT` | `/v1.2/tunnels/{name}/recording` | `200 Stats` | Pass `{"enabled": true\|false}` to toggle recording live |
| `POST` | `/v1.2/inspector/sessions` | `200 WebInfo` | Starts the local inspector and issues a 60-second one-time login link (optional body `{"port": 4653, "lang": "zh-TW"}`; returns `409 port_in_use` with `web.free_port` if occupied) |
| `DELETE` | `/v1.2/inspector/sessions` | `200 WebInfo` | Immediately signs out all browsers viewing the local inspector |

## 4. Config, Local Config & Saved Connections

All endpoints below support `?dir=&scope=` (`GET /local-config` requires `dir`):

| Method | Path | Description |
|---|---|---|
| `GET` / `POST` | `/v1.2/local-config` | Walks upward to locate a local config (returns `{root, file}`), or creates a new `<dir>/.qalum/config` (`409 local_config_exists` if already present) |
| `GET` / `POST` | `/v1.2/servers` | Lists saved servers with key status (`approved\|pending\|none`), or adds a server (`409 server_exists` on duplicate name, `409 server_host_taken` on duplicate host) |
| `GET` / `PATCH` / `DELETE` | `/v1.2/servers/{name}` | Reads, updates the host of, or deletes a server (deleting a server does not remove its device key) |
| `PUT` | `/v1.2/current-server` | Switches the default server (`{"server": "work"}`) |
| `GET` / `POST` | `/v1.2/connections` | Lists or creates saved connections (local config supports `service_auto`, `service_dir`, `service_port_range`) |
| `GET` / `PUT` / `DELETE` | `/v1.2/connections/{name}` | Reads, overwrites, or deletes a saved connection |
| `POST` | `/v1.2/connections/{name}/rename` | Renames a connection (`{"name": "shop"}`) and updates Remote and daemon state accordingly; returns `409 tunnel_running` if currently running |
| `POST` | `/v1.2/connections/{name}/connect` | Opens a tunnel from a saved connection (`ConnectRequest`: `detach`, `server`, `pid`, `no_check`, `overrides`; ambiguous automatic ports return `409 auto_port_ambiguous` with `candidates`) |

## 5. Stacks

| Method | Path | Description |
|---|---|---|
| `GET` / `POST` | `/v1.2/stacks` | Lists registered stacks, or validates and registers a stack via `{"file": "..."}` / `{"dir": "..."}` (add `?dry_run=true` to validate without registering) |
| `GET` / `DELETE` | `/v1.2/stacks/{stack}` | Re-reads the stack file and returns per-connection and orphan tunnel states; `DELETE` closes all tunnels (including orphans) before unregistering, leaving the YAML file untouched |
| `POST` | `/v1.2/stacks/{stack}/up` | Starts connections in dependency order (`StackUpRequest`: `connections`, `profiles`, `server`, `detach`, `pids`; foreground mode streams **NDJSON** `StackMessage`) |
| `POST` | `/v1.2/stacks/{stack}/down` | Stops tunnels in reverse dependency order; accepts `{"remove_orphans": true}` |

## 6. Login Flow & Credentials

| Method | Path | Description |
|---|---|---|
| `POST` | `/v1.2/logins` | Starts a device-key login flow and streams **NDJSON** `LoginEvent` (`started` → `message`/`approve`/`question` → `done`/`error`; only one login may run at a time, otherwise `409 login_in_progress`) |
| `POST` | `/v1.2/logins/{id}/answer` | Answers a `question` prompt (verification code or new server name) with body `{"answer": "..."}` |
| `DELETE` | `/v1.2/logins/{id}` | Cancels an in-progress login |
| `GET` | `/v1.2/credentials` | Lists public device-key metadata for user config servers (status, ID, fingerprint, account; never exposes private keys) |
| `DELETE` | `/v1.2/credentials/{server}` | Revokes the device key on the server and removes the local key file (`409 credential_busy` if a login or pairing is in progress) |

## 7. Qalum Remote

| Method | Path | Description |
|---|---|---|
| `GET` | `/v1.2/remote` | Lists Remote status per server (`RemoteStatus[]`) |
| `PUT` | `/v1.2/remote/{server}` | Toggles `enabled` or `manage_connections` (either field may be sent independently; enabling while unpaired returns `422 not_paired`) |
| `POST` | `/v1.2/remote/{server}/pairings` | Starts Remote device pairing and streams **NDJSON** `RemotePairingEvent` (`approve` with URL and 8-character code → `done`/`error`; does not automatically enable Remote) |
| `GET` / `PUT` | `/v1.2/remote/{server}/connections` · `/{name}` | Queries or toggles whether a connection is allowed (`{"allowed": true\|false}`; add `?dir=&scope=local` to manage local config permissions) |
