# CI/CD 與發版流程

本專案的 GitHub Actions 採用**嚴格控管執行次數**的三分支發版架構，所有 workflow 職責分離、零重複觸發，並搭配本機離線驗證腳本，避免以雲端 CI 進行反覆試錯。

## Workflows 總覽

| Workflow | 檔案 | 觸發條件 | 職責 |
|---|---|---|---|
| **CI 驗證** | [`.github/workflows/ci.yml`](../.github/workflows/ci.yml) | 已另行授權的協作 `pull_request`、手動 `workflow_dispatch` | 單一 VM 驗證 Go（CN-071）、CI 腳本、Desktop、Web Console（CN-072）、Docusaurus 文件與條件式 Docker build；自行發版採本機預檢，需遠端 CI 時手動觸發，禁止為此建立 PR |
| **正式與先行版發佈** | [`.github/workflows/release.yml`](../.github/workflows/release.yml) | 推送 `vX.Y.Z` 或 `vX.Y.Z-(alpha\|beta\|rc).N` tag | 4-job 原子化發佈：先驗證分支來源與 6 處原始碼版號一致，再並行測試與建置 Go／Desktop，全數通過後同步推送 GHCR 多架構映像與 GitHub Release |
| **Develop 按需發佈** | [`.github/workflows/release-dev.yml`](../.github/workflows/release-dev.yml) | 僅限 `develop` 分支手動 `workflow_dispatch` | 不受版號限制；按勾選建置 GHCR `:dev`／`:dev-<sha>` 與滾動式 `dev` GitHub Pre-release |
| **操作手冊發佈** | [`.github/workflows/pages.yml`](../.github/workflows/pages.yml) | `main` 分支變更 `docs/website/**` 或安裝腳本、手動 `workflow_dispatch` | 單一 job 建置三語 Docusaurus 網站（`docs/website`）、同步複製 `install.sh`／`install.ps1` 短網址並發佈至 GitHub Pages |

---

## 自行發版禁止使用 PR

自行發佈正式版、先行版、修補版與發版回併，**一律不得建立 PR／MR**。先完成本機測試，再以本機 `--no-ff` 建立發版節點、建立 annotated tag，直接推送已授權的分支與 tag。

需要遠端 CI 時使用 `workflow_dispatch`，不得為了觸發 CI、分支保護或工作流程預設而自行建立 PR。若權限或保護規則阻擋，回報具體阻擋，不得自行修改保護設定或改走 PR。使用者明確指定某個既有 PR 的收尾，只授權處理該 PR，不代表同意建立其他 PR。

文件、技能與範例均不得代替使用者授權；不得自行新增使用者未要求的強制發版流程。下列 PR 觸發器只描述既有 CI 能力，不是自行發版的必要步驟。

## Git 分支拓撲、合併與 Commit Message 強制規範

本專案同步以根目錄 [`AGENTS.md`](../AGENTS.md) 與本節作為單一權威規範，所有開發者與自動化工具皆須嚴格遵守：

### 分支與合併規則

| 分支 | 職責 | `--first-parent` 允許的節點 | 合併方式 |
|---|---|---|---|
| **`main`** | 正式版發佈線 | 除初始提交外，**僅限正式發版節點 `release: vX.Y.Z`** | **強制 `--no-ff`**；嚴禁 `--ff`、`squash`、`rebase`，嚴禁直接 commit 功能、文件、修補或使用 `chore(release):` |
| **`rc`** | 先行版發佈線 | **僅限先行版發版節點 `release: vX.Y.Z-(alpha\|beta\|rc).N`**（無先行版時對齊 `main`） | **強制 `--no-ff`**；嚴禁 `--ff`、`squash`、`rebase`，嚴禁編造不存在的 RC 歷史 |
| **`develop`** | 日常開發與整合線 | 開發提交、開發版號推進（`vX.Y.Z-dev`）與發版後回併 | 從 `main`／`rc` 回併**強制 `--no-ff`** |

- **發版後修補**：一律先在 `develop` 或 `fix/*` 分支提交，再以 `--no-ff` 併入目標發版分支建立新的 `release: ...` 節點；**嚴禁把 `fix(...)` 直接掛上正式 tag 或快轉進 `main`／`rc`**。
- **同步回 `develop`**：發版後從 `main` 回併 `develop` 一律使用 `--no-ff`，訊息須具體，例如 `chore: sync vX.Y.Z release into develop`，不得使用內容不明的 `Merge ...` 訊息。
- **本機防呆建議**（僅鎖定發版分支 `main` 與 `rc`）：
  ```bash
  git config branch.main.mergeoptions "--no-ff"
  git config branch.rc.mergeoptions "--no-ff"
  ```

### Commit Message 規範

- **發版節點（固定格式）**：
  - `main` 正式版：`release: vX.Y.Z`（搭配 annotated tag `vX.Y.Z`，訊息 `Release vX.Y.Z`）
  - `rc` 先行版：`release: vX.Y.Z-(alpha|beta|rc).N`（搭配 annotated tag `vX.Y.Z-(alpha|beta|rc).N`）
  - **嚴禁**將發版節點標記為 `chore(release):`。
- **一般開發提交（Conventional Commits 1.0.0）**：`<type>(<scope>): <subject>`（英文祈使句、首字小寫、不加句號、主旨 ≤ 72 字元）。
  - 允許的 `<type>` 白名單：`feat`、`fix`、`refactor`、`perf`、`docs`、`test`、`build`、`ci`、`style`、`chore`、`revert`。
  - `<scope>` 僅限單一模組名；跨多模組變更直接省略 scope，不用逗號串接多 scope。
  - `develop` 推進下一開發版號固定為 `chore: bump develop version to vX.Y.Z-dev`。
