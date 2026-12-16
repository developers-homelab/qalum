# Qalum v0.9.2

本次修補版將 panGOlin Framework 從 `v0.8.0` 升級至 `v0.8.5`，修正權限清單、資料庫遷移和 OIDC 登入問題。**從 Qalum `v0.9.1` 升級的 PostgreSQL 部署，請先執行新版 migrator，再啟動 server。**

## 主要修復

- **有效權限**　使用者直接獲准的父權限優先於角色的拒絕規則。帳號頁面、管理員查詢與實際操作現在採用一致的授權判斷。
- **資料庫遷移**　即使資料庫已套用 Qalum `5000000+` 的 migration，仍會補上 API Key 索引 `4930001`。PostgreSQL 啟動時會檢查必要的 migration 和已記錄的 checksum，遇到缺漏或不符時停止啟動。
- **OIDC**　保留 issuer 尾端的 `/`，並拒絕前後含空白、含控制字元或超過 255 bytes 的 subject，避免登入或解除綁定時誤認其他身分。既有設定和綁定不會自動改寫。

## 從 Qalum v0.9.1 升級

1. 核對 OIDC issuer 與 IdP 公布的值完全一致，包含尾端的 `/`。如需更換 issuer，請另建 provider。
2. 備份資料庫、設定和稽核封存，停止舊 server。更新至 `0.9.2` 執行檔或 `ghcr.io/developers-homelab/qalum-server:0.9.2` 映像。
3. **PostgreSQL** 使用資料庫管理者連線執行新版 `qalum-server -migrate`，成功後再以低權限 app 帳號啟動 server。兩個程序的 `QALUM__DATABASE__URL` 須指向同一個資料庫。使用 Compose 時，讓 `qalum-migrate` 和 `qalum-server` 使用同一版映像，重新建立兩個容器，確保 migrator 確實執行。
4. **SQLite／MySQL** 由新版 server 在啟動時套用 migration。
5. 檢查服務就緒狀態、登入與管理員權限。若需回滾，同時還原升級前的資料庫與執行檔。

從 `v0.9.0` 升級時，請一併參閱 [角色來源對帳與部署說明](https://github.com/developers-homelab/qalum/blob/v0.9.2/docs/server/README.md)。`v0.8.0` 的舊 Ent／Atlas 資料庫仍需改用全新資料庫並重新建立初始管理員。

## 下載與安裝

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

- CLI 與 plugin 可直接透過官方一鍵安裝腳本從 GitHub Releases 安裝或升級（免登入 GitHub，自動以 `SHA256SUMS` 驗證並設定 Tab 補全與背景服務）：
  - **Windows PowerShell**：`irm https://developers-homelab.github.io/qalum/install.ps1 | iex`（自動化可加 `$env:QALUM_PLUGINS='desktop,compose';` 或 `$env:QALUM_NO_PLUGINS='1';`）
  - **Linux／macOS**：`curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --plugins desktop,compose`
  - 完整三語操作手冊：<https://developers-homelab.github.io/qalum/>
- 每個 Go 執行檔均為單一靜態連結執行檔，不相依任何 C 函式庫。Linux 與 macOS 下載後請先 `chmod +x`。
- 驗證雜湊：Linux 執行 `sha256sum -c --ignore-missing SHA256SUMS`；macOS 執行 `shasum -a 256 <檔案>`；Windows 執行 PowerShell `Get-FileHash <檔案>`。
- `qalum-server` 內含 Web Console，以 `qalum-server -config <設定檔>` 啟動；第一個管理員可透過 `seed` 設定（或環境變數 `QALUM__SEED__USERNAME`、`QALUM__SEED__PASSWORD`）建立。
- plugin 置於 CLI 執行檔旁的 `cli-plugins` 目錄：`qalum-compose` 以 `qalum compose` 執行，Desktop 以 `qalum desktop` 開啟。

## macOS 與 Windows 提醒

- **macOS**：執行檔未經 Apple 公證，瀏覽器下載後請執行 `xattr -d com.apple.quarantine <檔案>`（Desktop 為 `xattr -dr com.apple.quarantine "Qalum Desktop.app"`）。
- **Windows**：執行檔未含程式碼簽章；透過 `irm https://developers-homelab.github.io/qalum/install.ps1 | iex` 可免下載、免調整執行原則直接安裝並自動登錄「設定 → 應用程式」解除安裝項目。若手動下載 `.ps1` 本機執行，請使用 `Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force; .\qalum-installer.ps1`。
