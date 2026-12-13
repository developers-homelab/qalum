---
sidebar_position: 5
title: Server Config Reference & Environment Variables
description: Complete reference table for all qalum-server config keys and defaults, three-layer precedence rules, QALUM__* environment variable mapping, and settings that update live without restart.
---

# Server Config Reference & Environment Variables

Use this page as a handy reference for every `qalum-server` config key and default value. At any time, you can also ask the binary itself for a complete list guaranteed to match your exact version 100%:

```bash
qalum-server -h
```

## Three-Layer Precedence & Merging Rules

`qalum-server` accepts config from three sources and merges them **per key** (so overriding `control.host` won't wipe out `control.pongTimeout` next to it):

```text
Highest  Command-line flags  --server.listen=0.0.0.0:18080   (= sign is required)
   │     Environment vars    QALUM__SERVER__LISTEN=0.0.0.0:18080
   │     YAML file           -config /etc/qalum/config.yaml or QALUM_SERVER_CONFIG
Lowest   Built-in defaults
```

### How to Name Environment Variables (`QALUM__` Rules)

- Start with a double underscore **`QALUM__`** and separate every nesting level with a **double underscore `__`**; use `0`, `1`, ... for array elements.
- Convert camelCase inside a single field name to `UPPER_SNAKE_CASE` with a single underscore (for example, `adminListen` → `ADMIN_LISTEN`).
- Examples: `domains[0].host` → `QALUM__DOMAINS__0__HOST`; `identity.providers[0].clientSecret` → `QALUM__IDENTITY__PROVIDERS__0__CLIENT_SECRET`.
- **Strict guardrails**: Any misspelled `QALUM__*` key refuses to start (exit `2`) and suggests the right spelling. Missing an underscore (such as `QALUM_CONTROL_HOST`) emits a startup `WARN`. Overridden keys log only their source—**values are never printed**.
- **Value formats**: Durations use `30s`, `5m`, `1h30m`; sizes use `32MiB`, `1GiB`; regular lists are comma-separated `a,b,c` (replaces the full list); OIDC group lists (`allowedGroups`, `adminGroups`) are newline-separated (`\n`) so they don't clash with commas inside LDAP DNs; map fields (`allowedClaims`, `labels`, `integrations`) can only be defined in YAML.

:::tip Which Settings Update Live in the Console Without Restart?
Sign in to the Web Console and open **Manage / Settings** to edit these live: `console.pollInterval`, `accessTokenTTL`, `sessionTTL`, `idleTimeout`, `identity.registration`, `limits.*`, `tunnels.gracePeriod`, `tunnels.randomFallback`, `audit.retention`, plus adding tunnel domains and console-managed OIDC providers.
:::

---

## Full Config Quick Reference

### Core Networking & Data (`server` / `proxy` / `control` / `domains`)

| Config Key | Default | Description |
|---|---|---|
| `server.listen` | `127.0.0.1:8080` | Public listen address (set to `0.0.0.0:18080` inside containers) |
| `server.adminListen` | `127.0.0.1:8081` | Admin listen address (`/healthz`, `/readyz`, `/metrics`) |
| `server.debugListen` | `127.0.0.1:8082` | Debug listener (`/debug/pprof/`); set `""` to disable |
| `server.dataDir` | `.` | Directory for the SQLite database and local state (mount a persistent volume in containers) |
| `server.drainTimeout` | `30s` | Grace period to wait for in-flight requests to finish after a shutdown signal |
| `server.nodeID` | Hostname | Node label shown in the console's live view |
| `proxy.forwardedHeaders` | `false` | Whether to trust `X-Forwarded-*` headers (requires one of the next two settings when enabled) |
| `proxy.trustedProxies` | Empty | Exact IPs or CIDRs of trusted reverse proxies |
| `proxy.trustedHopCount` | `0` | Number of reverse proxy hops (mutually exclusive with `trustedProxies`) |
| `proxy.proxyProtocol` | `false` | Enable PROXY protocol v1/v2 (for L4 load balancers) |
| `control.host` | — | Management hostname (Control Host) |
| `control.keepaliveInterval` / `pongTimeout` | `30s` / `10s` | Control channel heartbeat interval and disconnect timeout |
| `control.allowedOrigins` | Empty | Allowed WebSocket Origin list for the control channel |
| `domains[].id` / `host` / `default` | — | Tunnel domains (at least one entry must set `default: true`) |
| `domains[].reservedLabels` | Merged with built-ins | Extra subdomain labels blocked from allocation (built-ins already reserve `www`, `api`, `admin`, `control`, `mail`, `smtp`, `imap`, `ftp`, `ns`, `mx`, `autodiscover`, `_domainkey`, `_dmarc`) |

### Limits, Tunnels, Audit & Console (`limits` / `tunnels` / `audit` / `console`)

| Config Key | Default | Description |
|---|---|---|
| `limits.maxRequestBody` / `maxResponseBody` | `32MiB` / `1GiB` | Maximum single request and response body size |
| `limits.maxHeaderBytes` | `64KiB` | Maximum total request header size |
| `limits.responseHeaderTimeout` | `30s` | Timeout waiting for the local service to return response headers after a request enters the tunnel |
| `limits.requestBodyIdleTimeout` | `60s` | Bidirectional idle timeout when the caller stops sending a request body or stops reading a response body |
| `limits.maxStreamsPerTunnel` | `128` | Maximum concurrent requests per tunnel |
| `limits.maxTunnelsPerIdentity` | `10` | Maximum concurrent tunnels per account (`0` = unlimited) |
| `tunnels.gracePeriod` | `60s` | How long a prefix stays reserved for its original owner after an unexpected disconnect (returns `503` + `Retry-After` in the meantime) |
| `tunnels.randomFallback` | `false` | Whether to fall back to `<name>-<random>` when a requested name is already taken |
| `audit.retention` | `365d` | Audit retention period (`0` = keep forever) |
| `audit.archive.dir` | Empty | Directory where expired audit records are archived as JSONL and `.manifest.json` files |
| `console.enabled` | `true` | Whether to enable the `/console/` web UI and API |
| `console.accessTokenTTL` | `5m` | Access token lifetime (max `15m`, cannot exceed `sessionTTL`) |
| `console.sessionTTL` / `idleTimeout` | `720h` / `72h` | Absolute browser session lifetime and idle sign-out timeout |
| `console.pollInterval` | `5s` | Live view push and heartbeat interval (minimum `1s`) |

### External Database, Cache, Initial Admin & System Environment Variables

| Config Key / Variable | Default | Description |
|---|---|---|
| `database.url` | Empty (SQLite) | `postgres://...` (PostgreSQL 16) or `mysql://...` (MySQL 8.0.13+ / 8.4) |
| `QALUM_MIGRATION_RUNTIME_URL` | Unset | PostgreSQL migrator only: application login URL used to provision a missing login and grant `pangolin_app`; both connections must target the same database |
| `cache.url` | Empty (in-memory) | `redis://...`, `rediss://...`, or `unix://...` (Redis 6.2+ / Valkey) |
| `seed.username` / `password` / `name` / `resetAdmin` | — | Initial administrator creation and emergency password reset |
| `QALUM_SERVER_CONFIG` | Container default: `/etc/qalum/config.yaml` | Base YAML config file path (set `""` to use built-in defaults only) |
| `GOMEMLIMIT` / `GOMAXPROCS` | Unset | Go soft memory limit (e.g., `512MiB`) and CPU parallelism cap |
| `SSL_CERT_FILE` / `SSL_CERT_DIR` | System default | Custom trusted CA bundle when calling an OIDC IdP signed by a private CA |

> The container image does not bundle `tzdata`, so all server log timestamps are in **UTC**. Process exit codes: `2` indicates a config error (server did not start); `1` indicates a runtime error (listener bind or database failure).
