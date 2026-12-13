# Qalum Desktop

Qalum 的跨平台桌面 client：Avalonia 12.1.6、.NET 10、REST over 本機 IPC。

Desktop 是 qalum 的 **plugin**（定義見 [`GLOSSARY.md`](../docs/design/GLOSSARY.md) §3）：

- 只透過 daemon API（[`qalum-daemon.yaml`](../docs/api/qalum-daemon.yaml)，需要 API 1.2）和 qalum 溝通。
  不執行 `qalum` CLI，不讀寫 `~/.qalum`（或 `QALUM_CONFIG_HOME`）底下的任何檔案，也不讀目錄層設定
  （`.qalum/config`）或 compose 檔：把路徑交給 daemon（`dir`、`file`），由 daemon 解析；
  Desktop 自己的偏好設定（含資料夾清單）放在 `QALUM_DESKTOP_HOME`。
- 不附帶、不內嵌 CLI。把 CLI 裝到系統上、設定 daemon 開機啟動、升級與解除安裝，都是
  qalum 安裝腳本（[`scripts/qalum-installer.ps1`、`qalum-installer.sh`](../scripts/)）的工作，Desktop 不重做。
- 關閉 Desktop 會留下 daemon 與已開啟的通道。

`desktop/tests/Qalum.Desktop.Tests/PluginBoundaryTests.cs` 掃描 `desktop/src`：只有
`PlatformServices.cs`（開啟瀏覽器、送出通知、在檔案管理員中顯示 compose 檔、`qalum desktop` 時重新開啟 Desktop 自己）
可以啟動程序，而且它不得指名 `qalum`／`qalum.exe`。

## `qalum desktop`

Desktop 的執行檔是 CLI plugin `qalum-desktop`（Windows `qalum-desktop.exe`）。CLI 依序在設定的
`cliPluginsExtraDirs`、`<設定目錄>/cli-plugins`、`<CLI 執行檔實際所在目錄>/cli-plugins` 找 `qalum-<名稱>`，
以原本的參數執行它（第一個參數是 plugin 名稱）。Desktop 依第一個參數決定做什麼（`PluginCommandLine.Parse`，純函式，
有單元測試）：

| 參數 | 行為 |
|---|---|
| `qalum-cli-plugin-metadata` | stdout 印一行 JSON `{"SchemaVersion":"0.1.0","Version":"<版本>","ShortDescription":"Open Qalum Desktop","ShortDescriptions":{"en":"Open Qalum Desktop","zh-TW":"開啟 Qalum Desktop","ja":"Qalum Desktop を開く"}}`（非 ASCII 字元以 `\uXXXX` 寫出），exit 0，不初始化 Avalonia（CLI 列出 plugin 時用） |
| `desktop`（`qalum desktop`） | 以不帶參數的方式重新開啟自己（脫離終端機：Windows 經 shell 啟動、不繼承 handle，不出現主控台視窗；Linux／macOS 的標準輸入輸出接到立即關閉的 pipe），然後立刻 exit 0，終端機不被佔住 |
| `desktop --help`、`desktop -h` | stdout 印用法，exit 0 |
| `desktop` 加其他參數 | stderr 印 `✗ qalum desktop takes no arguments: …` 與用法，exit 2 |
| 其他（沒有參數、`--minimized`…） | 直接啟動（捷徑、launcher、開機啟動）：照常開視窗；`--minimized` 照舊只顯示在系統匣 |

`ShortDescriptions` 以 CLI 的語言標籤（`en`／`zh-TW`／`ja`）提供三語說明，由 CLI 依自己的語言挑選；`ShortDescription`
維持英文，CLI 的語言沒有對應項目時使用（plugin 讀不到 CLI 的語言設定）。整行 JSON 只含 ASCII，不受 stdout 字碼頁影響。
Windows 的 Desktop 是 GUI 執行檔；
CLI 的輸出是終端機時，Desktop 附加到 CLI 的主控台再輸出（輸出是 pipe 或檔案時直接寫入）。
`status`、`quit` 等子命令這一版不做。

## 找到 daemon

