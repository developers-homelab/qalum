# QALUM — Edge Proxy & Deployment Specification

**Version:** 0.1 (Draft)
**Status:** Working Draft — normative requirements are stable in intent; identifiers may be renumbered before v1.0.
**Scope:** Defines the boundary between the Edge Proxy and `qalum-server`, and the requirements a deployment must satisfy for QALUM to operate correctly.

---

## 1. Introduction

QALUM exposes local applications through persistent outbound tunnels. Public ingress — TLS termination, certificate lifecycle, and host routing — is delegated to an **Edge Proxy** that is deliberately outside the QALUM trust and implementation boundary.

### 1.0 Motivation

QALUM exists to address two deficiencies in SSH reverse-tunnel deployments used as an internal alternative to hosted tunnelling services:

**Accountability.** An `ssh -R` tunnel leaves little usable trace of who opened it, when, and for how long. Attributing a tunnel to a person, a device, and a time range after the fact typically means correlating SSH daemon logs with key fingerprints — if the logs still exist. For internal deployments subject to security review, this is disqualifying. Identity (§ Identity design) and audit (§13) are therefore not peripheral features; they are the reason this specification exists, and they are specified as normative requirements rather than left to implementations.

**Connection stability.** SSH reverse tunnels rely on transport-layer keepalive, which means a dropped path is detected only after a NAT table or intermediate device has already discarded the connection — often minutes later, and often silently. Recovery is manual. QALUM specifies application-layer liveness (§6.2), automatic reconnection with bounded backoff (`CLI-002`), and prefix continuity across reconnection (§5.2), so that a transient fault does not require human intervention and does not change the public URL that has already been shared.

Several requirements that would otherwise appear over-specified follow directly from these two goals — the credential-to-session attribution in AUD-001, the session continuity rule in AUD-003, and the grace period in HM-015 among them.

This document exists to make that delegation precise. Without it, implementations tend to absorb assumptions from whichever proxy was used during development, and those assumptions become undocumented hard dependencies.

### 1.1 Design Principles

| # | Principle |
|---|---|
| P-1 | QALUM MUST remain independent of any specific reverse proxy implementation. |
| P-2 | Anything expressible as "which proxy product is in front" is a deployment concern, not a protocol concern. |
| P-3 | Anything that affects identity, authorization, routing, or audit is a protocol concern, even if a proxy could also do it. |
| P-4 | The specification prefers explicit failure over silent misbehaviour. |

### 1.2 Scope

**In scope:** the Edge Proxy contract, forwarded metadata handling, host matching, control-channel requirements, error semantics, and configuration vocabulary.

**Out of scope:** the tunnel wire protocol, authentication token format, client CLI ergonomics, and app registry semantics. These are specified separately and referenced here only where the Edge Proxy boundary touches them.

---

## 2. Conventions and Terminology

### 2.1 Requirement Levels

The key words **MUST**, **MUST NOT**, **REQUIRED**, **SHALL**, **SHALL NOT**, **SHOULD**, **SHOULD NOT**, **RECOMMENDED**, **MAY**, and **OPTIONAL** are to be interpreted as described in BCP 14 [RFC 2119] [RFC 8174] when, and only when, they appear in all capitals.

Requirements are identified as `PREFIX-NNN` and are stable within a major version. A requirement that is removed is marked *Withdrawn* rather than reused.

### 2.2 Terminology

The project-wide glossary, with the zh-TW and ja renderings and the terms not to use, is [`GLOSSARY.md`](GLOSSARY.md).

| Term | Definition |
|---|---|
| **Edge Proxy** | Any reverse proxy, ingress controller, load balancer, or edge gateway terminating public traffic in front of `qalum-server`. |
| **`qalum-server`** | The QALUM control plane and data plane: identity, domain registry, app registry, tunnel registry, multiplexing, request routing. |
| **`qalum`** | The client CLI: authentication, connections, local forwarding. |
| **Connection** | A Client-local record naming a prefix request and a local upstream. The server is chosen each time it is opened. Purely local; removing one has no effect on Server state. |
| **Control Channel** | The persistent WebSocket connection from `qalum` to `qalum-server` at `/connect`. |
| **Control Host** | The hostname serving the Control Channel and management API (e.g. `control.example.com`). |
| **Tunnel Domain** | A Server-managed domain under which tunnel hostnames are allocated (e.g. `tunnel.example.com`). |
| **Tunnel Host** | A concrete public hostname bound to one tunnel (e.g. `a7f3.tunnel.example.com`). |
| **App** | A registered local target reachable through a tunnel. |
| **Deployment** | The complete operational assembly: Edge Proxy, `qalum-server`, configuration, and DNS. |
| **Trusted Hop** | A network peer whose forwarded metadata the Server is configured to accept. |

### 2.3 Conformance Classes

Requirements bind one of three parties. Every normative statement in this document MUST be attributable to exactly one class.

| Class | Prefix scope | Bound party |
|---|---|---|
| **Server** | `SRV`, `HM`, `WS`, `TP`, `HH`, `ERR`, `LIM`, `OBS`, `CFG`, `SEC` | `qalum-server` implementations |
| **Deployment** | `EP`, `PT`, `TLS`, `SC` | The operator assembling the deployment |
| **Client** | `CLI` | `qalum` CLI implementations |

A specification cannot impose obligations on third-party software. Requirements are therefore written as *"A conforming Deployment MUST employ an Edge Proxy that…"*, never as *"The Edge Proxy MUST…"*.

---

## 3. Architecture

### 3.1 Component Boundary

```text
                    Internet
                        │
                        │ HTTPS / WSS :443
                        ▼
        ┌───────────────────────────────┐
        │        Edge Proxy             │   Deployment-owned
        │                               │
        │  TLS termination              │
        │  Certificate management       │
        │  Host routing                 │
        │  WebSocket forwarding         │
        │  Forwarded metadata injection │
        └───────────────┬───────────────┘
                        │ HTTP/1.1 (internal)
                        ▼
        ┌───────────────────────────────┐
        │       qalum-server         │   QALUM-owned
        │                               │
        │  Identity                     │
        │  Domain Registry              │
        │  App Registry                 │
        │  Tunnel Registry              │
        │  Multiplexing                 │
        │  Request Routing              │
        └───────────────┬───────────────┘
                        │ Persistent WSS
                        ▼
                 qalum client
                        │
                        ▼
                  Local application
```

### 3.2 Responsibility Split

| Concern | Edge Proxy | `qalum-server` |
|---|:---:|:---:|
| Public TLS termination | ✅ | ⬜ (future) |
| ACME / certificate lifecycle | ✅ | ⬜ |
| Host → upstream routing | ✅ | — |
| Tunnel Host → tunnel resolution | — | ✅ |
| Client authentication | — | ✅ |
| Domain ownership authority | — | ✅ |
| App registry | — | ✅ |
| Stream multiplexing | — | ✅ |
| Client IP determination | injects | interprets |
| Audit logging of identity | — | ✅ |
| Coarse DDoS / L3-L4 rate limiting | ✅ | — |
| Per-identity rate limiting | — | ✅ |

**SRV-001** — `qalum-server` MUST NOT require, detect, or alter behaviour based on the identity of the Edge Proxy product in front of it.