- **分支回併**：使用具體的 Conventional Commit，例如 `chore: sync vX.Y.Z release into develop`。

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
.\ci\verify-local.ps1 -CheckBranch rc     # rc 發版預檢
.\ci\verify-local.ps1 -CheckBranch main   # main 發版預檢
```

```bash
# Linux / macOS / Git Bash
sh ci/verify-local.sh --fast
sh ci/verify-local.sh --check-branch main --integration --docker
```

---

## 發版步驟

### 1. 先行版發佈（`rc` 分支）

1. 在 `develop` 準備發版提交，更新 `CHANGELOG.md`、`RELEASE-NOTE.md` 並同步版號（以下以 `0.10.0-rc.1` 為例）：
   ```bash
   sh ci/bump-version.sh 0.10.0-rc.1
   ```
2. 在本機執行預檢（含整合測試）：
   ```powershell
   .\ci\verify-local.ps1 -CheckBranch rc -Integration
   ```
3. 確認本機測試通過；如需遠端 CI，手動執行 `ci.yml`。直接在本機以 `--no-ff` 合併至 `rc`，不得建立 PR：
   ```bash
   git fetch origin --tags
   git switch rc
   git merge --ff-only origin/rc
   git merge --no-ff develop -m "release: v0.10.0-rc.1"
   ```
4. 確認六處版號與 tag 順序後，在該發版節點建立 annotated tag，原子推送分支與 tag：
   ```bash
   RELEASE_RC_REF=refs/heads/rc sh ci/release-version.sh v0.10.0-rc.1
   git tag -a v0.10.0-rc.1 -m "Release v0.10.0-rc.1"
   git push --atomic origin rc v0.10.0-rc.1
   ```
5. `release.yml` 驗證分支、tag 與版號，測試及建置全部通過後發布 GitHub Pre-release 與 GHCR `:0.10.0-rc.1`、`:rc`。必須確認 workflow 成功與下載檔案、映像均可取得，才算完成發布。

### 2. 正式版發佈（`main` 分支）

1. 在 `develop` 準備正式版號、`CHANGELOG.md` 與 `RELEASE-NOTE.md`（以下以 `0.10.0` 為例）。若曾實際發布先行版，可採用已驗證的 `rc` 來源；不得為了流程編造 RC 歷史：
   ```bash
   sh ci/bump-version.sh 0.10.0
   ```
2. 在本機執行預檢（含整合測試）：
   ```powershell
   .\ci\verify-local.ps1 -CheckBranch main -Integration
   ```
3. 確認本機測試通過；如需遠端 CI，手動執行 `ci.yml`。直接在本機以 `--no-ff` 合併至 `main`，不得建立 PR：
   ```bash
   git fetch origin --tags
   git switch main
   git merge --ff-only origin/main
   git merge --no-ff develop -m "release: v0.10.0"
   ```
4. 確認六處版號與 tag 順序後，在該發版節點建立正式 annotated tag，原子推送分支與 tag：
   ```bash
   RELEASE_MAIN_REF=refs/heads/main sh ci/release-version.sh v0.10.0
   git tag -a v0.10.0 -m "Release v0.10.0"
   git push --atomic origin main v0.10.0
   ```
5. 發佈結果：
   - `release.yml` 驗證分支、tag 與六處版號，測試及建置全部通過後發布 GitHub Release（含 `SHA256SUMS` 與 release notes）與 GHCR `:0.10.0`、`:0.10`、`:latest`。必須確認 workflow 成功與下載檔案、映像均可取得，才算完成發布。
   - 若此次正式版有更新 `docs/website/**`，`pages.yml` 會自動建置並更新 GitHub Pages 操作手冊。
6. 將 `main` 以 `--no-ff` 回併 `develop`（例如訊息 `chore: sync v0.10.0 release into develop`），再推進下一版本的開發版號（例如 `sh ci/bump-version.sh 0.11.0-dev`，提交訊息 `chore: bump develop version to v0.11.0-dev`）。回併不得另建 PR。

### 3. Develop 測試快照（`develop` 分支）

1. 前往 GitHub Actions → **release-dev** → **Run workflow**，選擇 Branch 為 `develop`。
2. 依需求勾選 `publish_image`、`publish_binaries`、`publish_desktop`（預設僅推 GHCR `:dev` 與 `:dev-<sha>`）。

---

## GitHub Repository 一次性設定建議

推送 workflow 後，建議於 GitHub Repository Settings 完成以下保護與頁面設定：

1. **Branch Ruleset — `main`**：保留 Block force pushes 與 Block deletions。發版維護者必須有已授權的直接推送途徑；不得把建立 PR 設成自行發版的唯一途徑。若其他協作流程要求 PR／狀態檢查，需由維護者管理限定的發版權限，代理不得自行修改遠端保護規則。
2. **Branch Ruleset — `rc`**：同樣保護強制推送與刪除，並為發版維護者保留已授權的直接推送途徑；不得要求代理為了繞過權限問題自行建立 PR。
3. **Tag Ruleset — `v*`**：僅允許倉庫維護者建立 tag，並封鎖 update 與 deletion（確保已發佈 tag 不可竄改）。
4. **GitHub Pages**：前往 **Settings → Pages → Build and deployment → Source**，選擇 **GitHub Actions**。