規則與 CLI 相同（CD-012），Desktop 自己算出端點，不問 CLI。端點只由設定目錄決定，沒有覆寫變數：daemon 只服務本機
擁有者、每個設定目錄一個，要連另一個 daemon 就換 `QALUM_CONFIG_HOME`。`QALUM_HOST` 只是 `QALUM_TOKEN`
所屬的 server（AUTH-092），Desktop 不讀它。

設定目錄是 `QALUM_CONFIG_HOME` 或 `~/.qalum`（取絕對路徑並正規化）：

- Linux／macOS：`<設定目錄>/run/daemon.sock`。超過 socket 路徑上限（Linux 107、macOS 103 bytes）時顯示錯誤，
  請改用較短的 `QALUM_CONFIG_HOME`。
- Windows：`\\.\pipe\qalum-daemon-<scope>`，`<scope>` 是設定目錄路徑 SHA-256 的前 8 個十六進位字元。

Desktop 和 CLI 必須用同一個設定目錄，才會連到同一個 daemon。以 scratch `QALUM_CONFIG_HOME` 啟動的視窗
不會顯示平常 CLI 的資料。`QALUM_DESKTOP_HOME` 只影響 Desktop 偏好設定，不會切換 daemon。
「設定」頁顯示 daemon 回報的設定目錄、daemon PID、端點，以及 PATH 上找到的 CLI 路徑，可用來核對來源。

## daemon 沒有在執行時

daemon 由安裝程式設定為開機啟動（`qalum daemon autostart enable`，開機啟動的 daemon 不會閒置關閉）。
Desktop 啟動時連不上 daemon，會請作業系統執行這個開機項目一次（DT-070）；Desktop 不執行 CLI：

- Windows：工作排程器的 `\qalum\daemon-<scope>`。
- Linux：systemd user unit `qalum-daemon-<scope>.service`（`systemctl --user start`）。
- macOS：LaunchDaemon 只有 root 能啟動，Desktop 只說明 `sudo launchctl kickstart system/net.qalum.daemon.<scope>`。

離線區塊說明結果（正在啟動、沒有登記開機項目、沒有權限、需要系統管理員、失敗原因），附 `qalum daemon start` 與重新開機的
做法，並有「啟動 daemon」按鈕（系統匣也有）可以再要求一次。Desktop 每 3 秒重新連線，daemon 出現後自動接上。
daemon 的 API 版本太舊（低於 1.2）或 Desktop 太舊時，畫面說明該更新哪一邊。「停止 daemon」是設定頁與系統匣的明確操作，
需要確認；停止後 Desktop 不會自動再啟動它。

## 確認 CLI 已安裝

Desktop 在 PATH 找 `qalum`（Windows 是 `qalum.exe`，另外也看登錄中的使用者與系統 PATH，涵蓋安裝程式在
Desktop 啟動後才加上的目錄）。只檢查檔案**存在**，不執行它；相對路徑的 PATH 項目略過，所以不會找到
工作目錄或 Desktop 自己旁邊的檔案。依據是使用者需求：plugin 不假設 CLI 和自己在同一目錄，要先確認 CLI 已安裝在系統上。

找不到時顯示「找不到 qalum CLI，請執行 Qalum 安裝程式。」，不阻擋 daemon API 的操作。

## 功能

工作區包含通道、已存連線、資料夾、連線組、Remote、伺服器與金鑰、設定，全部經 daemon API：

- **通道**：列出 daemon 的全部執行中通道（含 CLI、目錄層設定與連線組開啟的），connect／disconnect、日誌、開啟請求檢視頁。
  以相同設定來源執行 `qalum ps` 應看到同一組通道。連線組的通道依 `TunnelInfo.stack` 歸在「連線組 <名稱>」標題下，
  列上顯示 compose 檔中的短名稱，完整通道名稱（`<連線組>-<連線>`）在提示文字。