**SRV-002** — `qalum-server` MUST operate correctly with no Edge Proxy present, over plain HTTP on its configured listener, for development and testing.

---

## 4. Edge Proxy Requirements

**EP-001** — A conforming Deployment MUST employ an Edge Proxy capable of all of the following:

| ID | Capability | Rationale |
|---|---|---|
| EP-001.a | HTTPS termination | Public traffic is TLS-only. |
| EP-001.b | WebSocket / WSS forwarding, including `Upgrade` and `Connection` handling | Control Channel and tunnelled WS traffic. |
| EP-001.c | Preserving the client-supplied `Host` header end to end | Host is the sole routing key (§5). |
| EP-001.d | Injecting client address metadata via `Forwarded`, `X-Forwarded-For`, or PROXY protocol | Identity, policy, and audit depend on it. |
| EP-001.e | Wildcard host routing where Tunnel Domains are used | `*.tunnel.example.com` fans in to one upstream. |
| EP-001.f | Disabling response buffering, or streaming responses incrementally | See EP-004. |
| EP-001.g | Idle timeouts configurable above the Control Channel keepalive interval | See EP-003. |

**EP-002 — Host preservation.** The Deployment MUST NOT rewrite the `Host` header to the internal upstream address. Where the Edge Proxy rewrites `Host` by default, the Deployment MUST either disable that behaviour or supply the original authority in `X-Forwarded-Host` and configure the Server to honour it (§7.4).

> Common defaults that violate this: nginx `proxy_set_header Host $proxy_host` (implicit when `Host` is not set), and several Kubernetes ingress controllers under host-rewrite annotations.

**EP-003 — Idle timeout floor.** The Deployment MUST configure Edge Proxy read/idle timeouts on the Control Channel path to exceed twice the Server's keepalive interval (§6.2). With the default 30 s interval, timeouts below 60 s are non-conforming; **≥ 120 s is RECOMMENDED**. Infinite timeouts are NOT RECOMMENDED, as they defer detection of half-open connections to TCP keepalive.

**EP-004 — Response buffering.** The Deployment MUST ensure the Edge Proxy does not buffer entire responses before forwarding. Buffering breaks Server-Sent Events, chunked streaming, long-poll, and progressive rendering through the tunnel.

> nginx: `proxy_buffering off;`. Envoy: avoid a buffer filter on this route. Cloudflare: streaming is preserved except where transformation features are enabled.

**EP-005 — Upgrade over HTTP/2 and HTTP/3.** Where the Edge Proxy connects to `qalum-server` over HTTP/2 or HTTP/3, the Deployment MUST ensure WebSocket bootstrapping uses extended CONNECT [RFC 8441] and that `qalum-server` supports it, **or** MUST configure the upstream connection as HTTP/1.1. The `Upgrade` mechanism does not exist in HTTP/2; a plain `Upgrade` header forwarded over an HTTP/2 upstream will fail.

**EP-006 — Header size.** The Deployment SHOULD configure Edge Proxy header limits no smaller than the Server's own limits (§10), so that rejection semantics are consistent and observable at one layer.

**EP-007 — Required routes.** The Deployment MUST route to `qalum-server` at minimum:

| Public pattern | Purpose |
|---|---|
| `<control-host>/connect` | Control Channel (WSS) |
| `<control-host>/*` | Management API and, if enabled, UI |
| `*.<tunnel-domain>` | Tunnel Host traffic |
| Each registered custom domain | App traffic on operator-owned domains |

Example:

```text
control.example.com   ──▶ qalum-server:8080
*.tunnel.example.com  ──▶ qalum-server:8080
*.apps.example.net    ──▶ qalum-server:8080
```

**EP-008** — The exact proxy product, its configuration language, and its certificate storage are deployment concerns. A Deployment MUST NOT be considered non-conforming solely on the basis of proxy choice.

---

## 5. Host Matching and Domain Model

**HM-001** — `qalum-server` MUST route public requests solely on the effective request authority. The effective authority is derived, in order:

1. `X-Forwarded-Host`, if present **and** the immediate peer is a Trusted Hop (§7);
2. otherwise the HTTP/1.1 `Host` header or the HTTP/2 `:authority` pseudo-header.

**HM-002** — Before matching, the Server MUST normalise the authority by:

1. removing any `:port` suffix;
2. removing a single trailing dot (`example.com.` → `example.com`);
3. lowercasing (ASCII case-insensitive);
4. converting U-labels to A-labels (punycode) per IDNA2008.

**HM-003** — Exact matches MUST take precedence over wildcard matches.

**HM-004** — A wildcard pattern MUST match exactly one label and MUST NOT match the bare domain. `*.tunnel.example.com` matches `a7f3.tunnel.example.com`; it MUST NOT match `tunnel.example.com` or `a.b.tunnel.example.com`.

**HM-005** — The Control Host MUST be reserved. The Server MUST refuse to allocate, and MUST NOT route, a Tunnel Host that collides with the Control Host or any configured management hostname.

**HM-006** — The Server SHOULD maintain a configurable reserved-label list for Tunnel Domains. **RECOMMENDED defaults:** `www`, `api`, `admin`, `control`, `mail`, `smtp`, `imap`, `ftp`, `ns`, `mx`, `autodiscover`, `_domainkey`, `_dmarc`, and any label beginning with `_` or `xn--`.

### 5.1 Prefix Allocation

Tunnel Hosts occupy a single flat label under the Tunnel Domain. The namespace is global to that domain and is not partitioned by identity, which keeps a single one-label wildcard certificate sufficient (HM-004) and leaves TLS-001's responsibility boundary intact.

**HM-009** — A prefix supplied by a Client is a **request**, not a claim. The Server determines the allocated prefix and MUST report it to the Client, which MUST surface it wherever the requested prefix is displayed.

**HM-010** — Prefixes are allocated in one of two modes:

| Mode | Origin | Lifetime | On conflict |
|---|---|---|---|
| **Ephemeral** | Allocated during tunnel establishment | Released when the tunnel closes | Subject to random fallback (HM-011) |
| **Claimed** | Registered explicitly in the App Registry | Persists until deleted | **Rejected** — never substituted |

**HM-011** — The Server MAY support random fallback, configurable and **disabled by default**. When enabled and a requested ephemeral prefix is unavailable, the Server MAY allocate `<requested>-<random>`, where `<random>` satisfies SEC-004. The Client controls whether it accepts a substitution; the Server MUST NOT substitute when the Client has declined. Substitution therefore requires both Server support and Client acceptance. Where the Client accepted a substitution and the Server refuses the prefix with random fallback disabled, the refusal MUST state that the Server does not substitute, so that the Client can tell its user that accepting a substitute has no effect on this Server; a refusal to a Client that declined does not carry the statement.

**HM-012** — Where a Client requests no prefix, the Server MUST allocate a prefix consisting solely of a random component satisfying SEC-004, with no semantic portion.

**HM-013** — A refusal to allocate MUST NOT distinguish between a prefix that is already in use, one that is reserved (HM-006), and one refused by policy. Distinguishing them turns allocation refusals into a prefix enumeration oracle. The statement that the Server does not substitute (HM-011) is not such a distinction: it describes a setting of the whole Server, it is the same for every prefix, and it is carried only by a refusal the Client has already received.

