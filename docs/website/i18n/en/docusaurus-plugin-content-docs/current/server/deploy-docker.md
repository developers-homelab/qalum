---
sidebar_position: 2
title: Deploy with the Official GitHub Image (GHCR)
description: Pull the official multi-architecture image from GitHub Container Registry, launch a test or production deployment with Docker Compose, and create your first administrator.
---

# Quick Deployment with the Official GitHub Image (GHCR)

**What you'll accomplish on this page**: Launch `qalum-server` using the official GitHub container image, avoid the most common container networking pitfalls, and securely create your first administrator account to sign in to the Web Console.

## Meet the Official GitHub Container Image (GHCR)

On every official release, GitHub Actions builds a tested binary with the latest Web Console already embedded and publishes it to **GitHub Container Registry**:

```text
ghcr.io/developers-homelab/qalum-server:<version-tag>
```

- **Multi-architecture out of the box**: The same tag supports both `linux/amd64` (standard x86 servers) and `linux/arm64` (AWS Graviton, Raspberry Pi, Apple Silicon)—Docker automatically pulls the right one.
- **Ultra-lightweight**: Built on `alpine:3.20`, containing only `qalum-server`, `seedadmin`, CA certificates, and `wget`, with no extra build tools.
- **Choosing a version tag**:
  - For production, pin a version such as **`0.9`** (tracks the latest `0.9.x`) or an exact patch version like **`0.9.1`**.
  - To preview upcoming builds, use a prerelease tag like **`0.10.0-beta.1`**.

Pull and verify the image first:

```bash
docker pull ghcr.io/developers-homelab/qalum-server:0.9
docker run --rm ghcr.io/developers-homelab/qalum-server:0.9 -version
```

---

## Scenario A: Local or Single-Host Quick Trial (No External Database)

If you'd like to try out the full system on your own machine or a test host, all you need is one `docker-compose.yml`:

```yaml title="docker-compose.yml (Single-host quick trial)"
name: qalum-demo

services:
  qalum-server:
    image: ghcr.io/developers-homelab/qalum-server:0.9
    restart: unless-stopped
    ports:
      - "127.0.0.1:18080:18080"
      - "127.0.0.1:18081:18081"
    volumes:
      - qalum-data:/var/lib/qalum
    environment:
      # An empty string skips reading an external YAML file and uses the environment variables below
      QALUM_SERVER_CONFIG: ""
      QALUM__SERVER__LISTEN: "0.0.0.0:18080"
      QALUM__SERVER__ADMIN_LISTEN: "0.0.0.0:18081"
      QALUM__SERVER__DATA_DIR: "/var/lib/qalum"
      QALUM__CONTROL__HOST: "127.0.0.1:18080"
      QALUM__DOMAINS__0__ID: "default"
      QALUM__DOMAINS__0__HOST: "tunnel.local.example.test"
      QALUM__DOMAINS__0__DEFAULT: "true"
      # Creates the first administrator (only takes effect when no admin exists yet)
      QALUM__SEED__USERNAME: "admin"
      QALUM__SEED__PASSWORD: "ChangeMeStrong123!"
    healthcheck:
      test: ["CMD", "wget", "-q", "--spider", "http://127.0.0.1:18081/healthz"]
      interval: 10s
      timeout: 5s
      retries: 3

volumes:
  qalum-data:
```

Start it and verify:

```bash
docker compose up -d
curl -s http://127.0.0.1:18081/healthz
```

Once you see an OK response, open `http://127.0.0.1:18080/console/` in your browser and sign in with the `admin` account you just configured—you're in the Qalum Web Console!

---

## Scenario B: Production Template (GHCR + PostgreSQL 16 + Redis 7)

For a long-running team deployment, keep general settings in a `config.yaml` file and inject secrets like database passwords through environment variables:

### 1. Create `config.yaml`

```yaml title="config.yaml"
server:
  listen: "0.0.0.0:18080"
  adminListen: "0.0.0.0:18081"
  dataDir: "/var/lib/qalum"

proxy:
  forwardedHeaders: true
  # Enter the exact IP of your front reverse proxy here (see the next page)
  trustedProxies:
    - "172.21.0.5/32"

control:
  host: "control.example.com"

domains:
  - id: default
    host: "tunnel.example.com"
    default: true
    reservedLabels: [www, api, admin, control]

audit:
  retention: 365d
  archive:
    dir: "/var/lib/qalum/audit-archive"
```

### 2. Create the Production `docker-compose.yml`

