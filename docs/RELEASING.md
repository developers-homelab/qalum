# 發版流程

發版由 git tag 驅動：推上符合規則的 tag 之後，GitHub Actions 依 [`.github/workflows/release.yml`](../.github/workflows/release.yml) 檢查版號、執行測試、建置各平台執行檔與 Desktop 套件、發佈至 **GitHub Releases**，並推送多架構容器映像至 **GHCR**（`ghcr.io/developers-homelab/qalum-server`）。

## 版號規則

版號為 `<主版號>.<子版號>.<修正版號>`。CLI、compose plugin、Desktop 與 server 共用同一版號，每次發版同步發佈：

- **主版號**：相容性變更。**子版號**：功能變更。正式發版為 `X.Y.0`。
- **修正版號**：bug 修正，在已發的 `X.Y` 上遞增 `Z`（`X.Y.Z`）。
- **beta**：`X.Y.0-beta.N`，N 自 1 起算，排在 `X.Y.0` 之前。

原始碼共有四處宣告下一個目標版號（`v<X.Y.Z>-dev`），release 建置時以 `-ldflags -X` 或 MSBuild 屬性蓋上正式版號：

| 元件 | 版號位置 | 檢查方式 |
|---|---|---|
| `qalum` | [`internal/cli/commands/root.go`](../internal/cli/commands/root.go) | `qalum version` |
| `qalum-compose` | [`cmd/qalum-compose/main.go`](../cmd/qalum-compose/main.go) | `qalum-compose qalum-cli-plugin-metadata` |
| `qalum-server` | [`cmd/qalum-server/main.go`](../cmd/qalum-server/main.go) | `qalum-server -version` |
| `qalum-desktop` | [`desktop/src/Qalum.Desktop/Qalum.Desktop.csproj`](../desktop/src/Qalum.Desktop/Qalum.Desktop.csproj) | `<InformationalVersion>` |

## Tag 規則

| tag | 發版版本 | 原始碼必須是 |
|---|---|---|
| `X.Y` 或 `X.Y.0` | `X.Y.0` | `vX.Y.0-dev` |
| `X.Y.0-beta.N` | `X.Y.0-beta.N` | `vX.Y.0-dev` |
| `X.Y.Z`（Z ≥ 1） | `X.Y.Z` | `vX.Y.Z-dev` |

不加 `v` 前綴。規則由 [`ci/release-version.sh`](../ci/release-version.sh) 驗證，情境測試見 [`ci/test/release-version.sh`](../ci/test/release-version.sh)。

## 發版步驟

1. 確認四處原始碼版本均為目標 `v<X.Y.Z>-dev` 並已更新 `CHANGELOG.md`。
2. 在本機執行完整測試（含整合測試與 Desktop 測試）：
   ```bash
   go test -count=1 ./...
   go test -count=1 -tags integration ./...
   dotnet test desktop/Qalum.Desktop.slnx
   ```
3. 確認 `main` 分支最新 commit 通過 GitHub Actions `ci.yml`。
4. 在 `main` 打上 tag 並推送：
   ```bash
   git tag 0.8.0
   git push origin 0.8.0
   ```
5. 等待 `.github/workflows/release.yml` 完成：
   - 附件發佈至 `https://github.com/developers-homelab/qalum/releases/tag/<tag>`（含 `SHA256SUMS` 與 `RELEASE-NOTE.md`）。
   - 多架構映像（`linux/amd64`、`linux/arm64`）推送至 `ghcr.io/developers-homelab/qalum-server:<版本>`（以 `X.Y` tag 發版時同步標記 `X.Y` 與 `X.Y.0`）。
6. 發版完成後將四處原始碼版號推進至下一版本的 `-dev`。