**HM-014** — Randomly allocated prefixes are always ephemeral. The Server MUST NOT convert an allocated random prefix into a claimed one; persistence requires explicit App Registry registration.

### 5.2 Prefix Grace Period

A tunnel's public URL is shared with other people. If a transient network fault causes the URL to change, the reconnection has failed from the user's perspective even though the tunnel recovered — the link the user already sent is now dead. Reconnection continuity is therefore a property of the prefix, not only of the Control Channel.

**HM-015** — When a Control Channel closes, the Server MUST retain its ephemeral prefixes for a configurable grace period, **default 60 seconds**, before releasing them.

**HM-016** — During the grace period the prefix MUST be reclaimable by the same credential and MUST NOT be allocatable to any other request, including one from the same principal.

Scoping reclaim to the credential rather than the principal matches the actual reconnection path — the same daemon reconnecting — and avoids widening the window without purpose.

**HM-017** — Requests arriving for a prefix within its grace period MUST receive `503` with `Retry-After` (ERR-001). The Server MUST NOT report `404`; the prefix exists and is expected to return, and reporting it as unknown would send the caller looking for a configuration error that does not exist.

**HM-018** — Claimed prefixes are unaffected by this section. They persist independently of any Control Channel.

> **Deferred: request queueing during reconnection.**
>
> HM-017 fails requests immediately with `503` for the whole grace period. An alternative would hold arriving requests briefly — a bounded queue of a few seconds — and release them if the Control Channel returns, failing only on queue timeout. Since typical reconnection completes well inside the grace period, this would turn a visible error into a slow response for most transient faults, which is closer to what "the tunnel stayed up" means to the person refreshing the page.
>
> Not specified for v0.1, deliberately. The cost is not the queue itself but its consequences: `503` stops being a simple statement about tunnel availability and becomes conditional on timing, and the queue needs its own bounds (depth, per-prefix and total memory, behaviour when full) or it becomes an amplification vector — an attacker holding requests open against a prefix whose client has gone away.
>
> Should this be revisited, the decision points are: queue depth and timeout, whether request bodies are buffered or the queue is limited to header-complete requests, and whether `ERR-001` gains a distinct status or reason code so that a queued-then-failed request is distinguishable in audit from one refused outright. AUD-001's `request_count` would also need to state whether queued-and-dropped requests are counted.
>
> Evidence that would justify revisiting: session records (§13.1) showing frequent reconnections well under 60 seconds, combined with user reports of visible errors during them. That correlation is exactly what the audit data is there to reveal, so the trigger is measurable rather than anecdotal.

**HM-007** — If no domain, tunnel, or app matches the effective authority, the Server MUST respond per ERR-001 and MUST NOT fall through to a default tunnel. Silent fall-through across tenants is a cross-tenant routing failure.

**HM-008** — Where a Tunnel Domain is marked `default: true`, that setting MUST affect only allocation of *new* Tunnel Hosts. It MUST NOT act as a catch-all for unmatched inbound requests.

---

## 6. Control Channel

### 6.1 Endpoint

**WS-001** — The Server MUST expose the Control Channel at `/connect` on the Control Host, upgrading to WebSocket.

```text
wss://<control-host>/connect   ──▶   http://qalum-server:<port>/connect
```

**WS-002** — The Server MUST authenticate the Control Channel during the upgrade handshake and MUST reject unauthenticated upgrades with HTTP `401` **before** completing the WebSocket handshake. It MUST NOT accept the upgrade and then close with a WebSocket status code, as that obscures the failure from HTTP-layer observability.

### 6.2 Liveness

**WS-003** — The Server MUST send WebSocket Ping frames on each idle Control Channel at a configurable interval, **default 30 seconds**.

**CLI-001** — The Client MUST respond to Ping with Pong within the configured timeout, **default 10 seconds**.

**WS-004** — The Server MUST close a Control Channel after **3** consecutive missed Pongs and MUST treat the associated tunnels as unavailable from that moment.

**WS-005** — The Server MUST enable TCP keepalive on Control Channel sockets to bound detection of silently dropped paths.

**CLI-002** — The Client MUST reconnect automatically using exponential backoff with jitter. **RECOMMENDED:** initial 1 s, factor 2, cap 60 s, full jitter.

**CLI-003** — The Client MUST NOT treat an authentication failure (`401`, `403`) as retryable with the same credentials. It MUST surface the error and stop, to avoid lockout and log flooding.

### 6.3 Origin Checking

**WS-006** — The Server MUST reject Control Channel upgrades whose `Origin` header is present and not in a configured allowlist. A Control Channel initiated from a browser context is not a supported flow; permitting it enables cross-site WebSocket hijacking against cookie-authenticated sessions.

**WS-007** — Requests carrying no `Origin` header (the normal case for a CLI) MUST be permitted, subject to WS-002.

---

## 7. Forwarded Metadata and Trusted Proxies

### 7.1 Trust Model

**TP-001** — The Server MUST NOT trust `Forwarded`, `X-Forwarded-For`, `X-Forwarded-Proto`, `X-Forwarded-Host`, `X-Real-IP`, or equivalent headers from arbitrary peers.

**TP-002** — The Server MUST support configuration of trusted proxy networks as a list of CIDR ranges.

**TP-003** — The default trusted-proxy list MUST be **empty**. A secure default is worth an explicit configuration step.

**TP-004** — When the immediate peer is not a Trusted Hop, the Server MUST ignore all forwarded metadata, MUST use the observed transport peer address as the client IP, and MUST strip those headers before forwarding the request into a tunnel.

### 7.2 Parsing

**TP-005** — Where both `Forwarded` [RFC 7239] and `X-Forwarded-*` are present, the Server MUST prefer `Forwarded` and MUST ignore the legacy headers for that request. Mixing the two produces inconsistent results across proxies.

**TP-006** — The Server MUST resolve the client IP by walking the forwarded chain **right to left**, discarding entries that are Trusted Hops, and selecting the first non-trusted entry. The leftmost value MUST NOT be taken unconditionally; it is fully attacker-controlled.

**TP-007** — The Server SHOULD support an alternative `trustedHopCount` strategy, selecting the *n*-th entry from the right, for deployments behind a fixed-depth chain whose addresses are not enumerable.

**TP-008** — If the chain yields no non-trusted entry, the Server MUST use the address of the last non-trusted hop it observed, or the transport peer address if none exists. It MUST NOT synthesise an address.

**TP-009** — The Server MUST tolerate malformed chain entries by discarding the individual entry, and MUST NOT reject the request on that basis alone.

**TP-010** — The Server MUST support IPv6 addresses in forwarded chains, including bracketed port forms (`[2001:db8::1]:443`).

### 7.3 PROXY Protocol

**TP-011** — **採用（2026-09-06 決定：要做）。** The Server SHOULD support PROXY protocol v1 and v2 for deployments behind L4 load balancers or TCP-mode proxies that cannot inject headers.

**TP-012** — PROXY protocol MUST be enabled per listener, never inferred. A listener with PROXY protocol enabled MUST reject connections lacking a valid header; a listener without it MUST NOT attempt to parse one. Auto-detection is a spoofing vector.

**TP-013** — Where PROXY protocol supplies a peer address, that address MUST be used as the transport peer for Trusted Hop evaluation, and forwarded headers MUST then be evaluated against it.

