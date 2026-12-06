Qalum 的客戶端 CLI（`qalum`）、它的 plugin（`qalum-compose`、Qalum Desktop）與 server（`qalum-server`）版本全部相同，為檔名中的 `<版本>`。各版變更見 repo 的 `CHANGELOG.md`；用法見 `docs/cli/README.md`、`docs/server/README.md` 與 `desktop/README.md`。

server 以容器部署時使用 GitHub Container Registry 映像：
`ghcr.io/developers-homelab/qalum-server:<版本>`（`linux/amd64`、`linux/arm64`）。

| 檔案 | 系統 | CPU |
|---|---|---|
| `qalum-<版本>-linux-x64` | Linux | x64（x86_64） |
| `qalum-<版本>-linux-arm64` | Linux | ARM64（aarch64） |
| `qalum-<版本>-darwin-x64` | macOS | Intel |
| `qalum-<版本>-darwin-arm64` | macOS | Apple Silicon |
| `qalum-<版本>-windows-x64.exe` | Windows | x64 |
| `qalum-<版本>-windows-arm64.exe` | Windows | ARM64 |
| `qalum-compose-<版本>-<平台>[.exe]` | 同 `qalum` 的六個平台 | — |
| `qalum-desktop-<版本>-windows-{x64,arm64}.zip` | Windows | x64、ARM64 |
| `qalum-desktop-<版本>-linux-{x64,arm64}.tar.gz` | Linux | x64、ARM64 |
| `qalum-desktop-<版本>-darwin-{x64,arm64}.tar.gz` | macOS | Intel、Apple Silicon |
| `qalum-server-<版本>-linux-x64` | Linux | x64（x86_64） |
| `qalum-server-<版本>-linux-arm64` | Linux | ARM64（aarch64） |
| `qalum-server-<版本>-darwin-x64` | macOS | Intel |
| `qalum-server-<版本>-darwin-arm64` | macOS | Apple Silicon |
| `qalum-server-<版本>-windows-x64.exe` | Windows | x64 |
| `qalum-server-<版本>-windows-arm64.exe` | Windows | ARM64 |
| `SHA256SUMS` | — | 以上檔案的 SHA-256 |

- CLI 與 plugin 可使用 repo 的安裝腳本從 GitHub Releases 安裝或升級：Linux／macOS 使用 `scripts/qalum-installer.sh`，Windows 使用 `scripts/qalum-installer.ps1`。腳本會依平台下載對應檔案並以 `SHA256SUMS` 驗證後安裝，完成後自動設定 Tab 補全（`--no-completion`／`-NoCompletion` 可跳過）。
- 每個 Go 執行檔均為單一靜態連結執行檔，不相依任何 C 函式庫。Linux 與 macOS 下載後請先 `chmod +x`。
- 驗證雜湊：Linux 執行 `sha256sum -c --ignore-missing SHA256SUMS`；macOS 執行 `shasum -a 256 <檔案>`；Windows 執行 PowerShell `Get-FileHash <檔案>`。
- `qalum-server` 內含 Web Console，以 `qalum-server -config <設定檔>` 啟動；第一個管理員可透過 `seed` 設定（或環境變數 `QALUM__SEED__USERNAME`、`QALUM__SEED__PASSWORD`）建立。
- plugin 置於 CLI 執行檔旁的 `cli-plugins` 目錄：`qalum-compose` 以 `qalum compose` 執行，Desktop 以 `qalum desktop` 開啟。

## macOS 與 Windows 提醒

- **macOS**：執行檔未經 Apple 公證，瀏覽器下載後請執行 `xattr -d com.apple.quarantine <檔案>`（Desktop 為 `xattr -dr com.apple.quarantine "Qalum Desktop.app"`）。
- **Windows**：執行檔與安裝腳本未含程式碼簽章；執行 `.ps1` 時請使用 `Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force; .\qalum-installer.ps1`。