- **已存連線**：新增、編輯、刪除使用者層的連線（`POST`／`PUT`／`DELETE /connections/{name}`），欄位與
  `qalum config connection add|modify --global` 相同，含重啟政策與請求記錄上限。列表對照
  `qalum config connection list --global --json`；未加 `--global` 的 CLI 可能合併目前目錄的目錄層設定。
  編輯時可以改名稱：儲存時先 `POST /connections/{name}/rename` `{"name": "<新名稱>"}`（同
  `qalum config connection rename <舊名> <新名> --global`），成功後再以新名稱 `PUT /connections/{新名稱}` 其他欄位。
  該連線有通道執行中時名稱欄位停用（daemon 會以 `409 tunnel_running` 拒絕），請先停止通道；新名稱已被使用
  （`409 connection_exists`）或不合法（`400 bad_request`）時表單不關閉並顯示原因。改名成功但其他設定被拒時，
  表單說明「名稱已改為 X，其他設定未儲存」並改為編輯新名稱。改名會一併搬移 Remote 的允許／排除紀錄與 daemon 的
  停止紀錄；主控台會把改名後的連線視為另一條（RM-031）。
  「連線使用的伺服器」下拉選單跟著預設 server 走：預設改變時（Desktop 的「設為預設」、CLI 的
  `qalum config server use`，經 `config/changed/servers` 事件）切到新預設；手動選的 server 只用於當下的「連線」，
  不會改預設，預設改變或該 server 被移除時回到預設。系統匣的快速連線一律經預設 server。
- **資料夾**：目錄層設定（`.qalum/config`）的讀寫，等於在那個目錄執行 CLI。「＋ 加入資料夾」選一個目錄，daemon 往上找
  目錄層（`GET /local-config?dir=`），Desktop 把找到的根目錄存進自己的 `settings.json`；找不到時確認視窗顯示要建立的
  檔案完整路徑，同意才建立（`POST /local-config`，同 `qalum config init`）。每個資料夾列出合併後的連線與 server
  （`?dir=`），標出各自來自「目錄層」或「使用者層」；新增寫目錄層（`scope=local`），編輯、改名、刪除寫回原本那一層
  （`scope=local`／`global`），「設為這個資料夾的伺服器」寫目錄層的 `currentServer`。裝置金鑰與個人設定不會寫進目錄層。
  連線表單在目錄層多了「自動 port」（子目錄、port 範圍）。「連線」以 `POST /connections/{name}/connect?dir=` 開啟（背景
  執行）；找到多個候選服務時列出 port、PID、行程、工作目錄讓你選，再帶 `pid` 送一次。daemon 不監看目錄層，所以這一頁
  開著時 Desktop 每 3 秒自行重讀。「從清單移除」只改 Desktop 的清單。
- **資料夾與連線組的版面**：比照 Docker Desktop 的 compose 專案，一張可展開／收合的表（名稱、伺服器、狀態、操作）。操作欄是
  與標頭對齊的三個固定位置：開／停（▶ 綠色、■ 紅色）、▾（連線組的 profile）、「⋯」選單（在檔案總管中顯示、複製路徑、
  從清單移除、移除、編輯、刪除等）。完整路徑在名稱欄的提示文字，頁面說明在標題旁的 ⓘ。
- **連線組**：比照 Portainer 的 stacks。「＋ 加入」選 `qalum-compose.yaml`（`POST /stacks`）；`qalum compose up` 開過的
  連線組也自動列出（`GET /stacks`）。每個連線組顯示名稱、compose 檔、伺服器、檔案的錯誤與各連線的狀態、公開網址；▶ 開啟
  （一律在背景執行；▾ 勾選 profile 再開）、■ 關閉、單一連線的 ▶／■、「移除」（先關閉再取消登記，compose 檔不動）。多個候選
  服務時同上選擇；server 沒登入時開登入視窗。「在檔案總管中顯示」（Windows Explorer 選取檔案、macOS Finder、Linux 開所在目錄）
  只在檔案存在時可按，絕不以預設程式開啟 compose 檔；「複製路徑」複製完整路徑。Remote 不處理連線組。