### 7.4 Derived Values

**TP-014** — Only metadata originating from a Trusted Hop MAY influence: client IP, original scheme, original host, audit log entries, rate-limit keys, and security policy decisions.

**TP-015** — The Server MUST determine the original scheme from `Forwarded: proto=` or `X-Forwarded-Proto`, defaulting to the scheme of its own listener when untrusted or absent.

**TP-016** — The Server MUST NOT issue redirects that downgrade `https` to `http`. Scheme misdetection behind a terminating proxy is the usual cause of redirect loops.

---

## 8. Header Hygiene

**HH-001** — Before forwarding a public request into a tunnel, the Server MUST strip all inbound headers reserved for QALUM's own signalling. Reserved headers MUST share a single documented prefix. **RECOMMENDED:** `X-Qalum-*`.

**HH-002** — The Server MUST NOT allow a tunnelled application's response to set or alter QALUM-reserved headers observed by the Server itself. A tunnelled app is untrusted.

**HH-003** — The Server MUST forward the normalised effective authority to the tunnelled application as `Host`, and MUST append its own hop to the forwarded chain rather than replacing it.

**HH-004** — The Server MUST remove hop-by-hop headers per [RFC 9110 §7.6.1] (`Connection`, `Keep-Alive`, `TE`, `Trailer`, `Transfer-Encoding`, `Upgrade`, `Proxy-Authenticate`, `Proxy-Authorization`) plus any header named in `Connection`, except where performing a WebSocket upgrade.

**HH-005** — The Server MUST NOT forward its own authentication credentials, session cookies, or management tokens into a tunnel.

---

## 9. TLS and Certificates

**TLS-001** — Public TLS termination is a Deployment responsibility. `qalum-server` MUST NOT require ownership of public TCP port `443`.

**TLS-002** — Direct TLS termination by `qalum-server` is NOT REQUIRED for v0.1. The architecture MUST NOT preclude it in a future version; specifically, no requirement in this document may assume that a proxy hop always exists.

**TLS-003** — Where Tunnel Domains are used, the Deployment MUST provision a wildcard certificate. ACME **HTTP-01 cannot issue wildcard certificates**; the Deployment MUST use **DNS-01**, or provision certificates out of band.

**TLS-004** — Where per-tunnel hostnames are issued from a shared wildcard certificate, the Deployment SHOULD be aware that such hostnames are not individually visible in Certificate Transparency logs. Where per-host CT visibility is required, individual certificates MUST be issued instead.

**TLS-005** — For custom domains owned by users rather than the operator, the Deployment SHOULD delegate validation via a `_acme-challenge` CNAME to an operator-controlled zone, so that certificate issuance does not require the user to surrender zone control.

**TLS-006** — The Server MUST verify domain ownership before binding a custom domain to an app, independently of certificate issuance. Certificate possession is not authorization within QALUM.

**TLS-007** — The Edge Proxy ↔ `qalum-server` hop MAY be plaintext where it does not traverse an untrusted network. Where it does, the Deployment MUST secure it (mTLS, WireGuard, or an equivalent), and this hop's peer MUST still be evaluated as a Trusted Hop under §7.

---

## 10. Limits, Timeouts, and Backpressure

**LIM-001** — The Server MUST enforce configurable limits on: request header total size, request body size, response body size, concurrent streams per tunnel, and total tunnels per identity.

**LIM-002** — The Server MUST support streaming request and response bodies without full buffering, and MUST NOT require `Content-Length` to be known in advance.

**LIM-003** — The Server MUST apply backpressure to a tunnel whose client is not consuming data, and MUST NOT allow one slow tunnel to exhaust shared memory. On sustained backpressure the Server MUST fail the individual stream, not the Control Channel.

**LIM-004** — The Server MUST enforce a configurable per-request timeout for the tunnelled application to send response headers. **RECOMMENDED default: 30 s.** This timeout MUST be shorter than the Edge Proxy's own upstream timeout, so that QALUM's error semantics (§11) reach the client instead of a generic proxy error page.

### 10.1 Recommended Defaults

| Parameter | Default | Notes |
|---|---|---|
| Keepalive ping interval | 30 s | WS-003 |
| Pong timeout | 10 s | CLI-001 |
| Missed pongs before close | 3 | WS-004 |
| Response header timeout | 30 s | LIM-004 |
| Max request body | 32 MiB | Configurable; `0` = unlimited |
| Max header bytes | 64 KiB | Align with EP-006 |
| Max concurrent streams per tunnel | 128 | |
| Edge Proxy idle timeout | ≥ 120 s | EP-003 |

---

## 11. Error Semantics

Failure modes visible to end users are protocol concerns, not deployment concerns. Consistent status codes are required so that operators can distinguish tunnel faults from application faults.

**ERR-001** — The Server MUST map failures as follows:

| Condition | Status | Body | Headers |
|---|---|---|---|
| Authority matches no domain, tunnel, or app | `404` | Error document | — |
| Tunnel registered, no Client currently connected | `503` | Error document | `Retry-After` |
| Client connected, target app refused the connection (not running) | `503` | `qalum: the local service is not running; this address works again once it is back` | `Retry-After` |
| Client connected, target app unreachable or failed otherwise | `502` | Error document | — |
| Response headers not received before timeout (LIM-004) | `504` | Error document | — |
| Request body exceeds limit (LIM-001) | `413` | Error document | — |
| Header block exceeds limit (LIM-001) | `431` | Error document | — |
| Per-identity rate limit exceeded | `429` | Error document | `Retry-After` |
| Concurrent streams per tunnel exceeded (LIM-001) | `429` | Error document | `Retry-After` |
| Tunnel suspended by policy or quota | `403` | Error document | — |
| Server shutting down, draining | `503` | Error document | `Retry-After`, `Connection: close` |

**ERR-002** — The Server MUST distinguish `503` (no tunnel) from `502` (tunnel present, upstream failed). Collapsing these makes the difference between "developer's laptop is closed" and "developer's app crashed" undiagnosable from outside. One exception: a tunnel whose app refuses the connection -- nothing listens there; it is not running yet -- answers `503` with a body that says the local service is not running, as an automatic port's paused upstream does. A blank `502` read as the tunnel being broken. The body tells it apart from "no tunnel", and names no address of the developer's machine (ERR-004); the Client's log names it.

**ERR-003** — Error responses MUST include a correlation identifier (§12) in both the response body and an `X-Qalum-Request-Id` response header.

**ERR-004** — Error documents MUST NOT disclose: internal listener addresses, tunnel client IP addresses, identity identifiers of other tenants, or software version details, unless explicitly enabled in configuration for debugging.

**ERR-005** — The Server MUST content-negotiate error documents: `application/json` when the request `Accept` header prefers JSON, `text/html` otherwise. The JSON form MUST include at minimum `error`, `code`, and `request_id` fields.

**ERR-006** — For failures occurring after response headers have been sent, the Server MUST terminate the stream abnormally rather than appending an error document to a partially delivered body.

---

## 12. Health and Observability

**OBS-001** — The Server MUST expose `/healthz` (liveness) and `/readyz` (readiness). `/readyz` MUST report not-ready during startup before the listener accepts public traffic, and during graceful shutdown.

**OBS-002** — The Server SHOULD expose Prometheus-compatible metrics at `/metrics`.

