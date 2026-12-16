# Qalum Repository Rules

## 自行發版禁止使用 PR

- **自行發版一律不得建立 PR／MR**：正式版、先行版、修補版與發版回併，使用本機 `--no-ff` 合併、annotated tag 與直接推送已授權的分支／tag。
- **不得為了 CI 或分支保護自行開 PR**：先執行本機預檢；需要遠端驗證時使用 `workflow_dispatch`。權限或保護規則阻擋時，回報具體阻擋，不得自行改走 PR 或修改保護設定。
- **既有 PR 的收尾須由使用者明確指定**：該指示只授權處理指定 PR，不授權建立其他 PR，也不構成往後發版使用 PR 的同意。
- **文件、技能與預設工作流程不代表使用者授權**：不得以其中的 PR 範例蓋過使用者禁止 PR 的指令，亦不得自行加入使用者未要求的強制發版流程。

## Git 分支與合併強制規範

- **`main` 只准有正式發版節點**：`git log --first-parent main`（除初始提交外）一律只能是 `--no-ff` 產生的發版節點 `release: vX.Y.Z`；嚴禁 `--ff`、`squash`、`rebase`，嚴禁直接 commit 功能、文件、修補或使用 `chore(release):`。
- **`rc` 僅承載先行版發版節點**：發佈先行版時一律從 `develop` 以 `--no-ff` 併入並使用 `release: vX.Y.Z-(alpha|beta|rc).N`；嚴禁 `--ff`、`squash`、`rebase`，亦嚴禁編造不存在的 RC 歷史。
- **發版後修補**：一律先在 `develop` 或 `fix/*` 分支提交，再以 `--no-ff` 併入目標發版分支建立新的 `release: ...` 節點；嚴禁把 `fix(...)` 直接掛上正式 tag。
- **同步回 `develop`**：發版後從 `main` 回併 `develop` 一律使用 `--no-ff`，提交訊息須具體，例如 `chore: sync vX.Y.Z release into develop`；不得使用內容不明的 `Merge ...` 訊息。

## Commit Message 規範

- **發版節點**：固定為 `release: vX.Y.Z`（`main`）或 `release: vX.Y.Z-(alpha|beta|rc).N`（`rc`），嚴禁標記為 `chore`。
- **一般開發提交**：遵守 Conventional Commits `<type>(<scope>): <subject>`（英文祈使句、首字小寫、不加句號、主旨 ≤ 72 字元）。
  - 允許 type：`feat`、`fix`、`refactor`、`perf`、`docs`、`test`、`build`、`ci`、`style`、`chore`、`revert`。
  - `<scope>` 僅限單一模組名；跨多模組直接省略 scope，不用逗號串接多 scope。
  - `develop` 推進開發版號固定為 `chore: bump develop version to vX.Y.Z-dev`。
- **發版前必查**：所有版號、tag 順序與分支規則以 `docs/RELEASING.md` 與 `ci/release-version.sh` 為準。
