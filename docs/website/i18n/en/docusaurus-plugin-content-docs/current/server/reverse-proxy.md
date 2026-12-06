---
sidebar_position: 3
title: Configure a Reverse Proxy (Traefik / Nginx / Caddy)
description: Forward Qalum traffic and WebSockets reliably through Traefik v3, Nginx, or Caddy—and avoid the most common trustedProxies and upload timeout pitfalls.
---

# Configure a Reverse Proxy (Traefik / Nginx / Caddy)

**What you'll accomplish on this page**: Wire up HTTPS termination, wildcard certificates, and WebSocket upgrades in front of `qalum-server` so external requests and client tunnels flow smoothly.

## Five Rules That Apply to Every Reverse Proxy

Before copying a template below, take 30 seconds to understand *why* these five settings matter—you'll be able to diagnose any proxy in seconds:

1. **Preserve the `Host` header verbatim**: `qalum-server` routes every incoming request solely by its `Host` header. If the proxy rewrites `Host`, every tunnel URL turns into a `404`.
2. **Disable buffering (`Buffering Off`)**: SSE streams, large downloads, and real-time events need bytes forwarded as they arrive. Buffering stalls responses until they time out.
3. **Set idle timeout to at least 120 seconds**: Control channels and Remote sessions are long-lived connections. Dropping idle connections too early forces constant disconnects and reconnects.
4. **Don't cap total request-read duration**: If someone uploads a 100 MB file through a tunnel and it takes longer than 60 seconds, proxies with a total read timeout (such as Traefik's 60-second default) cut the connection and return `504`. Let Qalum's built-in `requestBodyIdleTimeout` guard against stalled transfers instead.
5. **Configure `proxy.trustedProxies` precisely**: This tells Qalum which peer is your actual reverse proxy so it trusts the real client IP inside `X-Forwarded-For`.

:::danger The #1 Pitfall: Never Put an Entire Docker Subnet in `trustedProxies`!
Writing an entire CIDR like `172.18.0.0/16` into `trustedProxies` causes three problems at once:
1. Any other container on that network can spoof source IP addresses.
2. Audit logs and live console views show the proxy's IP instead of real client IPs.
3. **Brute-force login throttling locks out the entire company**: Password rate limiting is tracked per source IP. If everyone looks like they're coming from the same proxy IP, one person mistyping their password 20 times **forces everyone else to wait too!**

Instead, look up the proxy container's single IP when starting up (a bare IP and `/32` behave identically):
```bash
EDGE=$(docker inspect <proxy-container-name> --format '{{(index .NetworkSettings.Networks "<network-name>").IPAddress}}')
QALUM__PROXY__TRUSTED_PROXIES="$EDGE/32" docker compose up -d
```
If you run behind a cloud load balancer whose IPs change dynamically, set `proxy.trustedHopCount: 1` instead (one proxy hop; mutually exclusive with `trustedProxies`). Behind an L4 load balancer, enable `proxy.proxyProtocol: true`.
:::

---

## Template 1: Traefik v3

Traefik preserves `Host` and streams without buffering out of the box. The key settings are `readTimeout=0`, a DNS-01 certificate resolver, and **Traefik v3's Go regexp syntax**:

```yaml title="Traefik v3 (Key excerpt)"
services:
  traefik:
    image: traefik:v3.1
    command:
      - --entryPoints.web.address=:80
      - --entryPoints.websecure.address=:443
      - --entryPoints.websecure.transport.respondingTimeouts.idleTimeout=180s
      # Must be 0 so uploads taking longer than 60s aren't cut off with 504
      - --entryPoints.websecure.transport.respondingTimeouts.readTimeout=0
      - --entryPoints.web.http.redirections.entryPoint.to=websecure
      - --entryPoints.web.http.redirections.entryPoint.scheme=https
      - --providers.docker=true
      - --providers.docker.exposedbydefault=false
      - --certificatesResolvers.le.acme.dnschallenge=true
      - --certificatesResolvers.le.acme.dnschallenge.provider=cloudflare
      - --certificatesResolvers.le.acme.email=admin@example.com
      - --certificatesResolvers.le.acme.storage=/acme/acme.json
    ports:
      - "80:80"
      - "443:443"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
      - acme:/acme

  qalum-server:
    image: ghcr.io/developers-homelab/qalum-server:0.8
    labels:
      - traefik.enable=true
      # Note: Traefik v3 uses Go regexp; legacy v2 {name:...} syntax silently fails to match
      - 'traefik.http.routers.qalum.rule=Host(`control.example.com`) || HostRegexp(`^[a-z0-9-]+\.tunnel\.example\.com$`)'
      - traefik.http.routers.qalum.entryPoints=websecure
      - traefik.http.routers.qalum.tls=true
      - traefik.http.routers.qalum.tls.certResolver=le
      - traefik.http.routers.qalum.tls.domains[0].main=control.example.com
      - traefik.http.routers.qalum.tls.domains[1].main=tunnel.example.com
      - traefik.http.routers.qalum.tls.domains[1].sans=*.tunnel.example.com
      - traefik.http.services.qalum.loadbalancer.server.port=18080
```

---

## Template 2: Nginx

In Nginx, make sure HTTP/1.1 WebSocket upgrades are enabled on both **`/connect`** (control channel) and **`/v1/remote/connect`** (Remote standby channel), and turn off buffering in both directions:

```nginx title="/etc/nginx/conf.d/qalum.conf"
upstream qalum_backend {
    server 127.0.0.1:18080;
    keepalive 32;
}

map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 443 ssl;
    http2 on;
    server_name control.example.com *.tunnel.example.com;

    ssl_certificate     /etc/nginx/ssl/wildcard.crt;
    ssl_certificate_key /etc/nginx/ssl/wildcard.key;

    client_max_body_size 0;                                # Enforced centrally by qalum limits.maxRequestBody

    proxy_set_header Host $http_host;                      # 1. Preserve original Host
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;

    proxy_buffering off;                                   # 2. Disable buffering
    proxy_request_buffering off;

    proxy_read_timeout 180s;                               # 3. Timeout >= 120s
    proxy_send_timeout 180s;

    location / {
        proxy_pass http://qalum_backend;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
    }

    location /connect {
        proxy_pass http://qalum_backend;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
    }

    location /v1/remote/connect {
        proxy_pass http://qalum_backend;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
    }
}
```

---

## Template 3: Caddy

Caddy is the most concise option—just install the DNS plugin for your DNS provider to obtain the wildcard certificate:

```caddyfile title="Caddyfile"
control.example.com, *.tunnel.example.com {
    tls {
        dns cloudflare {env.CF_API_TOKEN}
    }

    reverse_proxy 127.0.0.1:18080 {
        flush_interval -1
        transport http {
            read_timeout 180s
            write_timeout 180s
        }
    }
}
```

## How to Verify Your Proxy Config After Launch

1. Open `https://control.example.com/`. It should redirect automatically to `/console/` with a valid HTTPS padlock.
2. Open a test tunnel and check the `qalum-server` logs: if you see neither `forwarded headers from a peer outside proxy.trustedProxies were ignored` nor `every address in the forwarded chain is in proxy.trustedProxies`, and **Connections** in the console displays your real public IP (rather than the proxy's private IP), everything is wired up cleanly!

> Tip: External clients can connect to your proxy over HTTP/2 or HTTP/3, but **keep the leg from the proxy to `qalum-server` on HTTP/1.1** for the most reliable WebSocket upgrades. If the proxy and `qalum-server` live on different hosts across an untrusted network, protect the hop between them with WireGuard or mTLS.

:::tip Next Step
With your public URLs live, connect your team's corporate single sign-on (SSO) and role-based permissions → **[Accounts, Permissions & Enterprise SSO (OIDC)](./users-and-sso)**.
:::