**OBS-003** — Health and metrics endpoints MUST be served on a **separate listener** from public traffic, and the Deployment MUST NOT route public traffic to that listener. Serving them on the public listener makes them reachable through any registered domain.

**OBS-004** — The Server MUST assign a correlation identifier to every public request. If a trusted `traceparent` [W3C Trace Context] is present, the Server MUST propagate it; otherwise the Server MUST generate one.

**OBS-005** — The Server MUST record, per public request: correlation ID, effective authority, resolved tunnel or app, resolved client IP with its trust determination, response status, and duration.

**OBS-006** — The Server MUST NOT log credentials, `Authorization` header values, cookie values, or request bodies at default log levels.

**OBS-007** — The Server MUST log Control Channel lifecycle events — connect, authenticate, disconnect with reason, reconnect — as these are the primary diagnostic surface for tunnel availability.

**OBS-008** — The Server MUST serve Go runtime profiles (`/debug/pprof/`) on a **debug listener** (`server.debugListen`) separate from both the public listener and the admin listener, bound to loopback by default (`127.0.0.1:8082`) so a profile can be taken where a problem is happening without a restart; an empty value turns it off. The Server MUST NOT serve `/debug/pprof/cmdline`: a command line can carry a password. A debug listener that cannot bind MUST NOT stop the Server: it logs a warning and runs without it. The Deployment MUST NOT route public traffic to the debug listener (as OBS-003).

---

## 13. Audit

Operational logging (§12) answers *"is the system healthy"*. Audit answers *"who did what, when, and for how long"*, and is consumed by people who were not present at the time and may be reviewing months later. The two have different retention, different integrity requirements, and different consumers, so they are specified separately and MUST NOT be the same store.

A log line is not an audit record. Logs rotate, are sampled under load, and are shaped for grep rather than query. "How long was this tunnel open" must be answerable by query, not by reconstructing a session from two log lines that may no longer both exist.

### 13.1 Session Records

**AUD-001** — The Server MUST persist a durable record for every tunnel session, containing at minimum:

| Field | Notes |
|---|---|
| `session_id` | Stable, unique |
| `principal_id` | Who |
| `credential_id` | Which device — the first question after a suspected compromise |
| `requested_prefix` | What the user asked for |
| `allocated_prefix` | What they got (HM-009) |
| `started_at`, `ended_at` | Wall-clock, UTC |
| `end_reason` | `client_closed`, `revoked`, `server_shutdown`, `timeout`, `error` |
| `client_address` | Resolved per §7, with its trust determination |
| `bytes_in`, `bytes_out`, `request_count` | Usage |

**AUD-002** — A session record MUST be written when the session opens, not only when it closes. A session that never closes cleanly — crash, power loss — must still appear in the audit trail.

**AUD-003** — Reconnection within the grace period (HM-015) MUST be recorded as a continuation of the existing session, not as a new one. Treating each reconnect as a separate session would make "how long was this open" unanswerable for exactly the unstable connections the audit is meant to characterise.

**AUD-004** — Session records MUST survive server restart.

### 13.2 Event Records

**AUD-005** — The Server MUST record, with principal and credential attribution: authentication success and failure, credential issuance and revocation, prefix claim and release, domain verification, principal creation, modification, suspension and deletion, and every administrative action.

**AUD-006** — Authentication *failures* MUST be recorded with the same care as successes. A failure series is the primary signal of credential stuffing, and is absent from most systems that log only successes.

### 13.3 Request-Level Records

**AUD-007** — Per-request audit recording MUST be configurable and **disabled by default**.

A tunnel exposes a colleague's development machine. Request paths routinely carry identifiers, tokens in query strings, and internal structure. Recording them by default would create a data-protection liability out of a diagnostic feature.

**AUD-008** — Where enabled, the Server MUST support path truncation or omission, and MUST NOT record query strings unless explicitly configured to.

**AUD-009** — Request-level records MUST have independently configurable retention, since their volume is orders of magnitude above session records.

### 13.4 Integrity

**AUD-010** — The audit store MUST be append-only through every interface the Server exposes. No administrative API may delete or modify an audit record.

**AUD-011** — Audit records SHOULD be tamper-evident, each record carrying a hash over its own content and its predecessor's hash, so that removal or alteration of an intermediate record is detectable.

**AUD-012** — Deletion of a principal (ID-051) MUST NOT delete its audit records. Audit attribution MUST remain resolvable after the principal no longer exists; the records retain the principal identifier and a snapshot of its display name at the time.

An audit trail that a user can erase by deleting their own account is not an audit trail.

**AUD-013** — Retention MUST be configurable, with expiry enforced by an explicit retention policy rather than by ad-hoc deletion. **RECOMMENDED default: 365 days** for session and event records.

### 13.5 Access

**AUD-014** — The Server MUST support export of audit records in a machine-readable line-oriented format (JSON Lines), filterable by time range, principal, and event type.

**AUD-015** — Audit access MUST itself be audited. Reading the record of who used what is an administrative action.

**AUD-016** — Audit records MUST NOT contain credential secrets, password material, bootstrap tokens, or identity-provider token contents beyond the claims used for a specific decision.

---

## 14. Scaling and Tunnel Affinity

This section resolves an ambiguity that would otherwise make "put a load balancer in front" appear supported when it is not.

A Control Channel is a stateful connection terminating on exactly one `qalum-server` instance. Public traffic for that tunnel must reach *that* instance. Distributing public traffic across instances without affinity yields intermittent `503`s that correlate with nothing observable.

**SC-001** — For v0.1, `qalum-server` MUST be deployed as a **single instance** per Tunnel Domain. A Deployment running multiple instances without a coordinating mechanism is non-conforming.

**SC-002** — Multiple instances MAY be deployed for availability in active/passive configuration, where exactly one instance receives traffic at a time and Clients reconnect on failover.

**SC-003** — The Deployment MUST NOT rely on Edge Proxy session affinity (sticky cookies, source-IP hashing) to satisfy SC-001. Public tunnel traffic originates from arbitrary third parties with no shared session state with the Client.

**SC-004** — A future version MAY define horizontal scaling. Any such mechanism MUST specify at minimum: a shared or replicated tunnel registry, inter-instance request forwarding to the instance owning the Control Channel, and behaviour during registry partition. Implementations MUST NOT ship a partial version of this under v0.1.

**SC-005** — On graceful shutdown, the Server MUST report not-ready via `/readyz`, stop accepting new Control Channels, allow in-flight requests a configurable drain period, then close Control Channels with a close code indicating restart so Clients reconnect promptly.

---

## 15. Configuration

**CFG-001** — Configuration keys MUST use vendor-neutral terminology. Naming the reference proxy in the core schema reintroduces the coupling this specification removes.

**Preferred:**

