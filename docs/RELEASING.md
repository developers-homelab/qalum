# CI/CD 與發版流程

本專案的 GitHub Actions 採用**嚴格控管執行次數**的三分支發版架構，所有 workflow 職責分離、零重複觸發，並搭配本機離線驗證腳本，避免以雲端 CI 進行反覆試錯。

## Workflows 總覽

| Workflow | 檔案 | 觸發條件 | 職責 |
|---|---|---|---|
| **CI 驗證** | [`.github/workflows/ci.yml`](../.github/workflows/ci.yml) | 開往 `develop`／`rc`／`main` 的 `pull_request`、手動 `workflow_dispatch` | 單一 VM 驗證 Go（CN-071）、CI 腳本、Desktop、Web Console（CN-072）、Docusaurus 文件建置與條件式 Docker build；PR 進 `rc`/`main` 時強制執行版號預檢 |
| **正式與先行版發佈** | [`.github/workflows/release.yml`](../.github/workflows/release.yml) | 推送 `vX.Y.Z` 或 `vX.Y.Z-(alpha\|beta\|rc).N` tag | 4-job 原子化發佈：先驗證分支來源與 6 處原始碼版號一致，再並行測試與建置 Go／Desktop，全數通過後同步推送 GHCR 多架構映像與 GitHub Release |
| **Develop 按需發佈** | [`.github/workflows/release-dev.yml`](../.github/workflows/release-dev.yml) | 僅限 `develop` 分支手動 `workflow_dispatch` | 不受版號限制；按勾選建置 GHCR `:dev`／`:dev-<sha>` 與滾動式 `dev` GitHub Pre-release |
| **操作手冊發佈** | [`.github/workflows/pages.yml`](../.github/workflows/pages.yml) | `main` 分支變更 `docs/website/**` 或安裝腳本、手動 `workflow_dispatch` | 單一 job 建置三語 Docusaurus 網站（`docs/website`）、同步複製 `install.sh`／`install.ps1` 短網址並發佈至 GitHub Pages |

---

## 三分支與版號規則（Go SemVer 慣例）

CLI、compose plugin、Desktop、server、Web Console 與操作手冊共用同一版號：

| 分支 | 允許發佈類型 | Tag 格式 | 原始碼版號要求 | 產出目標 |
|---|---|---|---|---|
| **`main`** | 僅限正式版 | `vX.Y.Z`（例如 `v0.8.0`、`v0.8.1`） | 6 處原始碼必須與 tag **字面完全一致**（不可含 `-dev` 或先行版後綴） | GitHub Release（最高版標記 `Latest`）＋ GHCR `X.Y.Z`, `X.Y`（最高版另標 `latest`）＋ GitHub Pages |
| **`rc`** | 僅限先行版 | `vX.Y.Z-(alpha\|beta\|rc).N`（`N ≥ 1`，例如 `v0.8.0-rc.1`） | 6 處原始碼必須與 tag **字面完全一致** | GitHub Pre-release（永不標記 `Latest`）＋ GHCR `X.Y.Z-<pre>.N`, `rc` |
| **`develop`** | 開發測試快照 | 不限制（手動觸發滾動 `dev`） | **不受版號限制**（開發期可維持 `vX.Y.Z-dev`） | GHCR `dev`, `dev-<sha>` ＋ 選用 `dev` Pre-release |

### 受檢核的 6 處原始碼版號

| 元件 | 檔案位置 | `main` (`v0.8.0`) | `rc` (`v0.8.0-rc.1`) |
|---|---|---|---|
| `qalum` CLI | [`internal/cli/commands/root.go`](../internal/cli/commands/root.go) | `var version = "v0.8.0"` | `var version = "v0.8.0-rc.1"` |
| `qalum-compose` | [`cmd/qalum-compose/main.go`](../cmd/qalum-compose/main.go) | `var version = "v0.8.0"` | `var version = "v0.8.0-rc.1"` |
| `qalum-server` | [`cmd/qalum-server/main.go`](../cmd/qalum-server/main.go) | `var version = "v0.8.0"` | `var version = "v0.8.0-rc.1"` |
| `qalum-desktop` | [`desktop/Directory.Build.props`](../desktop/Directory.Build.props) | `<Version ...>0.8.0</Version>` | `<Version ...>0.8.0-rc.1</Version>` |
| Web Console | [`web/console/package.json`](../web/console/package.json) | `"version": "0.8.0"` | `"version": "0.8.0-rc.1"` |
| 操作手冊 | [`docs/website/package.json`](../docs/website/package.json) | `"version": "0.8.0"` | `"version": "0.8.0-rc.1"` |

