# Qalum Repository Rules

## Git 分支與合併強制規範

- **`main` 只准有正式發版節點**：`git log --first-parent main`（除初始提交外）一律只能是 `--no-ff` 產生的發版節點 `release: vX.Y.Z`；嚴禁 `--ff`、`squash`、`rebase`，嚴禁直接 commit 功能、文件、修補或使用 `chore(release):`。
- **`rc` 僅承載先行版發版節點**：發佈先行版時一律從 `develop` 以 `--no-ff` 併入並使用 `release: vX.Y.Z-(alpha|beta|rc).N`；嚴禁 `--ff`、`squash`、`rebase`，亦嚴禁編造不存在的 RC 歷史。
- **發版後修補**：一律先在 `develop` 或 `fix/*` 分支提交，再以 `--no-ff` 併入目標發版分支建立新的 `release: ...` 節點；嚴禁把 `fix(...)` 直接掛上正式 tag。
- **同步回 `develop`**：發版後從 `main` 回併 `develop` 一律使用 `--no-ff`，沿用 Git 原生訊息 `Merge branch 'main' into develop`，嚴禁自創 `merge:` 前綴。

## Commit Message 規範

- **發版節點**：固定為 `release: vX.Y.Z`（`main`）或 `release: vX.Y.Z-(alpha|beta|rc).N`（`rc`），嚴禁標記為 `chore`。
- **一般開發提交**：遵守 Conventional Commits `<type>(<scope>): <subject>`（英文祈使句、首字小寫、不加句號、主旨 ≤ 72 字元）。
  - 允許 type：`feat`、`fix`、`refactor`、`perf`、`docs`、`test`、`build`、`ci`、`style`、`chore`、`revert`。
  - `<scope>` 僅限單一模組名；跨多模組直接省略 scope，不用逗號串接多 scope。
  - `develop` 推進開發版號固定為 `chore: bump develop version to vX.Y.Z-dev`。
- **發版前必查**：所有版號、tag 順序與分支規則以 `docs/RELEASING.md` 與 `ci/release-version.sh` 為準。