- **伺服器與金鑰**：上方清單、下方是所選 server 的詳細資料（金鑰種類、金鑰 ID、SHA256 指紋、帳號、問題說明）。
  每列只有依狀態的一個主要動作（尚未登入：登入；等待核准、金鑰無法使用：重新登入；已核准：無），其餘收在「⋯」選單：
  開啟主控台（該 server 的）、切換帳號／換新金鑰、登出並移除金鑰（`DELETE /credentials/{server}`）、編輯位址、
  設為預設（`PUT /current-server`）、移除 server，只列出適用的項目。側欄「開啟 Console」一律開預設 server 的主控台；
  沒有預設 server 時切到伺服器頁。「＋ 新增伺服器」可勾選「新增後立即登入」（預設勾選）。移除 server 不動金鑰，同 CLI。
  金鑰的取用、建立、撤銷與刪除都在 daemon；登出時本機已移除但 server 撤銷失敗，會保留警告。
- **Remote**：比照伺服器頁，上方清單、下方是所選 server 的詳細資料。清單每列只有名稱、網址、狀態（已連線、連線中、
  重新連線中、已停用、尚未配對）與有錯誤時一行中文摘要，沒有按鈕。詳細資料有「Remote」與「允許遠端管理連線」兩個開關
  （後者決定 server 能否從主控台新增／修改／刪除這台電腦的使用者層連線，預設關閉）、「配對這台電腦」（只在尚未配對時
  出現）、狀態、裝置 ID、最後錯誤，以及這台 server「可操作的已存連線」表格（連線名稱、目標、「允許」開關；該 server
  無法操作的連線，開關停用並列出原因）。切換開關沿用原本的確認文字；取消、daemon 回錯（原因顯示在頁首錯誤列）或忙碌時，
  開關回到 daemon 回報的狀態。最後錯誤依 daemon 的 `last_error` 辨識常見原因並以中文說明：server 拒絕（附 HTTP 狀態碼）、
  連不到 server、這台電腦可能離線、配對被撤銷、尚未配對；其他一律寫「無法連上 Remote」，daemon 的原文收在可展開的
  「詳細」。開關可用鍵盤操作（Tab 移到開關、Space 切換），每個開關都有無障礙名稱（例如「work 的 Remote」）。
- **設定**：資料來源、Desktop 偏好、daemon 版本與停止、診斷（`GET /diagnostics`，`qalum doctor` 中 daemon 能做的檢查）。
- **語言**：側欄底部（以及登入視窗）的語言選單，English／繁體中文／日本語，與 CLI、主控台相同的三種。選擇後立即套用，
  存在 Desktop 自己的偏好設定（`QALUM_DESKTOP_HOME` 的 `settings.json`）；沒選過時依作業系統的顯示語言決定。
  Desktop 是 plugin，不讀 CLI 設定檔的 `language`。登入與請求檢視頁也用這個語言向 daemon 要求訊息。
  介面文字在 `src/Qalum.Desktop/Localization/<語言>.json`，新增文字時三個檔案都要加同一個鍵（測試會檢查）。

畫面依 daemon 的 `/events` 更新：`config`（servers／connections／stacks）、`credentials`、`remote` 事件只重新載入對應資料；
CLI 或手動改使用者層設定檔，daemon 偵測到後也會送出事件（目錄層設定不在此列，見上方「資料夾」）。

右上角「外觀」開啟獨立對話框，提供與主控台同步的台灣穿山甲四時光影主題（自動／依當地時間／清晨・回巢／白天・巢中睡覺／傍晚・甦醒／夜晚・起床活動）以及動態效果開關。洞穴場景以原生 Avalonia `DrawingContext` 與分層插畫繪製，沒有嵌入 WebView。選擇「依當地時間」時，與主控台相同：依作業系統的時區（時區只是固定偏移時，再用作業系統的國家／地區）推估地點，使用共用時區表 `web/console/src/timezone-points.json` 與太陽高度角公式判定四時階段，不使用裝置定位也不需要網路；同時依解析出的四時階段切換整份 WCAG 2.2 AA 語意色票。

## 開發

介面沿用 Web Console 的分組導覽、線條圖示與語意色彩。標頭以原生向量山景整合共用穿山甲圖層，
清晨與黃昏各自使用不同的光影漸變；「外觀」維持右上角的獨立對話框。
設定頁依資料來源、啟動行為、daemon 與診斷分成卡片，功能與 daemon API 邊界保持一致。

