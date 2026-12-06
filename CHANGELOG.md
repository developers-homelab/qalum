# Changelog

All notable changes to **Qalum** will be documented in this file.

## [Unreleased] (`v0.8.0-dev`)

### Added
- Initial open-source fork as **Qalum** (`github.com/developers-homelab/qalum`, Apache-2.0 License).
- Qalum four-time Taiwanese pangolin burrow visual identity (`dawn` / `day` / `dusk` / `night`) across both Web Console and Qalum Desktop, automatically following local solar phases or user selection.
- GitHub Actions CI, multi-platform GitHub Releases workflow, GHCR container image publishing (`ghcr.io/developers-homelab/qalum-server`), and public GitHub Releases installer scripts (`scripts/qalum-installer.sh` & `scripts/qalum-installer.ps1`).

### Changed
- Renamed binaries (`qalum`, `qalum-server`, `qalum-compose`, `qalum-desktop`), Go module path, .NET projects (`Qalum.Api`, `Qalum.Desktop`), configuration paths (`~/.qalum`, `.qalum/config`, `qalum-compose.yaml`), environment variables (`QALUM__*` / `QALUM_*`), IPC endpoints (`qalum-daemon`), HTTP headers (`X-Qalum-*`, `Qalum-*`), and wire signing domains for complete isolation.
- Simplified Web Console and Desktop appearance settings to a unified four-time theme model, removing nautical cabin themes, compass bearing controls, and procedural ocean shaders.
