# Changelog

All notable changes to **Qalum** will be documented in this file.

## [Unreleased]

### Changed
- `qalum daemon restart` now reopens detached tunnels using stored device keys and lets foreground `connect` clients reattach. It lists skipped tunnels and their reasons. A failed handoff write leaves the current daemon running.

## [0.9.2] - 2026-12-16

### Changed
- Upgrade the panGOlin root, OIDC, and Redis modules from `v0.8.0` to `v0.8.5`.

### Fixed
- Use panGOlin's authorizer for effective permissions and last-administrator checks. A direct user grant on a parent permission now overrides a role denial consistently in account views and authorization checks.
- Replace Qalum's framework-migration backfill workaround with the framework's native out-of-order runner. Runtime PostgreSQL compatibility checks now validate the complete migration bundle and recorded checksums; administrator migrations grant the app role read-only checksum access.
- Apply the new API-key pagination indexes (`4930001`) even when higher Qalum migration versions are already installed. Existing PostgreSQL deployments must run the administrator migrator before starting the upgraded server.
- Preserve exact OIDC issuer URLs, including trailing slashes, and validate subjects without trimming. Existing valid identity bindings remain unchanged; malformed subjects are rejected and cannot alias or unlink an existing identity. Provider issuer changes still require a separate provider, including adding or removing a trailing slash.

## [0.9.1] - 2026-12-13

### Fixed
- Restore PostgreSQL authorization for administrators and other role holders by upgrading panGOlin Framework from `v0.7.0` to `v0.8.0`; standalone policy reads and writes now retain their transaction and row-level-security scope, including audit read, verify, and export operations.
- Run PostgreSQL migrations with a database administrator through `qalum-server -migrate`. The migrator provisions framework roles, schema grants, and the optional application login; the running server uses a separate low-privilege login and checks schema compatibility without executing DDL.
- Upgrade existing framework databases without rewriting historical migrations or their ledger: retain manual, seeded, and claim-based role ownership, and backfill the official framework migrations below already-applied Qalum versions under the deployment lock. Unclassified legacy role assignments stop the upgrade for explicit reconciliation.
- Preserve independent manual and claim role grants when either source is revoked, remove all grant origins when deleting an account, and evaluate explicit permission denials across ancestor providers.
- Align API-key creator authority, OIDC link deletion and provider concurrency checks, and shared clock integration with panGOlin `v0.8.0`. New API keys are creator-bound and revalidate the creator's current authority; migrated keys retain their recorded mode.
- Exclude local `go.work` files from Docker builds and disable workspace overrides in container builds and CI, so host-specific framework paths cannot break published artifacts.

### Changed
- Redesign the Web Console navigation, tunnel workflows, filters, and contextual actions; keep appearance and daylight preview controls in their existing appearance menu.
- Align Desktop with the Web Console through grouped navigation, consistent vector icons and surfaces, integrated habitat headers, and distinct dawn and dusk lighting transitions.
- Pin the panGOlin root, OIDC, and Redis modules to the official `v0.8.0` release and add real PostgreSQL migration and administrator-permission regressions to CI and release pipelines.

### Upgrade Notes
- **From Qalum `v0.9.0`**: back up the database and stop the old server before upgrading. Existing framework databases can be migrated in place; run the new PostgreSQL migrator with an administrator connection before starting the new server with its application login. See [the release notes](RELEASE-NOTE.md) and [database deployment guidance](docs/server/README.md).
- **From Qalum `v0.8.0`**: the schema reset introduced in `v0.9.0` still applies; use a fresh database and re-seed the administrator. Qalum version numbers and panGOlin Framework version numbers refer to separate projects.

## [0.9.0] - 2026-12-08

### Breaking Changes
- **Server database schema reset (`v0.8.0` → `v0.9.0`)**: `qalum-server` now uses the **panGOlin Framework** (`v0.7.0`) SQL migration engine and identity/session schema instead of the legacy Ent/Atlas schema. Existing `v0.8.0` SQLite, PostgreSQL, and MySQL databases **cannot** be migrated in place; deploy `v0.9.0` against a fresh database/volume and re-seed the initial administrator (existing CLI/Desktop binaries remain wire-compatible and only require re-running `qalum login` after re-seeding).

### Added
- Automatic light/dark GitHub README logo banner (`design/logos/qalum-logo-day.webp` & `design/logos/qalum-logo-night.webp`) and `Built with panGOlin` badge.

### Changed
- Refactored `qalum-server` and `cmd/seedadmin` onto the modular **panGOlin Framework** (`github.com/pangolin-framework/pangolin v0.7.0`, `modules/identity/oidc`, `platform/cache/redis`) across bounded server modules (`foundation`, `access`, `identity`, `tunnels`, `remote`, `audit`, `transport`), preserving all external HTTP, WebSocket, and IPC contracts (`14/14` black-box server contract tests passing) as well as the `pthk_` API key prefix.
- Updated `docs/server/README.md` and the trilingual Docusaurus user manual (`zh-Hant`, `en`, `ja`) for `v0.9.0`, including `v0.8.0` → `v0.9.0` upgrade guidance.

### Removed
- Removed Ent, Atlas, and pre-panGOlin legacy server persistence/authentication packages.

## [0.8.0] - 2026-12-06

### Added
- Initial open-source fork as **Qalum** (`github.com/developers-homelab/qalum`, Apache-2.0 License).
- Qalum four-time Taiwanese pangolin burrow visual identity (`dawn` / `day` / `dusk` / `night`) across both Web Console and Qalum Desktop, automatically following local solar phases or user selection.
- Trilingual Docusaurus user manual (`zh-Hant`, `en`, `ja`) published to GitHub Pages (`https://developers-homelab.github.io/qalum/`) with synced one-line installer short URLs (`install.ps1` & `install.sh`).
- Quota-conscious GitHub Actions CI/CD workflows (`ci.yml`, `release.yml`, `release-dev.yml`, `pages.yml`), Go SemVer three-branch release governance (`main`, `rc`, `develop`), multi-platform GitHub Releases, GHCR container image publishing (`ghcr.io/developers-homelab/qalum-server`), and anonymous rate-limit-free installer scripts (`scripts/qalum-installer.sh` & `scripts/qalum-installer.ps1`).

### Changed
- Renamed binaries (`qalum`, `qalum-server`, `qalum-compose`, `qalum-desktop`), Go module path, .NET projects (`Qalum.Api`, `Qalum.Desktop`), configuration paths (`~/.qalum`, `.qalum/config`, `qalum-compose.yaml`), environment variables (`QALUM__*` / `QALUM_*`), IPC endpoints (`qalum-daemon`), HTTP headers (`X-Qalum-*`, `Qalum-*`), and wire signing domains for complete isolation.
- Simplified Web Console and Desktop appearance settings to a unified four-time theme model, removing nautical cabin themes, compass bearing controls, and procedural ocean shaders.
