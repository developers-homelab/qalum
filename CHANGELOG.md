# Changelog

All notable changes to **Qalum** will be documented in this file.

## [Unreleased] (`v0.9.0-dev`)

## [0.8.0] - 2026-12-06

### Added
- Initial open-source fork as **Qalum** (`github.com/developers-homelab/qalum`, Apache-2.0 License).
- Qalum four-time Taiwanese pangolin burrow visual identity (`dawn` / `day` / `dusk` / `night`) across both Web Console and Qalum Desktop, automatically following local solar phases or user selection.
- Trilingual Docusaurus user manual (`zh-Hant`, `en`, `ja`) published to GitHub Pages (`https://developers-homelab.github.io/qalum/`) with synced one-line installer short URLs (`install.ps1` & `install.sh`).
- Quota-conscious GitHub Actions CI/CD workflows (`ci.yml`, `release.yml`, `release-dev.yml`, `pages.yml`), Go SemVer three-branch release governance (`main`, `rc`, `develop`), multi-platform GitHub Releases, GHCR container image publishing (`ghcr.io/developers-homelab/qalum-server`), and anonymous rate-limit-free installer scripts (`scripts/qalum-installer.sh` & `scripts/qalum-installer.ps1`).

### Changed
- Renamed binaries (`qalum`, `qalum-server`, `qalum-compose`, `qalum-desktop`), Go module path, .NET projects (`Qalum.Api`, `Qalum.Desktop`), configuration paths (`~/.qalum`, `.qalum/config`, `qalum-compose.yaml`), environment variables (`QALUM__*` / `QALUM_*`), IPC endpoints (`qalum-daemon`), HTTP headers (`X-Qalum-*`, `Qalum-*`), and wire signing domains for complete isolation.
- Simplified Web Console and Desktop appearance settings to a unified four-time theme model, removing nautical cabin themes, compass bearing controls, and procedural ocean shaders.
