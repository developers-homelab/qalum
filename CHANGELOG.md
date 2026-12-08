# Changelog

All notable changes to **Qalum** will be documented in this file.

## [Unreleased] (`v0.10.0-dev`)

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
