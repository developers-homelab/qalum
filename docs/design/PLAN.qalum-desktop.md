# PLAN — qalum Desktop

**狀態：** 已實作，進行最終本機建置驗證（2026-11-28）。實作設計見
[`DESIGN.qalum-desktop.md`](DESIGN.qalum-desktop.md)，驗證紀錄見
[`Desktop API／Remote／本機憑證`](../qc/2026-11-28-desktop-api-remote.md) 與
[`SDK／WSLg`](../qc/2026-11-28-desktop-sdk-wslg.md)。前置的 daemon M1–M5 已具備。
排程見 [`ROADMAP.md`](../../ROADMAP.md) 0.8.0。
**2026-11-28 改為 plugin：** 桌面版是 qalum 的 plugin，比照 Docker Desktop 與 Docker Engine：只透過 daemon API 溝通，
不附帶、不執行 CLI，不讀寫 qalum 的檔案；CLI 的安裝與 daemon 的開機啟動由 qalum 安裝腳本（`scripts/qalum-installer.ps1|sh`，Desktop 是它的 plugin）負責。
§1、§2、§4、§6、§9 中原本「附帶 CLI」「由桌面版啟動 daemon」「向 CLI 取得 socket」的內容已依此改寫。
**相關：** `DESIGN.qalum-cli.md` §5（daemon）· [`PLAN.qalum-daemon-api.md`](PLAN.qalum-daemon-api.md)

這份文件保留原始執行計畫；實作細節、Remote 與本機憑證的追加需求以 DESIGN 與 API 契約為準。

---

## 1. 模式：比照 Docker Desktop

桌面版是 qalum 的 plugin：它是 daemon 的另一個 client，只透過 daemon API 和 qalum 溝通，不附帶、不執行 CLI。
沒裝桌面版，CLI 照樣能用；沒裝 CLI，桌面版只提示執行 Qalum 安裝程式（2026-11-28 起，取代原本「安裝時附帶 CLI」）。

| Docker Desktop | qalum Desktop | 第一版 |
|---|---|---|
| Engine（啟動方式比照 Docker Engine：安裝時登記為開機啟動的服務） | daemon：狀態、版本、停止。由安裝程式以 `qalum daemon autostart enable` 設定開機啟動，桌面版不啟動它 | ✅ |
| Containers：列表、啟動／停止、logs | 通道：列表、connect／disconnect、logs | ✅ |
| Container 詳細資料 | 請求檢視與重播 | ✅（見 §4） |
| Sign in＋Docker Hub | 登入 server（device login） | ✅ |
| Settings、登入電腦時自動啟動 | 設定、登入電腦時自動啟動（預設關閉，和 Docker Desktop 相同） | ✅ |
| Notifications | 通道狀態變化時發原生通知 | ✅ |
| 系統匣 | 系統匣：狀態、快速 connect／disconnect、開啟主視窗、停止 daemon、結束 | ✅ |
| 組織管理（在網頁版 Admin Console） | server 的管理功能留在網頁 console，桌面版只提供「開啟 console」 | 連結 |
| Extensions（第三方擴充） | qalum 目前沒有第三方擴充點 | ✗ |
| Kubernetes／AI tools／Offload | 不適用 | ✗ |

## 2. 已定案的決定（2026-11-12 討論）

| 項目 | 決定 |
|---|---|
| 框架 | **Avalonia（C#）** |
| 外觀 | 三個平台的渲染結果要一致；不必和 console 的風格統一 |
| 整合 | 只走 daemon API（REST over IPC，見計畫 1） |
| 登入、依名稱連線 | 由 daemon 負責（計畫 1 的 M4、M5）。桌面版只負責顯示畫面、把使用者的輸入轉送給 daemon；它碰不到私鑰 |
| 開啟桌面版 | daemon 由安裝程式設定開機啟動（不閒置關閉）；沒在執行時桌面版請作業系統執行那個開機項目一次，並顯示狀態與處理方式，每隔幾秒重新連線（2026-11-30 DT-070，取代 2026-11-28 的「不啟動 daemon」；plugin 仍不執行 CLI） |
| 結束桌面版 | 保留 daemon，用 CLI 開的通道不受影響；系統匣選單另外提供「停止 daemon」 |
| 閒置關閉 | 桌面版一直開著一條 `/events` 訂閱連線，這段期間 daemon 不倒數；桌面版結束後恢復倒數 |
| 平台 | Windows、macOS、Linux |
| Mac | 手邊沒有 Mac：macOS 版只驗證建置成功，能不能執行記為**未驗證** |

## 3. 選型理由

