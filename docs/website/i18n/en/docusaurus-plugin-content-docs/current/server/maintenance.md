---
sidebar_position: 6
title: Backups, Upgrades, Monitoring & Troubleshooting
description: "Day-2 operations guide for Qalum Server: backup and safe upgrade rules, audit archive hash-chain verification, health checks and Prometheus metrics, and a rapid troubleshooting table."
---

# Backups, Upgrades, Monitoring & Troubleshooting

**What you'll accomplish on this page**: Build a calm, reliable day-2 operations rhythm—knowing what to back up so nothing is missed, what to check before upgrading, how to wire up monitoring and alerts, and where to look first when something goes sideways in the middle of the night.

## 1. Backups & Upgrade Rules

### The Three Things to Back Up
1. **Database**:
   - **Embedded SQLite** (WAL mode): Run `sqlite3 /var/lib/qalum/qalum.db ".backup '/backup/qalum.db'"`, or stop the service first and copy the database file together with its `-wal` and `-shm` files.
   - **PostgreSQL / MySQL**: Use your standard `pg_dump`, `mysqldump`, or volume snapshot workflow.
   - *(Redis only holds short-lived sign-in state that expires in minutes and doesn't need backups—however, protect its network access and password with the same rigor as your database, and set `maxmemory-policy noeviction`.)*
2. **Audit archive directory** (if `audit.archive.dir` is set): All `audit-*.jsonl` and `.manifest.json` files inside it.
3. **Your `config.yaml` and external secret inventory**.

### Golden Rules Before Upgrading
- **Back up the database before every upgrade**: Qalum database schemas only migrate forward—**an older binary will refuse to start against a newer database**. If you ever need to roll back, you must restore the pre-upgrade database backup alongside the older binary.
- **Upgrade CLI and Server independently**: Starting with 0.7.0, clients and servers automatically negotiate the highest protocol version both support (each release remains compatible with the previous minor version), so your whole team doesn't need to upgrade on the same day.

:::warning Database Schema Change When Upgrading from `v0.8.0` to `v0.9.0`
Starting in `v0.9.0`, `qalum-server` adopts the modular **panGOlin Framework** and a new database schema—**existing `v0.8.0` databases cannot be upgraded in place**. Back up your `v0.8.0` database first, start `v0.9.0` against a fresh database or volume, and re-seed the initial administrator (existing CLI/Desktop binaries remain wire-compatible and only need to re-run `qalum login`).
:::

### Upgrading from `v0.9.0` to `v0.9.1`

Qalum `v0.9.1` upgrades panGOlin Framework to `v0.8.0`, fixing PostgreSQL role authorization and administrator audit access. Qalum and the framework have separate version numbers.

Back up the database and stop the old server first. Existing `v0.9.0` framework databases support in-place migration. For PostgreSQL, run the new `qalum-server -migrate` with a database administrator connection before starting the server with an application login that inherits `pangolin_app`. Set `QALUM__DATABASE__URL` separately for each process; keep administrator credentials out of the running server. The migrator can provision a missing application login through `QALUM_MIGRATION_RUNTIME_URL`; otherwise the DBA manages that login.

SQLite and MySQL migrate when the new server starts. Manual and claim role origins are preserved; assignments without recorded origins require explicit classification using the [framework reconciliation guide](https://github.com/pangolin-framework/pangolin/blob/v0.8.0/docs/guides/oidc-origin-reconciliation.md). Do not delete migration records. Rollback requires restoring the pre-upgrade database backup as well as the old binary.

### Development: panGOlin Framework `v0.8.2`

The current `develop` branch uses framework `v0.8.2`; this is not part of the Qalum `v0.9.1` release. Back up the database and stop the old server first. For PostgreSQL, run the new `qalum-server -migrate` as the database administrator to apply API-key index migration `4930001`, then start the server with its application login. Higher Qalum `5000000+` versions do not remove this requirement. Runtime checks reject missing required migrations or mismatched recorded checksums.

Existing OIDC configuration and identity links are not rewritten. Issuers retain trailing slashes and must exactly match the IdP's published issuer; changing an issuer requires a separate provider. Subjects preserve case, interior spaces, and printable Unicode, and reject surrounding whitespace, control characters, and values over 255 bytes. Check discovery metadata before upgrading and use identity IDs returned by the API when unlinking, without normalizing subjects yourself.

### Periodically Verify Your Audit Trail Hasn't Been Tampered With
Qalum links audit records together in a cryptographic hash chain. Schedule this check weekly or monthly:

```bash
qalum admin audit verify
```

It validates both the database and every archive file in `audit.archive.dir`, checking SHA-256 digests and continuous hash-chain links. To manually archive older records ahead of schedule and slim down the database, preview first with `qalum admin audit archive --dry-run` before running it for real (each archived batch is read back and verified before removal from the database).

---

## 2. Monitoring & Live Performance Profiling

### Health Checks & Prometheus (Admin Listener `:18081`)

| Endpoint | Recommended Use |
|---|---|
| `GET /healthz` | Container / Kubernetes liveness probe |
| `GET /readyz` | Readiness probe |
| `GET /metrics` | Prometheus scrape target |

Five key metrics to watch:
- `qalum_active_tunnels` / `qalum_active_channels`: Currently active tunnels and control connections
- `qalum_requests_total{category}`: Total public tunnel requests (grouped by status class—ideal for 5xx spike alerts)
- `qalum_request_duration_microseconds_sum{category}`: Cumulative request latency
- `qalum_channel_events_total{event}`: Control channel connect and disconnect event counts

### Capturing Live Go Profiles When Things Stall (Debug Listener `127.0.0.1:8082`)

Enabled on loopback by default so you can inspect a live server without restarting (`/debug/pprof/cmdline` is disabled to prevent leaking secrets):

```bash
# Dump all goroutines from inside the container (first stop when investigating hangs)
docker exec <container-name> wget -qO- 'http://127.0.0.1:8082/debug/pprof/goroutine?debug=2' > goroutines.txt

# Capture a 30-second CPU profile or a memory heap snapshot
docker exec <container-name> wget -qO- 'http://127.0.0.1:8082/debug/pprof/profile?seconds=30' > cpu.pprof
docker exec <container-name> wget -qO- 'http://127.0.0.1:8082/debug/pprof/heap' > heap.pprof
```

---

## 3. Rapid Troubleshooting Reference

| Symptom | Most Likely Cause | How to Fix |
|---|---|---|
| **Container reports `healthy`, but browsers can't connect to `:18080`** | `server.listen` inside the container is set to `127.0.0.1:18080`, so external traffic is refused while the in-container healthcheck still passes | Change it to `0.0.0.0:18080` and restrict host access via Compose's `127.0.0.1:18080:18080` port mapping |
| **Console and audit logs show the reverse proxy's private IP for every client** | `proxy.trustedProxies` is missing or too broad (e.g., an entire `/16` subnet) | Check the `peer=` hint in the logs and narrow `trustedProxies` to the proxy container's single IP (`/32`) |
| **Opening a public tunnel URL shows a certificate error or self-signed warning** | You only issued `*.example.com`, which doesn't cover the deeper `*.tunnel.example.com` level | Issue a dedicated wildcard certificate for `*.tunnel.example.com` using DNS-01 validation |
| **Large uploads through a tunnel fail with `504` after about 1 minute** | Traefik's default `readTimeout=60s` cuts off the request early | Set `readTimeout=0` on the Traefik entrypoint and let Qalum's `requestBodyIdleTimeout` handle idle connections |
| **Container exits immediately on startup (exit `2`)** | YAML syntax error, misspelled env var key, `forwardedHeaders` enabled without `trustedProxies`, or Control Host colliding with Tunnel Domain | Run `docker compose logs qalum-server`—the error message names the exact offending key |
| **Opening `/console/` says the frontend wasn't compiled in** | A manual build skipped running `npm run build` in `web/console` first | Build the frontend before compiling the Go binary, or switch to the official GHCR image |
| **Changing `QALUM_SERVER_CONFIG` has no effect** | Compose has an extra `command: ["-config", ...]`, and command-line flags take precedence over environment variables | Remove `command:` and check the `configuration loaded` startup log line to confirm which file was loaded |
| **Sign-in keeps returning `503 unavailable`** | `cache.url` is configured, but Redis is unreachable or out of memory (`noeviction`) | Check Redis connectivity and memory usage; sign-in recovers automatically once Redis is healthy again |
