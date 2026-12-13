# Dockerfile for qalum-server.
#
# Multi-stage build: console frontend → Go builder → minimal runtime image.
# TLS-001: no port 443 assumption; the server listens on 18080/18081.
#
# Two images share the runtime stage:
#   default            built from source: the console and Go stages below
#   --target release   the release pipeline's image: the binaries it built and
#                      attached to the GitHub release, nothing compiled here
#                      (.github/workflows/release.yml, ci/build-binaries.sh)

# ---------------------------------------------------------------------------
# Console frontend (CN-070)
# ---------------------------------------------------------------------------
# Built first because the Go build embeds its output. Only the built files
# cross into the Go stage: node_modules never reaches the final image, and the
# runtime has no JavaScript toolchain in it.
#
# Skipping this stage produces a server that runs, serves the API, and answers
# /console/ with a page explaining that the frontend was not built (CN-071).
# `QALUM_RELEASE=1 go test ./internal/server/transport/console/assets/` refuses such a build
# (CN-072), which is what a release pipeline runs.
#
# The working directory mirrors the repository layout, because the Vite config
# writes to a path relative to itself (../../internal/server/transport/console/assets/dist).
# Building somewhere else would silently put the output where nothing embeds
# it.
#
# This stage and the builder run on the build machine's own platform
# ($BUILDPLATFORM) for every target: the console is the same files on every
# platform, and Go cross-compiles. A multi-platform build (linux/amd64 +
# linux/arm64) then needs emulation only for the runtime stage's RUN lines, not
# for npm, vite and the Go compiler.
FROM --platform=$BUILDPLATFORM node:22-alpine AS console
WORKDIR /src/web/console
COPY web/console/package.json web/console/package-lock.json ./
RUN npm ci
COPY web/console/ ./
RUN npm run build

# Pinned to the patch release named by the toolchain line in go.mod. The image
# sets GOTOOLCHAIN=local, so that line is ignored here: a floating 1.27 tag,
# or a stale local copy of one, would build the release with whatever patch
# release it happens to carry, security fixes included or not. The check below
# fails the build when the two disagree.
FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine AS builder
# Container builds resolve the versions pinned in go.mod and go.sum.
ENV GOWORK=off
# The platform the image is for; BuildKit sets both.
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN want="$(sed -n 's/^toolchain //p' go.mod)"; have="$(go env GOVERSION)"; \
    [ "$have" = "$want" ] || { echo "builder runs $have, go.mod pins $want: bump FROM golang:<version>-alpine" >&2; exit 1; }
RUN go mod download
COPY . .
# The frontend build writes into internal/server/transport/console/assets/dist, which go:embed
# reads at compile time. Copied over whatever the source tree carried, so a
# stale local build cannot end up in the image.
COPY --from=console /src/internal/server/transport/console/assets/dist ./internal/server/transport/console/assets/dist
# A version for an image built by hand, without its v, e.g. 0.2.0
# (docs/server/README.md). The server reports it as v<version>:
# `qalum-server -version` and its first log line. Unset, the server says what
# its source says, v<X.Y.Z>-dev (cmd/qalum-server/main.go). The release
# pipeline does not come here: its binaries carry the version already (the
# release target below).
ARG VERSION
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -ldflags "${VERSION:+-X main.version=v$VERSION}" -o /qalum-server ./cmd/qalum-server
# The bootstrap tool ships with the server because a container deployment has
# no other way to reach the database: it lives in a volume, the image carries
# no Go toolchain, and the console cannot be used until an account exists
# (ID-053). Without it the documented deploy path ends at a login page nobody
# can pass.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -o /seedadmin ./cmd/seedadmin
# The release check, run where it can actually stop a bad image (CN-072). It
# runs on the build platform, so it gets no GOOS/GOARCH.
RUN QALUM_RELEASE=1 go test ./internal/server/transport/console/assets/

FROM alpine:3.20 AS runtime
RUN apk add --no-cache ca-certificates wget