```yaml title="docker-compose.yml (Production)"
name: qalum-prod

services:
  postgres:
    image: postgres:16-alpine
    restart: unless-stopped
    environment:
      POSTGRES_USER: qalum
      POSTGRES_PASSWORD: "${POSTGRES_PASSWORD:?Please set POSTGRES_PASSWORD}"
      POSTGRES_DB: qalum
    volumes:
      - qalum-pgdata:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U qalum -d qalum"]
      interval: 5s
      timeout: 3s
      retries: 15

  redis:
    image: redis:7-alpine
    restart: unless-stopped
    command:
      - redis-server
      - --requirepass
      - "${REDIS_PASSWORD:?Please set REDIS_PASSWORD}"
      - --maxmemory
      - 256mb
      - --maxmemory-policy
      - noeviction
    volumes:
      - qalum-redisdata:/data
    healthcheck:
      test: ["CMD", "redis-cli", "-a", "${REDIS_PASSWORD}", "ping"]
      interval: 5s
      timeout: 3s
      retries: 15

  qalum-migrate:
    image: ghcr.io/developers-homelab/qalum-server:0.9.1
    restart: "no"
    depends_on:
      postgres:
        condition: service_healthy
    command: ["-migrate"]
    environment:
      QALUM_SERVER_CONFIG: ""
      QALUM__DATABASE__URL: "postgres://qalum:${POSTGRES_PASSWORD}@postgres:5432/qalum?sslmode=disable"
      QALUM_MIGRATION_RUNTIME_URL: "postgres://qalum_app:${POSTGRES_APP_PASSWORD:?Set POSTGRES_APP_PASSWORD}@postgres:5432/qalum?sslmode=disable"

  qalum-server:
    image: ghcr.io/developers-homelab/qalum-server:0.9.1
    restart: unless-stopped
    depends_on:
      qalum-migrate:
        condition: service_completed_successfully
      redis:
        condition: service_healthy
    ports:
      - "127.0.0.1:18080:18080"
      - "127.0.0.1:18081:18081"
    volumes:
      - ./config.yaml:/etc/qalum/config.yaml:ro
      - qalum-data:/var/lib/qalum
      - qalum-audit-archive:/var/lib/qalum/audit-archive
    environment:
      QALUM__DATABASE__URL: "postgres://qalum_app:${POSTGRES_APP_PASSWORD}@postgres:5432/qalum?sslmode=disable"
      QALUM__CACHE__URL: "redis://:${REDIS_PASSWORD}@redis:6379/0"
      QALUM__SEED__USERNAME: "admin"
      QALUM__SEED__PASSWORD: "${INITIAL_ADMIN_PASSWORD}"
      GOMEMLIMIT: "512MiB"
    healthcheck:
      test: ["CMD", "wget", "-q", "--spider", "http://127.0.0.1:18081/healthz"]
      interval: 10s
      timeout: 5s
      retries: 3

volumes:
  qalum-pgdata:
  qalum-redisdata:
  qalum-data:
  qalum-audit-archive:
```

**Upgrading to the development build using panGOlin `v0.8.5`**: the pinned Qalum `0.9.1` image above still uses framework `v0.8.0`. Change both `qalum-migrate` and `qalum-server` images to the same updated release or locally built image containing this upgrade; framework version `0.8.5` is not a Qalum image tag. Back up the database and stop the old server, run the new migrator with administrator credentials to apply API-key index migration `4930001`, then start the new server with its application login. This is required even when higher Qalum `5000000+` migrations are already installed. See [upgrade guidance](./maintenance) for compatibility and OIDC considerations.

Before deployment, set `POSTGRES_PASSWORD`, `POSTGRES_APP_PASSWORD`, `REDIS_PASSWORD`, and `INITIAL_ADMIN_PASSWORD`. Only PostgreSQL and `qalum-migrate` receive the database administrator password; the server uses the separate `qalum_app` login. Percent-encode passwords embedded in URLs.

When upgrading, back up the database and stop the old server first. Then run `docker compose up -d --force-recreate qalum-migrate qalum-server` so the new migrator runs again and completes before the server starts. See [upgrade guidance](./maintenance) for role-origin reconciliation and rollback.

:::danger Two Container Pitfalls to Check Before Going Live
1. **Bind `0.0.0.0` inside the container—never `127.0.0.1`**: If `server.listen` is set to `127.0.0.1:18080`, traffic forwarded by Docker drops immediately with an empty reply, yet the container's own `healthcheck` stays green (`healthy`), making it painful to debug! Restrict host exposure via Compose's `127.0.0.1:18080:18080` port mapping instead.
2. **Don't add `command: ["-config", ...]` in Compose**: The image already sets `QALUM_SERVER_CONFIG=/etc/qalum/config.yaml` by default; passing `-config` on the command line overrides environment variables.
:::

## Creating the First Admin & Password Recovery

- **First startup**: Setting `QALUM__SEED__USERNAME` and `QALUM__SEED__PASSWORD` (or adding a `seed:` block in `config.yaml`) automatically creates the initial administrator. Once an active administrator exists, **these seed values will never overwrite a password you've changed**.
- **Forgot every administrator password**: Temporarily set `QALUM__SEED__RESET_ADMIN=true` and restart the container once to force-reset the password (this writes an audit record). Sign in, set a fresh password, and remember to remove the variable afterward.
- **Using SQLite and the server won't start**: The image includes an offline tool—run `docker compose exec qalum-server seedadmin -db /var/lib/qalum -user admin` to generate a new random administrator password.

> Running the standalone `qalum-server` binary directly on a Linux, macOS, or Windows host? It's just one command: `qalum-server -config config.yaml` (and in that case, binding `server.listen` to `127.0.0.1:18080` works great).

:::tip Next Step
With the container up and running, place a public HTTPS reverse proxy in front of it → **[Configure a Reverse Proxy (Traefik / Nginx / Caddy)](./reverse-proxy)**.
:::
