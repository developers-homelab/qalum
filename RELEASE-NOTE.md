# Qalum v0.9.1

`v0.9.1` 修復 `v0.9.0` 因框架缺陷造成的 PostgreSQL 授權與啟動問題，並包含 Web Console 與 Desktop 介面改版。Qalum 各元件版本皆為 `0.9.1`；本版採用的 panGOlin Framework 為官方 `v0.8.0`。

## 主要修復

- **角色與管理員權限**：框架獨立執行的授權查詢現在保留正確的 transaction 與 PostgreSQL RLS scope，修復管理員無法讀取、驗證及匯出稽核紀錄的問題；人工與 claim 角色來源分別保留，撤銷其中一個來源不會移除另一個來源。
- **資料庫初始化與升級**：`qalum-server -migrate` 使用資料庫管理者權限建立框架角色、套用 migration 並選擇性建立 app 登入帳號。執行中的 server 使用低權限 app 帳號，不執行 DDL；不需要額外的 `db-bootstrap`。
- **既有資料庫升級**：保留角色來源及既有 migration 紀錄，並在部署鎖內補跑官方框架尚未套用的 migration；無法判定來源的舊角色指派會停止升級，要求明確對帳。
- **框架相容性**：配合 panGOlin `v0.8.0` 調整 API Key、OIDC、角色來源、拒絕規則與共用時鐘整合。新建 API Key 綁定建立者並在驗證時檢查其目前權限，歷史金鑰保留遷移記錄的模式。
- **Docker 與 CI**：排除本機 `go.work`，使用 `GOWORK=off` 建置官方模組；CI 與發版流程加入真實 PostgreSQL migration／Admin 授權回歸驗證。

## 介面改善

- Web Console 重新整理側邊導覽、通道操作、篩選與頁面操作層級。
- Desktop 對齊 Web 的導覽分組、線條圖示、介面色彩與整合式棲地頁首。
- 黎明與黃昏使用不同的光影轉換；外觀與日夜預覽控制維持原本選單位置。

## 從 Qalum v0.9.0 升級

1. 備份資料庫、設定與稽核封存，停止舊 server，避免升級期間繼續寫入。
2. 更新至 `0.9.1` 的執行檔或 `ghcr.io/developers-homelab/qalum-server:0.9.1` 映像。
3. **PostgreSQL**：對既有資料庫使用管理者連線執行新版 `qalum-server -migrate`，成功後才以 app 連線啟動 server。兩者的 `QALUM__DATABASE__URL` 必須指向同一個已建立的資料庫；管理者密碼只交給 migrator 程序。可在 migrator 設定 `QALUM_MIGRATION_RUNTIME_URL`，讓它建立缺少的 app 登入帳號並授予 `pangolin_app`；省略時由 DBA 管理登入帳號。既有帳號不會被重設密碼或提升權限。
4. **Runestone Compose**：採用本版的 `deployments/runestone/docker-compose.yml`，設定 migrator 的 `QALUM_MIGRATION_DATABASE_URL` 與 server 的 `QALUM_DATABASE_URL`；`qalum-migrate` 成功後才會啟動 server。重新部署時必須重新執行 migrator，不能沿用上一次已結束的舊容器。
5. **SQLite／MySQL**：由新版 server 啟動時套用 migration。若角色來源對帳失敗，依 [框架角色來源對帳指南](https://github.com/pangolin-framework/pangolin/blob/v0.8.0/docs/guides/oidc-origin-reconciliation.md) 分類後重試，勿刪除 migration 紀錄或猜測授權來源。
6. 確認 readiness、管理員登入、稽核頁面及既有通道正常。資料庫只向前升級；回滾須同時還原升級前的資料庫與執行檔。

完整操作細節請參考 [Server 部署指南](https://github.com/developers-homelab/qalum/blob/v0.9.1/docs/server/README.md)。

> **從 Qalum `v0.8.0` 升級注意**：`v0.9.0` 引入的資料庫結構重置限制仍然適用，舊 Ent／Atlas 資料庫無法原地升級。請先備份，再以全新資料庫／Volume 啟動 `v0.9.1` 並重新建立初始管理員。這與本版使用的 panGOlin Framework `v0.8.0` 為不同專案的版號。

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