# ---------------------------------------------------------------------------
# Environment
# ---------------------------------------------------------------------------
# EVERY configuration key can be set from the environment (CFG-005 … CFG-014).
# The file is the base, the environment overrides it per key, and the command
# line overrides both:
#
#     command line   --server.listen=0.0.0.0:18080
#     environment    QALUM__SERVER__LISTEN=0.0.0.0:18080
#     file           the YAML named below
#
# The name is the key path under a QALUM__ prefix — the prefix carries the
# same two-underscore separator, so stripping it leaves the key path and
# nothing else. Each segment is upper-cased with an underscore where a
# lower-case letter meets an upper-case one; list elements take their index.
#
#     server.adminListen                  QALUM__SERVER__ADMIN_LISTEN
#     limits.maxRequestBody               QALUM__LIMITS__MAX_REQUEST_BODY
#     proxy.trustedProxies                QALUM__PROXY__TRUSTED_PROXIES   (a,b,c)
#     domains[0].host                     QALUM__DOMAINS__0__HOST
#     identity.providers[0].clientSecret  QALUM__IDENTITY__PROVIDERS__0__CLIENT_SECRET
#
# `qalum-server -h` prints the full key/variable table from the schema
# itself, so it cannot drift from what the binary accepts.
#
# An unrecognised QALUM__* name is a startup failure, not a no-op: a typo
# that is silently ignored gives you a server that starts and does something
# other than what you asked (CFG-012). Anything not under QALUM__ is outside
# the namespace entirely — QALUM_SERVER_CONFIG below, and the CLI's own
# QALUM_TOKEN / QALUM_LANG, pass through untouched. A name one underscore
# short of a real key (QALUM_SERVER_LISTEN) changes nothing, but is reported
# at startup rather than ignored in silence.
#
# Values: durations as 30s / 5m / 1h30m, sizes as 33554432 / 32MiB / 1GiB,
# booleans as true / false, lists comma-separated (a list override replaces the
# whole list) -- except the OIDC group lists (providers[].allowedGroups,
# adminGroups), one group per line, since a group is often a DN with commas.
# Map-valued keys — identity.allowedClaims, providers[].labels, and the
# integrations namespace — are file-only (CFG-011).
#
# Secrets: clientSecret is reachable as
# QALUM__IDENTITY__PROVIDERS__0__CLIENT_SECRET. Startup logs which keys were
# overridden and from where, never the values (CFG-014). Note ID-055's caveat:
# environment variables are visible in process listings on most systems, which
# suits ephemeral infrastructure rather than shared hosts.

# Not a key override — this selects WHICH file is the base.
#
# Precedence for the path is `-config <path>` > QALUM_SERVER_CONFIG >
# built-in defaults. It is an ENV here and NOT a -config flag in CMD for that
# reason: a flag in CMD outranks the variable, which would make
# `-e QALUM_SERVER_CONFIG=...` look accepted and do nothing. A path named
# by either MUST exist — the server exits rather than silently falling back to
# defaults. Set the variable empty to ask for those defaults deliberately.
#
# Exit codes, which is what a crash-looping container gives you to work from:
#   2  configuration: bad argv, unknown override key, named file missing,
#      unparseable, or rejected by CFG-003 validation. Nothing was started.
#   1  runtime: listener or database failure after config was accepted.
ENV QALUM_SERVER_CONFIG=/etc/qalum/config.yaml

# Go runtime and TLS knobs, neither of them qalum's:
#   GOMEMLIMIT     Go soft memory limit, e.g. 256MiB. Unset = none, so the OOM
#                  killer is the only ceiling.
#   GOMAXPROCS     parallelism. Unset = every host CPU, which ignores --cpus.
#   SSL_CERT_FILE  extra CA bundle / directory for OUTBOUND TLS. Needed when an
#   SSL_CERT_DIR   OIDC issuer is signed by a private CA.
#
# TZ is ignored: tzdata is not installed, so log timestamps are always UTC.