```yaml
server:
  listen: ":8080"
  adminListen: "127.0.0.1:8081"     # health, metrics — OBS-003
  debugListen: "127.0.0.1:8082"     # pprof — OBS-008

proxy:
  forwardedHeaders: true
  trustedProxies:
    - "10.0.0.0/8"
    - "172.18.0.0/16"
  # Alternative to trustedProxies; mutually exclusive — TP-007
  # trustedHopCount: 1
  proxyProtocol: false                # TP-012, per-listener, explicit

control:
  host: control.example.com
  keepaliveInterval: 30s              # WS-003
  pongTimeout: 10s                    # CLI-001
  allowedOrigins: []                  # WS-006

limits:
  maxRequestBody: 32MiB
  maxHeaderBytes: 64KiB
  responseHeaderTimeout: 30s
  maxStreamsPerTunnel: 128

domains:
  - id: default
    host: tunnel.example.com
    default: true                     # allocation only — HM-008
    reservedLabels: [www, api, admin]

  - id: development
    host: dev.example.com
```

**Avoid:**

```yaml
traefik:
  enabled: true
```

**CFG-002** — Proxy-specific keys MUST NOT appear in the core schema. They MAY appear only under an explicitly optional integration namespace, and the Server MUST start and operate correctly with that namespace absent.

**CFG-003** — The Server MUST validate configuration at startup and MUST fail fast with a specific, actionable message rather than starting in a degraded state. In particular it MUST reject: overlapping domain definitions, a Tunnel Domain colliding with the Control Host (HM-005), `forwardedHeaders: true` with an empty `trustedProxies` (TP-003), and `trustedProxies` combined with `trustedHopCount`.

**CFG-004** — The Server SHOULD warn at startup when `trustedProxies` includes broad public ranges such as `0.0.0.0/0`, as this defeats §7 entirely.

### 15.1 Sources and Precedence

The schema above defines *what* is configurable. This subsection defines *where
a value may come from*, so that the same key is reachable from a file, from the
environment, and from the command line without a second vocabulary.

**CFG-005** — The Server MUST accept configuration from three sources and MUST
merge them **per key** in this order, highest precedence first: **command line >
environment > configuration file**. Built-in defaults sit below all three.
Precedence is per key and not per source: a value set in a lower source is
retained unless a higher source names that same key. Merging a whole section
would make an override of one key silently discard its siblings.

**CFG-006** — The three sources MUST address one key namespace. Environment and
command-line names MUST be derived mechanically from the file key path. An
implementation MUST NOT maintain a hand-written table of alternative names: a
table drifts from the schema, and the drift shows up as a key that is settable
from one source but not another — which the operator can only discover by trying
it.

**CFG-007** — Environment names are the key path with `__` (two underscores)
between path segments, prefixed `QALUM__` — the prefix uses the separator
too, so that the namespace is disjoint from the rest of `QALUM_*` by its
prefix alone. Each segment is the file key upper-cased, with `_` inserted where
a lower-case letter is followed by an upper-case one. Array elements take their
decimal index as a path segment.

Two underscores separate segments so that a segment may itself contain a single
one (`ADMIN_LISTEN`) without ambiguity. The prefix takes the same separator for
a second reason: names here are upper-cased throughout, so nothing else marks
where the prefix ends. A single-underscore prefix would leave
`QALUM_SERVER_CONFIG` — which selects the file, not a key — indistinguishable
in form from a key path, and the only way to tell them apart would be to test
for a separator elsewhere in the name. That test passes over the single
underscore spelling of a real key, leaving it to match nothing and be ignored in
silence, which is the outcome CFG-012 exists to rule out.

| Key path | Environment name |
|---|---|
| `server.listen` | `QALUM__SERVER__LISTEN` |
| `server.adminListen` | `QALUM__SERVER__ADMIN_LISTEN` |
| `limits.maxRequestBody` | `QALUM__LIMITS__MAX_REQUEST_BODY` |
| `proxy.trustedProxies` | `QALUM__PROXY__TRUSTED_PROXIES` |
| `domains[0].host` | `QALUM__DOMAINS__0__HOST` |
| `identity.providers[0].redirectURL` | `QALUM__IDENTITY__PROVIDERS__0__REDIRECT_URL` |
| `identity.providers[0].clientSecret` | `QALUM__IDENTITY__PROVIDERS__0__CLIENT_SECRET` |

**CFG-008** — Command-line names are the dotted key path written as
`--<path>=<value>`, with array indices as path segments. The `=` is required.
The dot is what separates a configuration override from an operational flag, so
the two namespaces cannot collide and no operational flag needs reserving.

```
qalum-server --server.listen=0.0.0.0:18080 --domains.0.host=tunnel.example.com
```

**CFG-009** — One value grammar MUST apply to all three sources, so that moving
a value between them does not change how it is written:

| Type | Accepted | Note |
|---|---|---|
| duration | `30s`, `5m`, `1h30m` | as in the file |
| size | `33554432`, `32MiB`, `64KiB`, `1GiB` | IEC suffixes; plain digits are bytes |
| boolean | `true`, `false` | |
| list | `a,b,c` | comma-separated |
| string | verbatim | |

A list override MUST replace the entire list rather than append to it. Merging
element-wise would require a stable identity for elements that a list of CIDRs
or scopes does not have.

**CFG-010** — An array index at or beyond the array's current length appends
elements up to that index. The result is subject to CFG-003 like any other
configuration, so an appended element that is only partially specified fails at
startup rather than starting half-formed.

**CFG-011** — Map-valued keys (`identity.allowedClaims`,
`identity.providers[].labels`, the CFG-002 integration namespace) are
file-only. A map key is arbitrary operator-chosen text, and the CFG-007
transformation is not reversible for it — nor is case preserved for environment
names on every platform the Server may run on. An override naming a path that
resolves into a map MUST be rejected under CFG-012 rather than guessed at.

**CFG-012** — An override that names a key the schema does not define MUST be
rejected at startup, naming the offending key. This is a deliberate departure
from configuration systems that ignore unrecognised keys. Ignoring them
produces exactly the failure this section exists to prevent: a typo yields a
Server that starts, reports success, and silently disregards what the operator
asked for. Only names in the Server's own namespace are considered — an
unrelated variable in the environment is not an override and MUST NOT be
treated as one.

A name outside the namespace that nonetheless spells a key path once
underscores are disregarded — `QALUM_SERVER_LISTEN` for
`QALUM__SERVER__LISTEN` — SHOULD be reported at startup as having been
ignored, naming the variable that would have worked. It is a warning rather
than a failure: the name is outside the namespace the Server declares, and
refusing to start over a variable that is not the Server's is overreach.

**CFG-013** — CFG-003 validation and CFG-004 warnings MUST run against the
merged result, never against the file alone. An override can create precisely
the states CFG-003 rejects — setting `forwardedHeaders` from the environment
while `trustedProxies` is absent from the file, for one.

**CFG-014** — The Server MUST log at startup which keys an override changed and
which source supplied each, and MUST NOT log the values. Secret-bearing keys
are the ones an operator has most reason to move out of the file, so a
provenance log that prints values defeats the move. The environment path
additionally carries a caveat worth stating wherever a secret can travel that
way: environment variables are visible in process listings on most systems,
which suits ephemeral infrastructure rather than shared hosts.

---

## 16. Security Considerations

**SEC-001 — Forwarded header spoofing.** The primary risk. Mitigated by TP-001 through TP-013. An empty default trust list (TP-003) means a misconfigured deployment fails toward using the true peer address rather than an attacker-supplied one.

**SEC-002 — Cross-site WebSocket hijacking.** Mitigated by WS-006. Note that CORS does not apply to WebSocket upgrades; `Origin` checking is the only browser-supplied signal.

