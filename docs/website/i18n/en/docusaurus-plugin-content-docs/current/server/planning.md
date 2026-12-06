---
sidebar_position: 1
title: "Before You Deploy: Domains, Certificates & Architecture"
description: "Plan your Qalum Server deployment before spinning up containers: domain separation, DNS records, wildcard TLS certificates, firewall ports, and database sizing."
---

# Before You Deploy: Domains, Certificates & Architecture

**What you'll accomplish on this page**: Spend 5 minutes planning your domains, HTTPS certificates, firewall ports, and database tier before starting any containers—saving yourself from "my certificate doesn't cover this subdomain" or re-architecting after launch.

## Production Architecture at a Glance

`qalum-server` is intentionally lean and speaks **plain HTTP only**. Public HTTPS encryption and certificate renewal are handed off to the reverse proxy you already know (Traefik, Nginx, or Caddy):

```mermaid
flowchart TB
  User["External Visitors / Developer CLI / Console Browser"]
  Proxy["Reverse Proxy (Public :80 / :443)<br/>Handles HTTPS & Wildcard Certificates"]
  Pub["qalum-server Public Port (:18080)<br/>Tunnel Traffic · Control Channel · Web Console"]
  Admin["qalum-server Admin Port (:18081)<br/>Health Checks · Prometheus Metrics (Internal Only)"]
  Debug["Debug Listener (127.0.0.1:8082)<br/>Go pprof (Loopback Only)"]

  User -->|"HTTPS / WSS"| Proxy
  Proxy -->|"HTTP/1.1"| Pub
  Pub --- Admin
  Pub --- Debug
```

## Step 1: Plan Two Separate Domains

Before deploying Qalum Server, plan two separate hostnames in your DNS dashboard:

| Role | Suggested Example | Purpose | DNS Record to Create |
|---|---|---|---|
| **Control Host** | `control.example.com` | Where teammates sign in to the Web Console and where CLI / Remote clients connect | `A` / `AAAA` pointing to your reverse proxy's public IP |
| **Tunnel Domain** | `tunnel.example.com` | Every tunnel receives `<name>.tunnel.example.com` | **`*.tunnel.example.com`** wildcard `A` / `AAAA` pointing to the same reverse proxy |

:::warning Why Separate Domains? And Watch Out for Wildcard Certificates!
1. **Security isolation**: Tunnel URLs serve developers' local test sites. Keeping the management console (`control.example.com`) and the tunnel domain (`*.tunnel.example.com`) at separate hierarchy levels cleanly isolates cookies and origin trust boundaries (and the server refuses to start if both are set to the same hostname).
2. **A wildcard certificate only covers one level**: A `*.example.com` certificate **does not cover** `demo.tunnel.example.com`! You must obtain a dedicated wildcard certificate for `*.tunnel.example.com` via **DNS-01 validation** (for example, with a Cloudflare or Route53 API token—HTTP-01 cannot issue wildcard certificates).
:::

## Step 2: Plan Your Firewall Ports

| Port | Expose To | Purpose |
|---|---|---|
| **80 / 443 (Reverse Proxy)** | Internet (or corporate VPN) | The single public entry point handling all HTTPS and WebSocket connections |
| **18080 (Public Listener)** | **Reverse proxy only** | Never expose port 18080 directly to the internet—traffic on this port is not TLS-encrypted |
| **18081 (Admin Listener)** | **Internal monitoring / localhost only** | Serves `/healthz`, `/readyz`, and `/metrics`; never expose through the reverse proxy |
| **8082 (Debug Listener)** | **Localhost `127.0.0.1` only** | Serves runtime profiling at `/debug/pprof/`; never expose externally |

## Step 3: Choose a Database and Cache for Your Team Size

Qalum ships with a zero-setup embedded database and also supports external production databases and Redis. Pick the tier that matches your team:

| Team Size & Scenario | Database | Cache (`cache.url`) | Why It Fits |
|---|---|---|---|
| **Personal testing / small team (up to 10 people)** | **Embedded SQLite (default)** | Not needed (uses in-memory state) | Zero external dependencies—just mount a persistent volume at `/var/lib/qalum` and back it up regularly |
| **Mid-to-large team / production operations** | **PostgreSQL 16** (or **MySQL 8.4**) | **Redis 6.2+** (or Valkey) | Fits into existing company DB backup workflows; adding Redis ensures restarts don't drop in-flight `qalum login` approvals or reset password brute-force counters |

:::info Start Simple and Add Components When Needed
Even with PostgreSQL and Redis, tunnel routing is currently served by a single `qalum-server` instance—you don't need a complex cluster on day one. A single host with 2 vCPU and 1–2 GB RAM comfortably supports everyday tunnel traffic for most engineering teams.
:::

:::tip Next Step
With your domains and sizing clear, launch the server using the official GitHub container image → **[Deploy with the Official GitHub Image (GHCR)](./deploy-docker)**.
:::