# ---------------------------------------------------------------------------
# Configuration keys
# ---------------------------------------------------------------------------
# Full example with comments: deployments/docker/config.yaml.example
# Reference: docs/server/README.md. Run `qalum-server -h` for the generated
# list of every key and its environment name.
#
# What a deployment normally has to set:
#   server.listen           public listener. Default 127.0.0.1:8080 (G-1), so
#                           a container MUST override it — a container-loopback
#                           bind is unreachable through a published port.
#   server.adminListen      /healthz, /readyz, /metrics. Separate by OBS-003.
#   server.debugListen      /debug/pprof/ (OBS-008). Default 127.0.0.1:8082 --
#                           container loopback, reached with `docker exec`;
#                           leave it unpublished. "" turns it off.
#   server.dataDir          SQLite database, audit chain, sessions (AUD-004).
#                           Default "." — the container's writable layer, lost
#                           on recreate. Point it at a mounted volume.
#   control.host            Control Host the CLI dials for /connect.
#   domains[]               id / host / default / reservedLabels.
#   proxy.forwardedHeaders  trust X-Forwarded-*. Requires trustedProxies
#   proxy.trustedProxies    (CFG-003 rejects one without the other, and CFG-013
#                           applies that to the merged result). Use the proxy's
#                           real CIDR, never the whole private space.
#
# Tuning, with the defaults that apply when absent:
#   server.drainTimeout           30s      graceful shutdown window (SC-005)
#   control.keepaliveInterval     30s      control-channel ping
#   control.pongTimeout           10s      missed-pong deadline
#   control.allowedOrigins        (none)   WebSocket Origin allow-list
#   limits.maxRequestBody         32MiB
#   limits.maxResponseBody        1GiB     LIM-001
#   limits.maxHeaderBytes         64KiB
#   limits.responseHeaderTimeout  30s      LIM-004, counted once the body is in
#   limits.requestBodyIdleTimeout 60s      a caller that stops sending its body
#   limits.maxStreamsPerTunnel    128
#   limits.maxTunnelsPerIdentity  10       0 = unlimited
#   tunnels.gracePeriod           60s      HM-015 prefix hold after disconnect
#   tunnels.randomFallback        false    HM-011/CD-009: refuse, don't swap
#   audit.retention               365d     0 = keep forever
#   identity.localAccounts        true     ID-020 username/password
#   identity.autoProvision        false    ID-040 JIT principal creation
#   identity.providers[]          (none)   OIDC: id, issuer, clientID,
#                                          clientSecret, scopes (the callback
#                                          is <control.host>/v1/console/
#                                          auth/oidc/callback; redirectURL
#                                          is ignored)
#   console.enabled               true     v0.2 web console on the Control Host
#   console.accessTokenTTL        5m       CN-010; above 15m is refused
#   console.sessionTTL            720h     absolute browser session lifetime
#   console.idleTimeout           72h      session expiry after no use
#   console.pollInterval          5s       CN-075 live-view interval, min 1s

# Documentation only — publishing is the deployment's call. 18080 is the
# public listener, 18081 the admin one and it must not be publicly routed.
EXPOSE 18080 18081

# Mount a volume here; see server.dataDir above. Not a VOLUME instruction on
# purpose — that would force an anonymous volume on every plain docker run.
RUN mkdir -p /var/lib/qalum

# The compose healthcheck probes /healthz on the admin listener from INSIDE
# the container, so it passes even when the listener is bound somewhere the
# host cannot reach. It is a liveness check, not a reachability one.
ENTRYPOINT ["qalum-server"]

# Both images put two programs in /usr/local/bin: qalum-server, and the
# tool that provisions the first administrator (ID-050, ID-053). The server
# keeps running while that runs -- SQLite is in WAL mode with a busy timeout --
# so it needs no downtime:
#
#     docker compose exec qalum-server seedadmin -db /var/lib/qalum
#
# It prints a password and a tunnel token once. Re-running it against an
# existing account rotates the credential and keeps the admin flag.

# ---------------------------------------------------------------------------
# Release image (--target release)
# ---------------------------------------------------------------------------
# The binaries the release pipeline built for this platform, so that the image
# carries the very qalum-server attached to the GitHub release (the same
# SHA256SUMS line) instead of a second build of it. The server binaries step
# writes them after the release check (CN-072) and the build stamps the version
# (ci/build-binaries.sh); nothing above this runtime stage is built for this
# target. Without .release/image the COPY fails: the image is never built
# without them.
FROM runtime AS release
ARG TARGETOS TARGETARCH
COPY --chmod=0755 .release/image/$TARGETOS/$TARGETARCH/qalum-server .release/image/$TARGETOS/$TARGETARCH/seedadmin /usr/local/bin/

# ---------------------------------------------------------------------------
# Image built from source (the default target, the last stage)
# ---------------------------------------------------------------------------
FROM runtime
COPY --from=builder /qalum-server /usr/local/bin/qalum-server
COPY --from=builder /seedadmin /usr/local/bin/seedadmin