**SEC-003 — Cookie scope across a shared Tunnel Domain.** Sibling tunnels under `*.tunnel.example.com` share a registrable domain. A tunnelled app can set a cookie with `Domain=tunnel.example.com` readable by every other tunnel. The Deployment SHOULD submit the Tunnel Domain to the **Public Suffix List** to establish a boundary, and the Server SHOULD strip `Domain=` attributes that widen scope beyond the individual Tunnel Host until that listing takes effect.

**SEC-004 — Tunnel Host unguessability.** The random component of a Tunnel Host MUST carry at least **40 bits of entropy** (8 characters of Crockford base32). This entropy exists to prevent collisions and to raise the cost of casual enumeration; it **MUST NOT** be treated as access control. Any upstream requiring protection MUST have authentication of its own (SEC-006). The Server MUST rate-limit requests for unknown prefixes, since at 40 bits the enumeration cost is set by that limit rather than by the entropy alone.

**SEC-005 — Server-side request forgery.** The Server routes to whatever local address the Client forwards to; the Client, not the Server, chooses the target. The Client MUST NOT refuse any address, and MUST state plainly when the upstream is not loopback, with a distinct warning for link-local addresses (`169.254.0.0/16`, `fe80::/10`) because they cover the cloud metadata endpoint (`169.254.169.254`). See `CD-024`…`CD-027` in the CLI design.

**SEC-006 — Unauthenticated exposure.** A tunnel makes a local application publicly reachable. The Server SHOULD support optional tunnel-level authentication and SHOULD make the exposure explicit in Client output. Users routinely forget that a development app has no authentication of its own.

**SEC-007 — Rate limiting split.** Volumetric and L3/L4 mitigation belongs at the Edge Proxy; per-identity and per-tunnel limits belong in the Server, since only the Server knows identity. Neither layer is sufficient alone.

**SEC-008 — Certificate authority scope.** Where the Deployment holds a wildcard certificate for the Tunnel Domain, compromise of the Edge Proxy exposes all tunnels under it. The Deployment SHOULD isolate certificate storage and SHOULD restrict ACME account key access accordingly.

**SEC-009 — Cloudflare IP ranges are not static.** Deployments trusting Cloudflare edge addresses MUST refresh those ranges from the published source rather than pinning a snapshot, or MUST use Cloudflare Tunnel / mTLS origin pull instead of address-based trust.

---

## 17. Reference Deployments

**EP-009** — The repository SHOULD provide deployment examples for at least:

```text
deployments/
├── docker/
├── traefik/
├── nginx/
└── caddy/
```

v0.1 MAY ship only one or two.

**EP-010** — Documentation MUST describe Traefik as a **reference deployment**, never as a dependency. Traefik is a reasonable primary example because it handles ACME, wildcard TLS via DNS-01, WebSocket forwarding, and Docker discovery well — but that is a convenience, not a requirement.

**EP-011** — Every reference deployment MUST demonstrate: `Host` preservation (EP-002), an idle timeout satisfying EP-003, response buffering disabled (EP-004), a `trustedProxies` value matching that example's actual network (TP-002), and the admin listener excluded from public routing (OBS-003).

**EP-012** — Reference deployments MUST NOT be copied into production without adjusting `trustedProxies`. Each example MUST carry an inline comment stating this.

---

## 18. Compatibility Matrix

Informative. Verify against current versions; capabilities change.

| Capability | Traefik | nginx | Caddy | HAProxy | Envoy | Cloudflare | K8s Ingress / Gateway API |
|---|:--:|:--:|:--:|:--:|:--:|:--:|:--:|
| WebSocket forwarding | ✅ | ✅ ¹ | ✅ | ✅ | ✅ | ✅ | ✅ ¹ |
| Wildcard TLS via ACME DNS-01 | ✅ | ➖ ² | ✅ | ➖ ² | ➖ ² | ✅ | ➖ ² |
| Host preservation by default | ✅ | ⚠️ ³ | ✅ | ✅ | ✅ | ✅ | ⚠️ ³ |
| Response buffering off | ✅ | ⚠️ ⁴ | ✅ | ✅ | ✅ | ✅ | ⚠️ ⁴ |
| Configurable idle timeout | ✅ | ✅ | ✅ | ✅ | ✅ | ⚠️ ⁵ | ✅ |
| `X-Forwarded-For` injection | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ ⁶ | ✅ |
| PROXY protocol | ✅ | ✅ | ✅ | ✅ | ✅ | ➖ | ⚠️ |
| RFC 8441 extended CONNECT | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ⚠️ |

1. Requires explicit `Upgrade`/`Connection` header configuration or an annotation.
2. Requires an external ACME client (certbot, lego, cert-manager).
3. Default rewrites `Host` to the upstream address, or does so under common annotations — see EP-002.
4. Buffering enabled by default — see EP-004.
5. Fixed edge timeouts on some plans; verify against the Control Channel keepalive interval.
6. Cloudflare supplies `CF-Connecting-IP`; also present in `X-Forwarded-For`. See SEC-009.

Legend: ✅ supported · ⚠️ supported but requires explicit configuration, non-conforming by default · ➖ not provided by this component

---

## 19. Conformance Checklist

A Deployment claiming conformance to QALUM v0.1 SHOULD verify each item.

### 19.1 Routing

- [ ] `curl -H 'Host: <tunnel-host>' http://<server>:8080/` routes to the correct tunnel.
- [ ] A request with an unknown `Host` returns `404`, not a default tunnel (HM-007).
- [ ] `EXAMPLE.Tunnel.Example.COM.` resolves identically to its normalised form (HM-002).
- [ ] `a.b.tunnel.example.com` does **not** match `*.tunnel.example.com` (HM-004).
- [ ] The Control Host cannot be allocated as a Tunnel Host (HM-005).

### 19.2 Prefix Allocation

- [ ] A requested prefix that is free is allocated unchanged and reported to the Client (HM-009).
- [ ] With random fallback disabled, a taken prefix is refused — never substituted (HM-011).
- [ ] With random fallback enabled but declined by the Client, a taken prefix is refused (HM-011).
- [ ] With random fallback enabled and accepted, the allocation is `<requested>-<random>` and the random component carries ≥ 40 bits (HM-011, SEC-004).
- [ ] With random fallback disabled and a substitution accepted, the refusal states that the Server does not substitute; a Client that declined is not told, and the statement is the same for a taken and a reserved prefix (HM-011, HM-013).
- [ ] A request carrying no prefix receives a purely random prefix with no semantic portion (HM-012).
- [ ] Refusals are indistinguishable across taken, reserved, and policy-refused prefixes (HM-013).
- [ ] `app create` against a taken prefix fails and is never substituted (HM-010).
- [ ] Requests for unknown prefixes are rate-limited (SEC-004).

### 19.3 Grace Period

- [ ] Killing the Client holds its ephemeral prefix for the configured grace period (HM-015).
- [ ] Reconnecting with the same credential inside the grace period recovers the **same** prefix (HM-016).
- [ ] A different credential cannot take the prefix during the grace period, including one belonging to the same principal (HM-016).
- [ ] Requests during the grace period return `503` with `Retry-After`, **not** `404` (HM-017).
- [ ] After the grace period expires the prefix becomes allocatable again (HM-015).
- [ ] A claimed prefix is unaffected by Control Channel closure (HM-018).