> `desktop/src/Qalum.Desktop/Qalum.Desktop.csproj` 繼承 `Directory.Build.props`，不得重複硬編碼 `<Version>` 或 `<InformationalVersion>`。

規則由 [`ci/release-version.sh`](../ci/release-version.sh) 驗證，完整情境測試見 [`ci/test/release-version.sh`](../ci/test/release-version.sh)；同步調整 6 處版號請統一使用 [`ci/bump-version.sh`](../ci/bump-version.sh)：

```bash
sh ci/bump-version.sh 0.8.0-rc.1   # 同步 6 處原始碼與 lockfile 頂層版號
sh ci/bump-version.sh --check      # 檢查 6 處是否一致
```

---

## 本機離線預檢（推送前必做）

為節省 GitHub Actions 執行額度，日常開發與推送前請先在本機完成等價驗證：

```powershell
# Windows PowerShell
.\ci\verify-local.ps1 -Fast
.\ci\verify-local.ps1 -CheckBranch rc     # 開往 rc 的 PR 預檢
.\ci\verify-local.ps1 -CheckBranch main   # 開往 main 的 PR 預檢
```

```bash
# Linux / macOS / Git Bash
sh ci/verify-local.sh --fast
sh ci/verify-local.sh --check-branch main --integration --docker
```

---

## 發版步驟

### 1. 先行版發佈（`rc` 分支）

1. 從 `develop` 建立準備進 `rc` 的發版分支，更新 `CHANGELOG.md` 並同步版號：
   ```bash
   sh ci/bump-version.sh 0.8.0-rc.1
   ```
2. 在本機執行預檢（含整合測試）：
   ```powershell
   .\ci\verify-local.ps1 -CheckBranch rc -Integration
   ```
3. 開 PR 合併至 `rc`，等待 `ci.yml` 的 `verify` 通過後合併。
4. 在 `rc` 的該 commit 上打 tag 並推送：
   ```bash
   git checkout rc && git pull --ff-only
   git tag -a v0.8.0-rc.1 -m "Release v0.8.0-rc.1"
   git push origin v0.8.0-rc.1
   ```
5. `release.yml` 會驗證 commit 屬於 `origin/rc` 且 6 處原始碼皆為 `0.8.0-rc.1`，通過後發佈 GitHub Pre-release 與 GHCR `:0.8.0-rc.1`、`:rc`。

### 2. 正式版發佈（`main` 分支）

1. 從通過驗證的 `rc` 準備進 `main` 的正式版號與 `CHANGELOG.md`：
   ```bash
   sh ci/bump-version.sh 0.8.0
   ```
2. 在本機執行預檢（含整合測試）：
   ```powershell
   .\ci\verify-local.ps1 -CheckBranch main -Integration
   ```
3. 開 PR 合併至 `main`，等待 `ci.yml` 的 `verify` 通過後合併。
4. 在 `main` 的該 commit 上打正式 tag 並推送：
   ```bash
   git checkout main && git pull --ff-only
   git tag -a v0.8.0 -m "Release v0.8.0"
   git push origin v0.8.0
   ```
5. 發佈結果：
   - `release.yml` 驗證 commit 屬於 `origin/main` 且 6 處原始碼皆為 `0.8.0`，發佈 GitHub Release（含 `SHA256SUMS` 與 `RELEASE-NOTE.md`）與 GHCR `:0.8.0`、`:0.8`、`:latest`。
   - 若此次正式版有更新 `docs/website/**`，`pages.yml` 會自動建置並更新 GitHub Pages 操作手冊。
6. 回到 `develop` 推進下一版本的開發版號（例如 `sh ci/bump-version.sh 0.9.0-dev`）。

### 3. Develop 測試快照（`develop` 分支）

1. 前往 GitHub Actions → **release-dev** → **Run workflow**，選擇 Branch 為 `develop`。
2. 依需求勾選 `publish_image`、`publish_binaries`、`publish_desktop`（預設僅推 GHCR `:dev` 與 `:dev-<sha>`）。

---

## GitHub Repository 一次性設定建議

推送 workflow 後，建議於 GitHub Repository Settings 完成以下保護與頁面設定：

1. **Branch Ruleset — `main`**：啟用 Require a pull request before merging、Require status checks to pass（選擇 `verify`）、Block force pushes 與 Block deletions。
2. **Branch Ruleset — `rc`**：啟用 Require a pull request before merging、Require status checks to pass（選擇 `verify`）、Block force pushes 與 Block deletions。
3. **Tag Ruleset — `v*`**：僅允許倉庫維護者建立 tag，並封鎖 update 與 deletion（確保已發佈 tag 不可竄改）。
4. **GitHub Pages**：前往 **Settings → Pages → Build and deployment → Source**，選擇 **GitHub Actions**。