需求：`desktop/global.json` 指定的 .NET SDK（支援 `latestMajor` 向上相容）。封裝腳本另使用 Python 3 標準函式庫
（Windows 使用 `python`，不使用 `python3` WindowsApps alias）。

```powershell
cd desktop
dotnet test Qalum.Desktop.slnx
dotnet run --project src/Qalum.Desktop
```

Desktop 本身不需要 CLI；要有 daemon 才能操作，請先以已安裝的 qalum 執行 `qalum daemon start`，
或用 `QALUM_CONFIG_HOME` 指向 scratch daemon。

API、UI headless 與 platform 測試都包含在 solution。真實 daemon 整合測試（`RealDaemonTests`）以
`QALUM_DESKTOP_TEST_CLI` 指定 repo 建出的 CLI 絕對路徑：**只有測試工具**用它在獨立設定目錄啟動測試用 daemon，
測試結束時停止並清理；Desktop 程式本身不使用這個變數。未設定時這些測試略過。

```powershell
go build -o <scratch>\qalum.exe ./cmd/qalum   # 在儲存庫根目錄
cd desktop
$env:QALUM_DESKTOP_TEST_CLI = '<scratch>\qalum.exe'
dotnet test Qalum.Desktop.slnx --filter RealDaemonTests
```

平台 runtime 測試另以 `QALUM_DESKTOP_PLATFORM_SMOKE=1` 明確啟用，
使用 `--filter FullyQualifiedName~PlatformRuntimeTests` 執行。Linux 僅寫入獨立 XDG 暫存目錄；
Windows 暫時驗證 `QalumDesktop` 的 HKCU Run 值並於 finally 還原原值與型別。
Windows 通知 smoke 只確認自己的 helper exit code，實際顯示需另行視覺驗證。

## 建置

建置只產生 Desktop 的單一執行檔（self-contained、`PublishSingleFile`、原生程式庫自解壓、非 NativeAOT），
不建置、不複製 CLI。

```powershell
# 六種 RID：測試、單一執行檔 publish、Desktop 套件與 SHA256SUMS。
./desktop/scripts/build.ps1
# 只建本機 Windows x64，略過測試。
./desktop/scripts/build.ps1 -Runtime win-x64 -SkipTests
```

```sh
# Linux 容器或 CI（.NET SDK 10.0.404）
sh desktop/scripts/publish.sh
python desktop/scripts/package.py
```

六種 RID：`win-x64`、`win-arm64`、`linux-x64`、`linux-arm64`、`osx-x64`、`osx-arm64`。輸出在 `desktop/artifacts/`
（已排除版本控制）：`publish/<rid>/` 是單一執行檔，`packages/qalum-desktop-<版本>-<平台>.zip|.tar.gz` 加 `SHA256SUMS`。
套件名稱的平台和 release 的其他附件一樣是 `windows|linux|darwin`-`x64|arm64`（不是 RID），Windows 是 `.zip`、其他是
`.tar.gz`；`package.py --output <目錄>` 把套件寫到該目錄、不寫 `SHA256SUMS`（release pipeline 用它把套件放進
`.release/files/`，和 CLI、server 共用一份 `SHA256SUMS`）。
Windows 套件只有 `qalum-desktop.exe`；Linux 只有 `qalum-desktop`（0755）；macOS 是
`Qalum Desktop.app/Contents/{MacOS/qalum-desktop, Info.plist}`（`CFBundleExecutable` 是 `qalum-desktop`）。
`package.py` 在 publish 目錄出現 `.pdb` 以外的其他檔案時失敗，擋下非單一執行檔的輸出。

只有 publish 出的檔案改名為 `qalum-desktop(.exe)`（`Qalum.Desktop.csproj` 的 `NameThePublishedExecutableAsAPlugin`，
publish 之後改名）；組件名稱仍是 `Qalum.Desktop`，所以資源 URI（`avares://Qalum.Desktop/...`）不變，`dotnet build`
／`dotnet run` 的輸出也仍是 `Qalum.Desktop(.exe)`。單一執行檔用任何檔名都能執行。

### 開發慣例：`bin/cli-plugins/`