### 19.4 Audit

- [ ] A session row exists while the tunnel is open, before it closes (AUD-002).
- [ ] Killing the server mid-session leaves a row that is reconciled to `error` on restart (AUD-002).
- [ ] Reconnection inside the grace period updates the existing session rather than inserting a new one (AUD-003).
- [ ] Session duration is answerable by query, without reading logs (AUD-001).
- [ ] Every session identifies the credential, not only the principal (AUD-001).
- [ ] Failed authentication attempts appear in the audit record (AUD-006).
- [ ] Request-level recording is off by default (AUD-007).
- [ ] No exposed API can delete or modify an audit record (AUD-010).
- [ ] Deleting a principal leaves its audit records intact and attributable (AUD-012).
- [ ] The hash chain verifies, and altering one record makes verification fail (AUD-011).
- [ ] Export produces JSON Lines filterable by time range, principal, and event type (AUD-014).
- [ ] Reading audit records generates an audit record (AUD-015).
- [ ] No credential secret, password, bootstrap token, or raw ID token appears in the audit store (AUD-016).

### 19.5 Control Channel

- [ ] An unauthenticated upgrade to `/connect` returns HTTP `401` before the handshake completes (WS-002).
- [ ] The Control Channel survives ≥ 10 minutes fully idle through the Edge Proxy (EP-003).
- [ ] Killing the Client is detected within 3 keepalive intervals (WS-004).
- [ ] An upgrade carrying a foreign `Origin` is rejected (WS-006).

### 19.6 Forwarded Metadata

- [ ] A direct request with a forged `X-Forwarded-For` from an untrusted peer does not alter the logged client IP (TP-004).
- [ ] With a two-hop trusted chain, the logged client IP is the real originating address (TP-006).
- [ ] Starting with `forwardedHeaders: true` and empty `trustedProxies` fails at startup (CFG-003).
- [ ] `forwardedHeaders` set from the environment with no `trustedProxies` in the file fails at startup (CFG-013).
- [ ] An IPv6 client address appears correctly in logs (TP-010).

### 19.7 Streaming

- [ ] An SSE endpoint through a tunnel delivers events incrementally, not in one batch (EP-004).
- [x] A tunnelled WebSocket carries bidirectional traffic (EP-001.b). 驗證於 2026-09-08：握手回 `101`、`Sec-WebSocket-Accept` 正確、訊息雙向來回。見 `server/routing/upgrade_test.go` TestAnUpgradeCarriesBytesBothWays 與 `cli/client/upgrade_test.go`。
- [ ] A large upload streams without the Server buffering it entirely (LIM-002).
- [ ] A response with no `Content-Length` transfers correctly (LIM-002).

### 19.8 Error Semantics

- [ ] Client disconnected → `503` with `Retry-After` (ERR-001).
- [ ] Client connected, local app stopped → `503` saying the local service is not running (ERR-002).
- [ ] Local app never sends headers → `504` after `responseHeaderTimeout` (LIM-004), **not** an Edge Proxy error page.
- [ ] Error responses carry `X-Qalum-Request-Id` (ERR-003).
- [ ] `Accept: application/json` yields a JSON error document (ERR-005).

### 19.9 Isolation

- [ ] `/metrics` and `/healthz` are unreachable via any public domain (OBS-003).
- [ ] `X-Qalum-*` headers supplied by an external client do not reach the tunnelled app (HH-001).
- [ ] Logs contain no `Authorization` values at default level (OBS-006).

---

## 20. Architecture Principle

The specification uses **Edge Proxy** as the architectural component name. Traefik, nginx, Caddy, HAProxy, Envoy, Cloudflare, a Kubernetes ingress controller, a Gateway API implementation, or a cloud load balancer MAY fulfil that role.

```text
Edge Proxy
    = TLS termination
    + Certificate lifecycle
    + Public ingress
    + Host routing
    + Forwarded metadata injection

qalum-server
    = Identity
    + Domain Authority
    + App Registry
    + Tunnel Registry & Routing
    + Multiplexing
    + Trust evaluation

qalum
    = Client CLI
    + Authentication
    + Connections
    + Local Forwarding
```

**P-1 (restated, normative):** QALUM MUST remain independent of any specific reverse proxy implementation.

**Note on terminology.** A **connection** is a Client-local record naming a prefix request and a local upstream, opened on a server chosen each time; removing one has no effect on Server state. An **app** is a Server-side App Registry entry holding a claimed prefix. The two are distinct, and Client interfaces MUST NOT conflate them — removing a connection never releases a prefix (HM-010).

---

## 21. Out of Scope for v0.1

Explicitly deferred. Listing these prevents partial implementations from being read as conformance.

| Item | Notes |
|---|---|
| Request queueing during reconnection | Requests fail immediately with `503` throughout the grace period (HM-017). See the deferred-design note in §5.2 for what a queue would require and what evidence would justify adding one. |
| Direct TLS termination by `qalum-server` | Architecture must not preclude it (TLS-002). |
| Horizontal scaling of `qalum-server` | Requires SC-004 to be specified first. |
| Raw TCP / UDP tunnelling | HTTP and WebSocket only. |
| Per-tunnel certificate issuance | Wildcard only. |
| Multi-region tunnel routing | |
| Client-side load balancing across tunnels | |
| Tunnel-level authorization policy language | Optional auth (SEC-006) is a simple allow/deny. |

---

## 22. References

**Normative**

- [RFC 2119] Key words for use in RFCs to Indicate Requirement Levels
- [RFC 8174] Ambiguity of Uppercase vs Lowercase in RFC 2119 Key Words
- [RFC 7239] Forwarded HTTP Extension
- [RFC 6455] The WebSocket Protocol
- [RFC 8441] Bootstrapping WebSockets with HTTP/2
- [RFC 9110] HTTP Semantics
- [RFC 8555] Automatic Certificate Management Environment (ACME)

**Informative**

- W3C Trace Context
- PROXY protocol specification (HAProxy)
- Public Suffix List

> These references are cited from memory and have not been retrieved. Verify identifiers and section numbers — particularly RFC 9110 §7.6.1 — against the published documents before publishing this specification.

---

## 23. Change Log

| Version | Date | Changes |
|---|---|---|
| 0.1-draft.3 | 2026-08-24 | Added §1.0 motivation (accountability and connection stability as the originating goals). Added §5.1 prefix allocation (HM-009 … HM-014) and §5.2 grace period (HM-015 … HM-018), with request queueing during reconnection explicitly deferred and its revisit criteria recorded. Added §13 Audit (AUD-001 … AUD-016) as a chapter distinct from operational observability. Revised SEC-004 to 40 bits with a mandatory rate-limiting companion. Corrected client terminology from "connect profiles" to connections, and distinguished connections from apps. |
| 0.1-draft.2 | 2026-08-24 | Added conformance classes, numbered requirements, host matching, control channel liveness, forwarded-metadata parsing rules, PROXY protocol, header hygiene, error semantics, limits, observability, scaling position, security considerations, compatibility matrix, conformance checklist, out-of-scope list. Reframed Edge Proxy obligations as Deployment obligations. |
| 0.1-draft.1 | — | Initial Traefik-decoupling revision. |