| 選項 | 判斷 |
|---|---|
| **Avalonia** ✅ | 用 Skia 自己繪製畫面，三個平台長得一樣；有 DataGrid、TrayIcon 等現成元件。代價是 repo 要多一套 .NET 工具鏈 |
| Wails／Tauri（系統 WebView） | Windows 的 WebView2 是 Chromium，macOS 的 WKWebView 和 Linux 的 WebKitGTK 是 WebKit，渲染結果無法保證一致 |
| Electron | 畫面一致，但內嵌整個 Chromium，太肥 |
| Gio／Fyne（用 Go 自己繪製） | 畫面一致，但現成元件少，做管理介面的工作量大；Fyne 連 Windows 都需要 CGO |
| Go 編成 c-shared 給 C# 呼叫 | 不採用：Linux 上 .NET 和 Go 的 signal 處理會衝突，見計畫 1 §2 |

## 4. 我依模式推導的預設（開工前可以改）

2026-11-28 起，前三項改為下列決定（理由：桌面版是 plugin，只透過 daemon API 溝通，不假設 CLI 在自己旁邊）：

- **daemon 端點**：桌面版依 API 規格寫明的規則自己算出（CD-012），只由設定目錄決定、沒有覆寫變數（`QALUM_HOST`
  只是 API key 所屬的 server）：設定目錄是 `QALUM_CONFIG_HOME` 或 `~/.qalum`，Unix 為 `<設定目錄>/run/daemon.sock`，Windows 為由設定目錄
  推導的 named pipe。C# 移植 `SocketScope`，以共同的測試向量和 Go 核對；不問 CLI。
- **CLI**：桌面版不呼叫 CLI。只在 PATH（Windows 另含使用者／系統 PATH）檢查 `qalum` 是否存在，不執行它。
- **安裝位置**：CLI 由 qalum 安裝腳本放到系統上（PATH 上已有就沿用；否則 Windows `%LOCALAPPDATA%\Programs\qalum`、
  Linux／macOS `/usr/local/bin`，不能寫入又沒有 `sudo` 時 `~/.local/bin`），不放進桌面版的目錄。桌面版是 CLI plugin
  `qalum-desktop(.exe)`，安裝在 `<CLI 安裝目錄>/cli-plugins/`，`qalum desktop` 開啟它（2026-11-28 V7，取代原本的
  Windows `%LOCALAPPDATA%\Programs\QalumDesktop`）；macOS 的 `.app` 仍在 `/Applications/Qalum Desktop.app`，
  `cli-plugins` 內放指向其執行檔的 symlink；Linux 第一版用腳本。開發時 plugin 建置輸出到 `bin/cli-plugins/`
  （`desktop/scripts/publish-plugin.ps1`）。
- **從桌面版開新通道**：只支援使用者層級已存的連線，原因是專案層設定依工作目錄決定（CD-092）。已經在跑的通道全部都會
  顯示，用 CLI 開的、專案層的都算，也都能停止。
- **請求檢視**：第一版透過 `POST /inspector/sessions` 取得一次性連結，用系統瀏覽器開現有的檢視頁（CD-107 的防護不變）。
  原生的檢視畫面放到後續。
- **.NET 發佈方式**：self-contained，不用 NativeAOT。NativeAOT 不能跨作業系統編譯；不用它，6 個 RID 才能都在 Linux
  Docker 裡建置。

## 5. 架構

```text
desktop/
  global.json                 釘死 .NET 10 SDK
  src/Qalum.Api/           daemon API client，不依賴任何 UI
  src/Qalum.Desktop/       Avalonia app（Avalonia 釘死 12.1.x）
  tests/Qalum.Api.Tests/   OpenAPI example 契約測試、對真實 daemon 的整合測試
  tests/Qalum.Desktop.Tests/  Avalonia.Headless（xUnit）UI 測試
```

- **連線**：`HttpClient` 搭配 `SocketsHttpHandler.ConnectCallback`；Windows 連 `NamedPipeClientStream`，Linux／macOS 連
  `UnixDomainSocketEndPoint`。
- **版本協商**：比照計畫 1 §3.2，用 `/_ping` 協商。daemon 的 build 版本和桌面版不同時，提示使用者重啟 daemon。
- **規格**：model 依 `docs/api/qalum-daemon.yaml` 撰寫。契約測試使用和 Go 端同一批 example。

## 6. 里程碑（垂直切片）