每個 plugin 的建置把 `qalum-<名稱>(.exe)` 輸出到儲存庫的 `bin/cli-plugins/`，和 `bin/qalum(.exe)` 並列；CLI 會在
`<CLI 執行檔所在目錄>/cli-plugins` 找到它，`bin\qalum desktop` 就開啟這份 Desktop。

```powershell
# 本機 RID 的單一執行檔 publish 到 desktop/artifacts/plugin/<rid>/，再複製成 bin/cli-plugins/qalum-desktop(.exe)。
./desktop/scripts/publish-plugin.ps1
# 指定目錄或 RID
./desktop/scripts/publish-plugin.ps1 -Destination D:\scratch\cli-plugins -Runtime win-x64
```

它不跑測試、不封裝、不建 CLI。Desktop 正從目的地執行中時 Windows 不能覆寫檔案：腳本失敗並保留舊檔，關閉該 Desktop
後再執行。

`QALUM_DESKTOP_RIDS` 可限制 `publish.sh` 的 RID（空白分隔）；`QALUM_DESKTOP_BUILD_DIR` 可覆寫 MSBuild 中間輸出目錄
（預設 `desktop/artifacts/build`，與本機 Debug 的 `bin/obj` 分開）。版本取自 `internal/cli/commands/root.go` 的版本預設值，
也可用 `build.ps1 -Version 0.8.0-dev` 或 `publish.sh 0.8.0-dev` 指定。

## 安裝

Desktop 套件不含 CLI，也不含安裝腳本。tag 觸發的 release pipeline 把六個平台的 Desktop 套件附在 GitHub release
（和 CLI 同一份 `SHA256SUMS`），由 qalum 安裝腳本 `scripts/qalum-installer.ps1`／`qalum-installer.sh`
當成 plugin 安裝（`-Plugins desktop`／`--plugins desktop`）。腳本一定先安裝或升級 CLI、執行
`qalum daemon autostart enable`（權限不足時印出需以系統管理員執行的確切指令，其他步驟照做），再把 Desktop 裝到
CLI 旁邊的 `cli-plugins`：`<CLI 安裝目錄>/cli-plugins/qalum-desktop(.exe)`（CLI 經 symlink 找到時是實際檔案的目錄；
需要時和 CLI 一樣用 `sudo`），`qalum desktop` 由此找到它。

- Windows：`<CLI 目錄>\cli-plugins\qalum-desktop.exe`、指向它的開始功能表捷徑 `Qalum Desktop.lnk`、HKCU 解除安裝
  項目 `QalumDesktop`（`InstallLocation` 是 `cli-plugins`，`UninstallString` 執行複製到 CLI 目錄的
  `qalum-installer.ps1 -Uninstall desktop`；`cli-plugins` 只放 plugin）。
- Linux：`<CLI 目錄>/cli-plugins/qalum-desktop` 與指向它的 `${XDG_DATA_HOME:-~/.local/share}/applications/qalum-desktop.desktop`
  launcher；以要使用它的使用者執行（root 拒絕，launcher 是每使用者的）。
- macOS：`/Applications/Qalum Desktop.app`（Finder、Launchpad、Spotlight 找應用程式的位置），`cli-plugins` 內放
  指向 `Qalum Desktop.app/Contents/MacOS/qalum-desktop` 的 symlink。

Desktop 執行中時安裝與解除安裝都拒絕。解除安裝只刪安裝程式放的檔案，`cli-plugins` 空了才刪。解除安裝用 `-Uninstall desktop`／`--uninstall desktop`；用法與選項見
[`docs/cli/README.md`〈安裝腳本〉](../docs/cli/README.md#安裝腳本)。

第一版是腳本，不做 MSI、DMG、deb／rpm、簽章、公證或自動更新。Desktop 在 CI 的測試、建置與封裝只在 tag 觸發的
release pipeline 裡執行（`desktop binaries`、`desktop release files`，見 `docs/RELEASING.md`），沒有分支 push 觸發的
pipeline；它不設 `QALUM_DESKTOP_TEST_CLI`，所以啟動真實 daemon 的 `RealDaemonTests` 在 CI 略過，在本機執行。

設計見 [`DESIGN.qalum-desktop.md`](../docs/design/DESIGN.qalum-desktop.md)。