| 里程碑 | 內容 | 完成條件 |
|---|---|---|
| D0 spike | 最小的 Avalonia app：系統匣圖示，加上一個顯示 `/info` 的視窗 | 實測並記錄到 `docs/qc/`：6 個 RID 都能在 SDK 容器裡建置成功；binary 大小、閒置記憶體、冷啟動時間；Windows 上能實際跑起來；WSLg 上能實際跑起來（WSLg 能不能用，需要實測） |
| D1 daemon 狀態 | 連上 daemon（2026-11-28 起不啟動它）、訂閱 `/events`、版本比對、系統匣狀態 | 桌面版開著時 `qalum daemon status` 顯示倒數已暫停；結束桌面版後 daemon 仍在跑，倒數恢復；daemon 沒在跑時桌面版只顯示狀態與處理方式 |
| D2 通道 | 通道列表、connect／disconnect | 從桌面版開的通道，用 CLI 的 `qalum ps` 看得到；用 CLI 開的通道，桌面版上也看得到 |
| D3 logs | 單一通道的 logs（含 follow） | 和 `qalum logs -f` 的內容一致 |
| D4 登入 | 顯示登入網址和 QR、輸入確認碼、替新 server 取名 | 對 runestone 實際登入成功（用 curl 經 console API 核准）；金鑰檔和 CLI `login` 寫入的位置相同 |
| D5 檢視與 console | 開啟檢視頁、開啟 console | 兩者都用系統瀏覽器開；檢視頁的一次性連結只能用一次 |
| D6 設定與通知 | 登入電腦時自動啟動、原生通知 | 三個平台各自驗證（macOS 除外，記為未驗證） |
| D7 打包 | 桌面版只建置單一執行檔 `qalum-desktop(.exe)`（CLI plugin，`qalum desktop` 開啟它）；安裝由 qalum 安裝腳本 `scripts/qalum-installer.ps1|sh` 以 plugin 安裝到 `<CLI 安裝目錄>/cli-plugins/`（2026-11-28：第一版用腳本）；release pipeline 附上 Desktop 套件 | 只在本地驗證，不發佈 |

## 7. 建置

- 用本機已有的 `mcr.microsoft.com/dotnet/sdk:10.0.402` 映像，掛載原始碼，NuGet 快取放在具名 volume（CLAUDE.md §8）。
  本機也裝了 .NET SDK 10.0.403。
- 6 個 RID 都用 `dotnet publish --self-contained`：win-x64、win-arm64、linux-x64、linux-arm64、osx-x64、osx-arm64。
- macOS 依 Avalonia 的文件，自己組出 `.app`（`Info.plist` 加上 `Contents/MacOS`），可以在任何作業系統上做。
- 簽章與公證需要 Mac，所以第一版不簽。Apple Silicon 會拒絕執行完全沒有簽章的 arm64 binary，因此在 Linux 建出來的版本
  能不能執行，必須實測；目前沒有 Mac，這一項記為未驗證。

## 8. 驗證

- **契約**：`dotnet test` 在 SDK 容器裡跑。
- **整合**：對用 repo 建出來的真實 daemon 測試；Windows 的 named pipe 在本機跑，unix socket 在容器裡跑。
- **端對端**：`runestone up` 之後，在 Windows 上用建置好的桌面版依序做：啟動 → 登入 → 連線 → 送一筆請求 → 開檢視頁
  → disconnect → 結束。過程中用 CLI 的 `qalum ps` 交叉比對，證明 CLI 和桌面版看到的是同一個 daemon。
- 每一輪結束都要停掉 scratch daemon 和 server，並檢查 `qalum*` 程序。

## 9. D0 之後要討論的

- 正式安裝程式與自動更新要用什麼（MSI、Inno Setup、Velopack、DMG、deb／rpm 等）。第一版先用 qalum 安裝腳本 `scripts/qalum-installer.ps1|sh`（2026-11-28）。

## 10. 發佈前要決定的（不影響開發）

- macOS 的簽章與公證：需要 Mac 和 Apple Developer 帳號。
- Windows 的程式碼簽章：沒有簽章的話，SmartScreen 會跳出警告。

## 11. 來源

- Avalonia TrayIcon：https://docs.avaloniaui.net/controls/navigation/trayicon
- Avalonia macOS 部署：https://docs.avaloniaui.net/docs/deployment/macos
- Avalonia Headless xUnit：https://docs.avaloniaui.net/docs/concepts/headless/headless-xunit
- Native AOT 不支援跨作業系統編譯：https://learn.microsoft.com/en-us/dotnet/core/deploying/native-aot/cross-compile
- Fyne 需要 CGO：https://docs.fyne.io/started/cross-compiling/ ；Gio：https://gioui.org/doc/install
- Docker Desktop Dashboard：https://docs.docker.com/desktop/use-desktop/ ；設定：https://docs.docker.com/desktop/settings-and-maintenance/settings/
