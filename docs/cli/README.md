# Qalum CLI

`qalum` 把你本機上的一個服務，透過 qalum server 變成一個公開可達的網址。

它從你的機器主動建立一條 WebSocket 通道連到 server，公開請求由 server 沿著這條
通道送回來、再轉發到 `127.0.0.1:<port>`。因為連線是由內往外建立的，你不需要開任何
對外的防火牆連接埠，也不需要固定 IP。

```
公開請求 ──▶ qalum server ──WebSocket──▶ qalum ──▶ 127.0.0.1:3000
```

## Quick start

兩個指令：登入一次，然後開通道。不必先寫任何設定。

開始之前要有：

- `qalum` 已經在 `PATH` 上（見〈安裝〉）
- server 的位址，這裡假設是 `https://control.example.com`
- 這台 server 的 web console 帳號：登入時要在瀏覽器上核准這台機器
- 本機一個在跑的服務，這裡假設是 `localhost:3000`

```bash
# 1. 登入：開瀏覽器讓你核准這台機器；核准後這台 server 存成 work，並成為目前的 server
qalum login https://control.example.com --name work

# 2. 開通道：把 localhost:3000 公開成 myapp
qalum connect myapp --app myapp --service-port 3000
```

**1. 登入。** `login` 印出一段網址並開啟瀏覽器：

```
To authorise this machine, open:

    https://control.example.com/console/devices/approve?handle=...

It should show the key fingerprint SHA256:...
```

在頁面上登入 console、核對指紋與這裡印出的一致，按下核准。`login` 會說明這台機器以哪個帳號的身分運作：

```
Registered laptop with work as device key 3f9c…
This machine acts as morgan (Morgan Chen): every tunnel it opens is recorded under that account.
```

- SSH 進遠端機器時開不了瀏覽器，把網址複製到自己的瀏覽器開就好；加 `--no-browser` 則只印網址。
- 透過 AnyDesk、NoMachine 等遠端桌面操作、網址複製不出來時，加 `--qrcode`：網址下方會多一個 QR code，
  用手機掃描後在手機上核准，這台機器不會開瀏覽器。
- 帳號開了確認碼的話，核准後頁面會顯示一組碼，照提示在終端機輸入（見〈登入〉）。
- 登入只要做一次。金鑰存在 `~/.qalum/keys/`，之後的 `connect` 都用它。

**2. 開通道。** `connect` 預設在前景執行：

```
  server    work (https://control.example.com)
  app       myapp
  public    https://myapp.tunnel.example.com
  forward   → http://127.0.0.1:3000

  ⚠  the upstream is now publicly reachable; anyone with the URL can reach it

  connected · attached · Ctrl-C closes the tunnel
```

`public` 就是公開網址，任何拿到它的人都打得到你的服務。最後一行的 `attached` 表示通道跟著這個指令活，
Ctrl-C 就關掉。

- 不加 `--app` 時，server 配一個隨機的名稱。想要的名稱拿不到時會失敗（exit 5），換一個 `--app` 再試
  （見〈名稱被佔用時〉）。
- 在終端機裡，通道建好之後會問要不要把這筆連線存起來，回答 `y` 就存。存了之後只打名稱就能開：

  ```bash
  qalum connect myapp
  ```

  臨時要換設定（例如這次轉發到 8080），直接在後面加旗標。只影響這一次，不會寫回設定，沒給的照存好的值
  （見〈臨時覆蓋已存的設定〉）：

  ```bash
  qalum connect myapp --service-port 8080
  ```

- 想讓通道留著、指令馬上結束，加 `-d`，最後一行會變成 `connected · detached · qalum ps`。之後用
  `qalum ps` 看、`qalum disconnect myapp` 關。

連不上或開不起來時，先跑 `qalum doctor`（見〈診斷〉）。CI 等無人機器不用 `login`，改用 API key（見〈CI 與自動化〉）。

## 安裝

三種方式擇一：

- **安裝腳本**（建議）：自動判斷平台、從 GitHub Releases 下載、驗證 hash、安裝或原地升級，見下面〈安裝腳本〉。
- **下載執行檔。** 從 GitHub Releases（`developers-homelab/qalum`）下載各平台的 `qalum-<版本>-<平台>`（Windows 是 `.exe`）。
  下載後改名成 `qalum`、放進 `PATH`；Linux 與 macOS 要先 `chmod +x`，macOS 從瀏覽器下載的檔案還要先
  `xattr -d com.apple.quarantine qalum`（檔案沒有經過 Apple 公證）。
- **從原始碼建置**（Go 1.27+）：

  ```bash
  go build -o bin/qalum ./cmd/qalum
  ```

  把產生的執行檔放進 `PATH` 就可以了。

CLI 是單一執行檔，不需要任何外部相依。

### 安裝腳本

repo 的 `scripts/` 有兩支腳本：Linux 與 macOS 用 `qalum-installer.sh`，Windows 用 `qalum-installer.ps1`（同步發佈於 GitHub Pages 短網址 `install.sh`／`install.ps1`）。安裝、
升級、解除安裝 qalum 與它的 plugin（`desktop`、`compose`）都用同一支，直接從 GitHub Releases 公開下載、免登入：

```bash
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --plugins desktop,compose
```

```bash
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --no-plugins --version v0.8.0
```

Windows 在之後要用 qalum 的那個 PowerShell 裡直接執行（免手動下載檔案、免調整執行原則）：

```powershell
# 互動挑選 plugin
irm https://developers-homelab.github.io/qalum/install.ps1 | iex

# 一行自動化安裝（透過環境變數指定 plugin 或版本）
$env:QALUM_PLUGINS='desktop,compose'; irm https://developers-homelab.github.io/qalum/install.ps1 | iex
$env:QALUM_NO_PLUGINS='1'; $env:QALUM_VERSION='v0.8.0'; irm https://developers-homelab.github.io/qalum/install.ps1 | iex
```

若改為手動下載本機腳本執行，亦可使用：

```powershell
Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force; .\qalum-installer.ps1 -Plugins desktop
```

```powershell
Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force; .\qalum-installer.ps1 -NoPlugins -Version v0.8.0
```

這樣腳本跑在目前這個 PowerShell 裡，它加進 `PATH` 的目錄在這個視窗馬上生效，裝完就能打 `qalum`。
`Set-ExecutionPolicy -Scope Process` 只影響這個 PowerShell，關掉視窗就恢復，不改系統設定。Windows PowerShell 5.1
與 PowerShell 7 都能執行。

也可以用 `powershell -ExecutionPolicy Bypass -File qalum-installer.ps1`（例如從 cmd 或 Git Bash 執行），但它會另外
啟動一個 PowerShell，腳本對 `PATH` 的修改留在那個 PowerShell 裡，**原本的視窗不會生效**，要開新的終端機。任何腳本都
改不了啟動它的那個 shell 的環境變數，Linux、macOS 的 `sh qalum-installer.sh` 也一樣：預設裝到的 `/usr/local/bin`
本來就在 `PATH` 上，所以裝完就能用；只有改裝到 `~/.local/bin`、而它又不在 `PATH` 上時，腳本會印出要自己加的那一行。

**「並未數位簽章。您無法在目前的系統上執行此指令碼」**：腳本沒有程式碼簽章（release 的 `.exe` 也沒有）。從瀏覽器
下載的檔案帶有「來自網際網路」的標記，執行原則是 `RemoteSigned` 時（PowerShell 7 與 Windows Server 的預設）就會被擋；
Windows 用戶端上 5.1 的預設 `Restricted` 則是所有腳本都不能執行。兩種做法擇一：

- 用上面的 `Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force; .\qalum-installer.ps1` 執行
  （或 `-ExecutionPolicy Bypass -File`）。只影響這個 PowerShell，不改系統設定。
- 先移除下載標記，之後就能直接執行：

  ```powershell
  Unblock-File .\qalum-installer.ps1
  ```

  ```powershell
  .\qalum-installer.ps1 -Plugins desktop -Version 0.5.0
  ```

  `Restricted` 的機器上這一招不夠，還是要用 `Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force`。

`Get-ExecutionPolicy -List` 的 `MachinePolicy` 或 `UserPolicy` 不是 `Undefined` 時，執行原則由群組原則決定，
`-ExecutionPolicy Bypass` 不會生效；這時請找管理這台電腦的人，或在 Linux／macOS 上改用 `qalum-installer.sh`。

| 選項（sh／ps1） | 作用 |
|---|---|
| `--plugins <名稱>`／`-Plugins <名稱>` | 和 CLI 一起安裝或升級的 plugin：`desktop`、`compose`。多個用逗號分隔 |
| `--no-plugins`／`-NoPlugins` | 只安裝或升級 CLI；已經裝的 plugin 不動 |
| `--version <版本>`／`-Version <版本>` | 安裝指定的 release：`v0.8.0`、`0.8.0`、`v0.8.1`、`v0.8.0-rc.1`（開頭 `v` 可省略，支援 `-alpha.N`／`-beta.N`／`-rc.N`）。沒有指定時安裝最新的正式 GitHub Release |
| ／`-NoModifyPath` | 只有 ps1：全新安裝時不把安裝目錄加進使用者的 `PATH` |
| `--no-completion`／`-NoCompletion` | 裝完不設定 Tab 補全（不會改 shell 的啟動檔或 PowerShell profile） |
| `--uninstall [名稱…]`／`-Uninstall [名稱…]` | 解除安裝後面列出的 plugin；CLI、daemon、設定都留著。見〈解除安裝〉 |
| `--all`／`-All` | 和 `--uninstall` 一起用：所有 plugin 與 CLI 一起移除 |
| `--force`／`-Force` | 和 `--uninstall --all` 一起用：不詢問，執行中的 daemon 直接停止。不能互動時必須加 |
| `--interactive`／`-Interactive` | stdin 不是終端機也詢問，答案從 stdin 逐行讀（同 CLI 的 `--interactive`） |
| `--no-interactive`／`-NoInteractive` | 不詢問；缺少的選擇是錯誤（exit `2`），同 CLI 的 `--no-interactive` |
| ／`-WhatIf` | 只有 ps1：列出會安裝或移除哪些東西、放在哪裡就結束；不下載、不改任何東西 |

`--autostart-dry-run`／`-AutostartDryRun` 給測試用：改跑 `qalum daemon autostart enable --dry-run`（解除安裝時是
`disable --dry-run`），只顯示開機項目，不登記也不移除。

#### 要裝哪些 plugin

CLI 一定安裝或升級，不是選項。plugin 要用 `--plugins`／`--no-plugins` 指定；兩個都沒給時，和 CLI 的互動提示
（見〈互動提示〉）用同一套規則決定能不能問，先符合的算數：`--no-interactive`／`--interactive`、
`QALUM_NO_INTERACTIVE`（`1` 或 `true`）、使用者層設定（`QALUM_CONFIG_HOME` 或 `~/.qalum` 下的 `config`）裡的
`"interactive": false`（讀不到就跳過這一層），最後是 stdin 是不是終端機。

- 可以問：列出編號選單，已經裝的 plugin 預先勾選。輸入編號（空白或逗號分隔）只裝這些；直接按 Enter 裝勾選的；
  `0` 都不裝。沒勾選的已安裝 plugin 不會被移除，只是這次不升級。
- 不能問：以 exit `2` 結束，說明缺什麼並附上範例，不套任何預設：

  ```text
  ✗ missing required options: --plugins <plugin>[,<plugin>] or --no-plugins

    sh qalum-installer.sh --plugins desktop
    sh qalum-installer.sh --no-plugins
  ```

  `curl … | sh` 時 stdin 是腳本本身、不是終端機，所以要寫成 `curl … | sh -s -- --plugins desktop`
  （或 `--no-plugins`）。

#### 腳本做的事

1. **判斷平台**：作業系統（Linux、macOS、Windows）與 CPU（x64、arm64），選 `qalum-<版本>-<平台>`。在 Apple
   silicon 上經 Rosetta 執行的 shell 也裝原生的 arm64；Windows 讀的是機器本身的架構，不受 PowerShell 是不是模擬執行影響。
2. **決定 plugin**（見上一節），並確認要升級的 plugin 沒有在執行：Qalum Desktop 正在從安裝位置執行時，停下來請你先
   結束它（結束 Desktop 不會停掉 daemon 與通道），什麼都不改。
3. **找既有的安裝**：`PATH` 上的 `qalum`，或預設位置的檔案。找到時先執行它的 `version`，確認印出 `qalum v…`
   才當成 qalum CLI；不是的話停下來，不會蓋掉別的程式。是 symlink 時升級它指向的檔案。
4. **查詢 GitHub Releases**：公開倉庫不需登入（若遇到 GitHub API 速率限制，可設定環境變數 `GITHUB_TOKEN`）。指定版本時，依 Go SemVer 慣例查詢對應的 `v<版本>` tag（例如 `v0.8.0`、`v0.8.0-rc.1`）。
5. **下載並驗證**：release 的 `SHA256SUMS`、CLI，以及選的 plugin 套件（`qalum-desktop-<版本>-<平台>.zip`，Linux 與
   macOS 是 `.tar.gz`）全部下載並比對 SHA-256 之後才開始安裝。任何一個不符、或 `SHA256SUMS` 沒有它的那一行（例如這個
   release 沒有 Desktop 套件），就停下來，什麼都不安裝。
6. **安裝 CLI**：新檔先放在目標旁邊，執行它的 `version`，必須印出 `qalum v<版本>`，才改名蓋過舊檔。Windows 上正在
   執行的 `qalum.exe`（例如 daemon）不能覆寫，舊檔會先改名成 `qalum.exe.old`；還在使用中時提示你之後再刪。
7. **Tab 補全**：用剛裝好的執行檔跑 `qalum completion install`（見〈Tab 補全〉）。sh 依 `$SHELL` 判斷 shell，以
   執行腳本的使用者身分執行（不經 `sudo`）；整支腳本以 root 執行時不做，只印出要你自己執行的命令，免得裝進 root 的
   家目錄。Windows 寫進每個已安裝 PowerShell 版本的 profile。重複執行會換掉上一次寫的內容，所以升級時也會更新補全
   腳本。補全沒設定成功不算安裝失敗，會印出要手動執行的命令。`--no-completion`／`-NoCompletion` 可以跳過這一步。
8. **開機啟動 daemon**：每次安裝與升級都以執行腳本的使用者執行 `qalum daemon autostart enable`（見〈隨 daemon 啟動的
   連線、開機啟動〉），開機項目才會帶著這一版的參數。Linux 的 lingering、macOS 需要 root 的步驟，qalum 會印出命令
   請你執行。Windows 需要系統管理員：失敗時腳本會說明，並印出要在「以系統管理員身分執行」的 PowerShell（同一個使用者）
   裡執行的確切命令（設了 `QALUM_CONFIG_HOME` 時一併帶上）；其他步驟照做，不算安裝失敗。
9. **安裝 plugin**：見下表。

| | 已經裝過 | 沒裝過 |
|---|---|---|
| CLI：Linux、macOS | 原地升級（目錄沒有寫入權限時用 `sudo`） | `/usr/local/bin/qalum`，沒有寫入權限時用 `sudo`；沒有 `sudo` 時改裝 `~/.local/bin/qalum` |
| CLI：Windows | 原地升級（目錄沒有寫入權限時停下來，請用有權限的 PowerShell 再執行） | `%LOCALAPPDATA%\Programs\qalum\qalum.exe`，並把這個目錄加進使用者的 `PATH`（不需要系統管理員） |
| Desktop：Windows | 同一個位置換新 | 目前使用者：CLI 所在目錄的 `cli-plugins\qalum-desktop.exe`（例如 `%LOCALAPPDATA%\Programs\qalum\cli-plugins\qalum-desktop.exe`，`qalum desktop` 就是在這裡找到它）、開始功能表捷徑「Qalum Desktop」、「設定 → 應用程式」的解除安裝項目（HKCU；它執行複製到 CLI 目錄的 `qalum-installer.ps1 -Uninstall desktop`） |
| Desktop：macOS | 整個 bundle 換新（只換 Qalum Desktop 自己的 bundle） | `/Applications/Qalum Desktop.app`（不能寫入時用 `sudo`），CLI 所在目錄的 `cli-plugins/qalum-desktop` 是指向 bundle 內執行檔的 symlink |
| compose | 同一個位置換新 | CLI 所在目錄的 `cli-plugins/qalum-compose`（Windows `cli-plugins\qalum-compose.exe`；目錄不能寫入時同 CLI 的處理） |
| Desktop：Linux | 同一個位置換新 | CLI 所在目錄的 `cli-plugins/qalum-desktop`（目錄不能寫入時用 `sudo`）與 launcher `~/.local/share/applications/qalum-desktop.desktop`；以 root 執行時拒絕，請用要使用它的帳號執行 |

裝完之後，用名稱找不到 `qalum` 時會提示怎麼加 `PATH`；sh 不會替你改 `PATH`。shell 的啟動檔只會因為第 7 步的
Tab 補全多一段框起來的設定（`--no-completion` 就不會）。升級時會提醒執行 `qalum daemon restart`：daemon 繼續用
舊的執行檔，重啟之後才換成新版。

sh 需要 `curl` 與 `sha256sum`（或 `shasum`、`openssl`）；裝 Desktop 還需要 `tar`。少了任何一項時會說缺什麼，不會往下做。macOS 尚未實機驗證。

#### 解除安裝

解除安裝不需網路存取。

```bash
sh qalum-installer.sh --uninstall desktop
sh qalum-installer.sh --uninstall --all --force
```

```powershell
.\qalum-installer.ps1 -Uninstall desktop
.\qalum-installer.ps1 -Uninstall -All -Force
```

- `--uninstall <名稱…>`：只移除列出的 plugin 放的東西（Desktop 執行檔、捷徑或 launcher、Windows 的解除安裝項目；目錄
  空了才刪）。CLI、daemon、通道與設定都不動。Desktop 正在執行時拒絕。沒有列名稱時，能問就列出已安裝的 plugin 讓你
  選，不能問就以 exit `2` 結束並附範例。
- `--uninstall --all`：先移除所有 plugin，再關掉 daemon 的開機啟動（`autostart disable` 失敗時保留 CLI、印出要執行的
  命令，exit `1`）、停止執行中的 daemon（通道會關閉）、移除 Tab 補全與 CLI；Windows 上 CLI 的目錄空了才刪，並從使用者
  `PATH` 拿掉。能互動時先問一次再做（回答不是 `y` 就什麼都不移除，exit `1`）；不能互動又沒有 `--force` 時拒絕
  （exit `2`）：

  ```text
  ✗ refusing uninstall --all without --force (non-interactive)

    sh qalum-installer.sh --uninstall --all --force
  ```

- 設定目錄（`~/.qalum` 或 `QALUM_CONFIG_HOME`：金鑰、server、連線）永遠不刪。

#### 自訂 Release 來源

預設從 `developers-homelab/qalum` 的 GitHub Releases 下載；若需改用自建 fork 或測試倉庫，可透過環境變數 `QALUM_INSTALL_REPO`（`<owner>/<repo>`）與選填 `GITHUB_TOKEN` 覆蓋，不必修改腳本。

**CLI 和 server 可以分開升級（0.7.0 起）。** 兩端在建立通道時協商通道協定的版本，選雙方都支援的最高版本；每個
release 都支援前一個 minor 版支援的版本，所以哪一端先升級都可以。沒有雙方都支援的版本時（例如對 0.4.0 以前的
server）會直接拒絕，並說明兩邊的版本與要升級哪一端（`✗ client: the server speaks another wire protocol (server 1,
this CLI 2-3); upgrade the server`，`ps` 顯示 `CLI and server releases differ`，exit `1`）。這不是重試能解決的事；
升級 CLI 之後還要 `qalum daemon restart`，因為連線的是 daemon。

## 命令總覽

| 命令 | 說明 |
|---|---|
| `connect [<name>] [-d] [連線旗標]` | 開啟通道；預設前景，`-d` 轉背景。互動時不給名稱會列出連線讓你選；名稱已存時，連線旗標只覆蓋這一次（見〈臨時覆蓋已存的設定〉）；名稱未存時可用旗標直接開（見〈不先設定，直接開〉） |
| `disconnect <name> \| --all` | 關閉通道 |
| `ps` | 列出正在跑的通道 |
| `login <server>` | 登入取得金鑰 |
| `logout [<server>]` | 清除本機金鑰 |
| `whoami` | 顯示每台 server 的金鑰狀態 |
| `logs <name> [-f]` | 看某條通道的紀錄 |
| `inspect [<name> [<id>]]` | 查看通道記錄的請求；`--web` 開本機網頁（見〈檢視與重播請求〉） |
| `replay <name> <id>` | 把記錄的請求再送一次給本機服務（見〈檢視與重播請求〉） |
| `daemon status \| stop \| restart` | 查詢與控制背景 daemon |
| `remote allow \| disallow \| on \| off \| status` | 讓 server 的 Web 主控台開關這台機器的連線（見〈遠端控制（Qalum Remote）〉） |
| `doctor` | 診斷本機環境與設定 |
| `config <sub>` | 管理 server、連線與語言設定 |
| `config init [<name>]` | 在目前目錄建立目錄層設定 `.qalum/config`（見〈目錄層設定與自動 port〉） |
| `completion install [<shell>] [--uninstall]` | 為你的 shell 安裝（或移除）Tab 補全（見〈Tab 補全〉） |
| `version` | 版本資訊 |

全域旗標：

| 旗標 | 說明 |
|---|---|
| `--lang <en\|zh-TW\|ja>` | 只覆蓋這一次執行的顯示語言。要長期改用 `qalum config lang <語言>`，會寫進設定檔，之後每次都生效（見〈語言〉） |
| `--interactive` / `--no-interactive` | 是否允許互動提示。`--no-interactive` 時缺少的輸入是錯誤，不會問你 |

### 互動提示

互動時，少給了必要的輸入，CLI 會問你，而不是直接報錯：

| 少了什麼 | 怎麼問 |
|---|---|
| 已存在的 server 名稱：`config server use`／`modify`／`remove`、`login` | 列出已設定的 server，輸入編號或名稱 |
| 已存在的連線名稱：`connect`、`config connection modify`／`rename`／`remove` | 列出已設定的連線，輸入編號或名稱。在有目錄層設定的目錄裡，`connect` 的清單包含目錄層的連線；`modify`／`rename`／`remove` 只列要寫入的那一份設定裡的（在目錄層之下是目錄層設定，加 `--global` 是使用者層設定） |
| 加了 `--local` 卻找不到目錄層設定：`config server\|connection` 的寫入命令、`connect` | 問要不要在目前目錄建立目錄層設定（同 `config init`），回答 `y` 就建立後照常寫入；其他回答以 exit 2 結束（見〈寫到哪一份設定〉） |
| 要轉發到哪個 server：`connect` 一條自動 port 的連線，目錄層根目錄裡有好幾個 server 在 listen | 列出每個候選的 port、位址、PID、行程名稱與工作目錄，輸入編號；只用於這一次（見〈自動 port〉） |
| 執行中的通道：`logs`、`disconnect` | 列出執行中的通道；沒有任何通道時直接說明，不會問 |
| 新名稱：`config server add`、`config connection add`、`config connection rename` | 請你輸入；`rename` 的新名稱只有空白時會再問一次 |
| `--host`：`config server add`、`config server modify` | 請你輸入 |
| `--service-port`：`config connection add` | 請你輸入；不是 1–65535 的數字會再問一次 |
| `admin` 的 user id、role、device key id、API key id | 請你輸入 |

會刪除或切斷東西的指令，沒加 `--force` 時會先問 `[y/N]`：`config server remove`、
`config connection remove`、`admin user delete`／`suspend`／`reject`、`admin role revoke`、
`admin devicekey revoke`、`admin apikey revoke`。只有 `y`／`yes` 才執行；其他回答、直接 Enter、Ctrl-C 都不執行，以 exit 1 結束，
admin 指令也什麼都不會送到 server。非互動時這些指令沒加 `--force` 一律以 exit 2 拒絕執行。

非互動時（以及互動時沒有回答就結束輸入），缺少輸入一律是錯誤，以 exit 2 結束，不會替你填預設值。
`config connection modify` 一個選項都沒給時不會問你要改什麼，同樣是錯誤。

是否互動依序由這些決定，先符合的算數：`--interactive`／`--no-interactive`、`QALUM_NO_INTERACTIVE`、
設定檔裡的 `"interactive": false`，最後是 stdin 是不是終端機——不是的話自動關閉。所以 CI、管線、cron
不加任何旗標也不會卡在提示上。反過來，`--interactive` 會強制開啟。

在終端機裡，提示的操作方式照 [`@clack/prompts`](https://github.com/bombshell-dev/clack)：選單用方向鍵（或
`j`／`k`）選、Enter 確定；確認是 `Yes / No` 切換，預設 No，按 `y`／`n` 直接回答；密碼以 `▪` 遮罩；Esc 或
Ctrl-C 取消，取消不算同意。提示畫在 stderr，stdout 留給命令的輸出。

stdin 不是終端機時，問題一樣寫在 stderr，答案改從 stdin 一行一行讀，可以用管線餵進去：

```bash
printf 'work\nhttps://control.example.com\n' | qalum --interactive config server add
```

## 設定 server

```bash
qalum config server add work --host https://control.example.com
qalum config server list
qalum config server list --json
qalum config server list --no-header  # 不印表頭，給腳本用
qalum config server use work          # 設為預設 server
qalum config server modify work --host https://control2.example.com
qalum config server remove work       # 會先確認，--force 可略過
```

在目錄層之下（往上找得到 `.qalum/config`），這些命令預設寫目錄層設定，加 `--global` 才寫使用者層
`~/.qalum/config`（見〈寫到哪一份設定〉）。

`--host` 可以是完整 URL，也可以只寫主機名稱。scheme 決定通道走 `wss://` 還是 `ws://`：

```bash
# 只寫主機名稱 → wss://（公開部署一律 TLS）
qalum config server add prod --host control.example.com

# 明寫 http → ws://（本機開發用）
qalum config server add local --host http://127.0.0.1:18080
```

### 位址只有一種存法

不管怎麼寫，存進去的都是 `scheme://host[:port]`：沒寫 scheme 補 `https://`、host 轉小寫、去掉該 scheme 的預設埠
（`https` 的 443、`http` 的 80）、去掉結尾的 `/`。所以 `HTTPS://A.example.com:443/`、`a.example.com`、
`https://a.example.com` 存起來是同一個 `https://a.example.com`。

不是 server 位址的輸入會被拒絕（exit 2），不會悄悄存下一個之後連不上的字串：不是 `http`／`https`、沒有 host、
或帶了路徑、query、fragment、帳密。**同一個位址不能存兩次**：已經有 server 用了它，就拒絕並指出是哪一個名稱，
因為兩個名稱共用一個位址，就會共用一把金鑰與一次登入。

### 用位址指定 server

要指定 server 的地方——`--server`、`config server use`／`modify`／`remove`、`login`、`logout`——除了名稱，
也可以直接寫位址，任何寫法都找得到同一個：

```bash
qalum config server add https://a.example.com --host https://a.example.com
qalum admin --server A.example.com/ user list     # 指到上面那一台
```

名稱優先：輸入的字串剛好是某個名稱，就是那一個。位址若對到兩個以上的 server（舊設定留下的重複），就不猜，
請用名稱。

## 設定連線

一筆「連線」是一個本機捷徑：要什麼名字、轉發到哪個連接埠。

```bash
qalum config connection add myapp \
    --app myapp \
    --service-port 3000
```

連線不記 server。開在哪台 server 是每次開的時候決定的：`connect --server` 指定的那台，沒給就是目前的預設 server
（目錄層設定的 `currentServer` 優先於使用者層的）；兩者都沒有時，能互動就請你從已存的 server 選一台，不能互動就以
exit `2` 結束，請加 `--server` 或用 `qalum config server use` 選一台。所以換了預設 server，每條連線下次都開在新的那台。

| 參數 | 預設 | 說明 |
|---|---|---|
| `--app` | — | 想要的公開名稱（公開網址的最左邊那一段） |
| `--service-host` | `127.0.0.1` | 要轉發到哪台主機。不是本機位址也可以，但會警告 |
| `--service-port` | 必填 | 本機服務的連接埠。互動時沒給會問你（見〈互動提示〉）。寫進目錄層設定時也可以給 `auto`（見〈自動 port〉） |
| `--service-protocol` | `http` | 本機服務講 `http` 還是 `https` |
| `--service-sni` | `localhost` | 本機服務是 https 時要送出的 TLS 主機名稱 |
| `--service-tls-verify` | 關閉 | 是否驗證本機服務的憑證。本機服務多半用自簽憑證，所以預設不驗 |
| `--detach` | 關閉 | 這條連線一律走背景，`connect` 不必加 `-d` |
| `--service-dir` | 目錄層根目錄 | 搭配 `auto`：server 在根目錄的哪個子目錄啟動 |
| `--service-port-range` | 不限 | 搭配 `auto`：只在這段範圍找，寫成 `5173-5199` |
| `--global`／`--local` | 在目錄層之下寫目錄層設定，否則寫使用者層設定 | 寫到哪一份設定（見〈寫到哪一份設定〉） |

`auto`、`--service-dir`、`--service-port-range` 只能寫進目錄層設定；寫使用者層設定時給 `auto`，或在固定 port 上給
`--service-dir`／`--service-port-range`，當下就以 exit 2 拒絕，不會等到 `connect` 才發現。

其他子命令：

```bash
qalum config connection list
qalum config connection list --json
qalum config connection list --no-header
qalum config connection modify myapp --service-port 8080
qalum config connection rename myapp shop
qalum config connection remove myapp   # 會先確認，--force 可略過
```

`config connection modify` 會寫回設定。只想這一次用別的值，不必改設定，直接在 `connect` 後面加同樣的旗標
（見〈臨時覆蓋已存的設定〉）。

`config connection remove` 只刪掉本機的這筆捷徑，不會動到 server 上的任何東西。

`config connection rename <名稱> <新名稱>` 只改名稱，其他設定照舊；以名稱記著的狀態一起搬到新名稱：Remote 的
排除（`remote disallow --global`）與目錄層連線的允許（`remote allow`），以及重啟政策記的「是否被刻意停止」「上次
開在哪台 server」。所以被排除的連線改名後仍然被排除。以舊名稱的通道正在執行時拒絕，先 `qalum disconnect <名稱>`；
這個檢查只問已經在跑的 daemon，不會啟動 daemon。新名稱已經存在時拒絕；和另一份設定的連線同名時照樣改名並提醒
你，在目錄層之下用的是目錄層那一條。Remote 以名稱識別使用者層的連線，改名後主控台看到的是另一條。改名不是
`modify` 的選項，`--app` 等設定一樣用 `modify` 改。

在有目錄層設定的目錄裡：

- `config connection list`、`config server list` 會一起列出目錄層的項目，並多一欄 SOURCE（`user`，或目錄層設定檔的
  路徑）；`PORT` 欄對自動 port 顯示 `auto`。`--json` 每一列一律帶 `source`，沒有目錄層設定時是 `user`。
  加 `--global` 只列使用者層設定，加 `--local` 只列目錄層設定。
- `add`／`modify`／`remove`／`use` 預設改**目錄層設定**；加 `--global` 改使用者層設定（見〈寫到哪一份設定〉）。
  要改的名稱只在另一份設定裡時，CLI 會指出它在哪個檔案、拿掉或加上 `--global` 就能改到（exit 2），而不是說
  找不到。
- 加 `--global` 的 `config server use` 存好之後，若這個目錄的目錄層設定指定了別的 server，會提示在這裡用的仍是
  目錄層指定的那台。

## 目錄層設定與自動 port

連線設定可以跟著 repo 走：在 repo 裡放一份 `.qalum/config`，同事 clone 下來、把服務跑起來，就能直接
`qalum connect web`，不必各自 `config connection add`。

### 建立

在 repo 的目錄執行：

```bash
qalum config init web --server work
```

會建立 `./.qalum/config`，內容大致如下（可以直接編輯）：

```json
{
  "currentServer": "work",
  "servers": { "work": { "name": "work", "host": "https://qalum.example.com" } },
  "connections": {
    "web": { "name": "web", "app": "web", "servicePort": "auto" }
  }
}
```

| 參數 | 預設 | 說明 |
|---|---|---|
| `<name>` | — | 同時建立一條連線；不給就只建立空的目錄層設定 |
| `--server` | — | 把你已存的這台 server（名稱與位址）寫進目錄層設定，並設為目錄層的預設 server；在這個目錄裡開的連線都用它 |
| `--app` | 連線名稱 | 想要的公開名稱 |
| `--service-port` | `auto` | 固定的連接埠，或 `auto`（見下方） |
| `--service-dir` | 目錄層根目錄 | 搭配 `auto`：server 在根目錄的哪個子目錄啟動 |
| `--service-port-range` | 不限 | 搭配 `auto`：只在這段範圍找，寫成 `5173-5199` |

這份檔案只有名稱與位址，沒有任何金鑰，可以 commit 進 repo。金鑰仍然只放在你自己的
`~/.qalum/keys/`；目錄層裡的 server 你還沒登入過的話，先 `qalum login work`。

### 怎麼生效

- qalum 從目前目錄往上找最近的 `.qalum/config`（不會越過你的家目錄），疊在使用者層
  `~/.qalum/config` 上面。同名的連線以目錄層的為準（server 的規則見下面的安全規則）；目錄層也可以指定預設 server。
- 語言、互動與 daemon 閒置時間只看使用者層設定。
- `config server add`、`config connection add|modify|remove` 之類的寫入，在目錄層之下預設寫目錄層設定，加
  `--global` 才寫使用者層設定（見下一節）。`login` 與 `config lang` 一律寫使用者層設定。
- `config connection list`、`config server list` 在有目錄層設定的目錄裡多一欄 SOURCE，說明每一筆
  來自哪裡。
- **安全規則**：目錄層設定若把一台 server 取了和你已存的 server 同樣的名稱、位址卻不同，qalum
  會直接報錯（exit 2），不會拿你的金鑰去對陌生位址簽章。位址相同、名稱不同時，就當作是你那一台。

### 寫到哪一份設定

規則和 `git config` 一樣：`config init` 建立目錄層設定（像 `git init`），之後在目錄層之下執行的寫入命令預設寫
目錄層設定（像 git 預設寫 repository 的 `.git/config`），加 `--global` 寫使用者層 `~/.qalum/config`。

| 情況 | 寫到哪裡 |
|---|---|
| 在目錄層之下（往上找得到 `.qalum/config`），不加旗標 | 目錄層設定 |
| 加 `--global` | `~/.qalum/config` |
| 加 `--local`，在目錄層之下 | 目錄層設定（和不加一樣） |
| 找不到目錄層，不加 `--local` | `~/.qalum/config`（那裡只有這一份） |
| 找不到目錄層，加 `--local` | 非互動：exit 2，提示先 `qalum config init`。互動：問要不要在目前目錄建立，回答 `y` 就建立後照常寫入 |
| `--global` 和 `--local` 一起給 | 用法錯誤（exit 2） |

適用的命令：`config server add|modify|remove|use`、`config connection add|modify|rename|remove`，以及 `connect`
快速啟動時的儲存。`config server list`、`config connection list` 加 `--global`／`--local` 只列那一份（像
`git config --list --global`）；`list --local` 找不到目錄層設定時一律 exit 2，不會問、也不會建立。`login` 與
`config lang` 一律寫使用者層設定。

```bash
cd ~/src/shop                                          # 已經 config init 過的目錄
qalum config server add acme --host https://acme.example.com
qalum config server use acme
qalum config connection add web --service-port auto --service-dir apps/web
qalum config connection modify web --service-port 5173
qalum config connection add mine --service-port 3000 --global   # 只給自己用的，寫進 ~/.qalum/config
qalum config connection list --local                # 只看目錄層設定
```

寫目錄層設定時：

- 只寫目錄層設定該有的欄位（`currentServer`、`randomFallback`、`servers`、`connections`），其他你手動加的
  鍵原樣保留；語言、互動等個人設定不會被寫進去。
- `config server use` 指到只存在使用者層設定裡的 server 時，會把它的名稱與位址一起寫進目錄層
  設定，和 `config init --server` 一樣，同事 clone 下來就知道位址。目錄層裡已經有同一個位址的 server 時就用那一台。
- 寫完的結果若會觸發上面的安全規則（目錄層的 server 和你已存的同名、位址不同），直接拒絕（exit 2），檔案不動。
- `config connection modify` 把 `auto` 改成固定 port 時，`serviceDir`、`servicePortRange` 會一併移除。
- 快速啟動存進目錄層設定的連線用目錄層的 `randomFallback`，不用使用者層的。

### 自動 port

很多前端 dev server（例如 Vite）啟動時遇到 port 被占用，會自動改用下一個 port。在目錄層設定裡把
`servicePort` 寫成 `"auto"`，`connect` 時就會去找**在目錄層根目錄裡啟動的 server** 現在用的 port：

1. 只看工作目錄在目錄層根目錄（或 `serviceDir`）底下的行程所 listen 的 port；
2. 有 `servicePortRange` 時只看範圍內的；
3. 剩一個就連上它；一個都沒有就失敗（exit 6，請先啟動本機服務）；還剩好幾個時，互動模式會
   列清單讓你選，非互動（腳本、`--json`）則失敗並列出候選（exit 2），請用 `serviceDir` 或
   `servicePortRange` 縮小範圍。

範圍只是縮小候選：範圍內的 port 也必須是在根目錄裡啟動的行程開的。原本的 port 被根目錄外的服務占著，
qalum 不會把它公開出去。

```text
  forward   → http://127.0.0.1:5174   auto: pid 18240 node, D:\work\shop\apps\web
```

通道開著時，dev server 重啟或換了 port，通道會**跟著走，公開網址不變**：

- dev server 一結束，通道立刻停止轉發，期間的請求回 `503`；
- 根目錄裡的 server 重新 listen（不論哪個 port）就接回去，`qalum logs web` 會記下來；
- 期間 `ps` 的 LOCAL 顯示 `auto`、STATUS 顯示等待中；接上後顯示 `5174 auto`。

只想這一次用固定 port：`qalum connect web --service-port 5180`。

`"auto"` 只能寫在目錄層設定裡；寫在使用者層 `~/.qalum/config` 會被拒絕，因為那裡沒有根目錄
可以判斷。

## 登入

```bash
qalum login work
```

CLI 在本機產生一組 Ed25519 金鑰對，把**公鑰**送給 server，印出一段 URL 並開啟瀏覽器，然後
輪詢等你在頁面上核准。私鑰從頭到尾留在這台機器上——送出去的只有公鑰，server 也只保存公鑰。

```
To authorise this machine, open:

    https://qalum.example.com/console/devices/approve?handle=...

It should show the key fingerprint SHA256:...
```

**URL 一定會印出來，不只是開瀏覽器。** SSH 進遠端機器的人把這段 URL 複製到自己的瀏覽器就能
完成——你授權的是**遠端那台機器**的金鑰，URL 指向那一把待核准的公鑰，所以在哪裡開都正確。
核准前請核對頁面上的指紋與這裡印出來的一致。

| 旗標 | 用途 |
|---|---|
| `--label "CI box"` | 這台機器在管理介面上的標籤（只用在新登記的金鑰） |
| `--no-browser` | 只印 URL，不開瀏覽器 |
| `--qrcode` | 在 URL 下方同時顯示 QR code，用手機掃描後在手機上核准；不開瀏覽器。適合透過 AnyDesk、NoMachine 等遠端桌面操作、URL 複製不出來的時候 |
| `--timeout` | 最久等多久（預設 15 分鐘） |
| `--new-key` | 即使現有的金鑰仍然有效，也登記一把新的，並撤銷被取代的那把 |
| `--name <名稱>` | 新 server 要存成的名稱（只用在還沒存過的 server） |

在有目錄層設定的目錄裡，`login` 也認得**目錄層設定裡的 server 名稱**：`qalum login work` 會照目錄層寫的位址
登入，不必先 `config server add`，也不會問你要存成什麼名稱。核准後，這台 server 以同樣的名稱與位址存進
**使用者層** `~/.qalum/config`，並和一般的 `login` 一樣成為你的預設 server；金鑰一樣只放在
`~/.qalum/keys/`，目錄層設定檔不會被改動（見〈目錄層設定與自動 port〉）。

### `login` 一台還沒存的 server

`login` 的引數可以是已存的 server（名稱或位址），也可以直接是一個還沒存的位址：

```bash
qalum login https://control.example.com
```

位址會先照上面的規則整理，不合格就在送出任何東西之前拒絕（exit 2）。**登入成功、金鑰核准之後**，才把這台
server 存起來，所以放棄或失敗的登入不會留下設定。存的名稱：

- 可以互動時問你：`Name to save this server under [https://control.example.com]:`，直接 Enter 就是方括號裡的位址；
  含空白的名稱、或已經有人用的名稱會說明原因再問一次。
- `--name` 直接指定，不問。
- 不能互動（CI、管線）時，名稱就是整理過的位址。
- 輸入結束沒有回答時也用位址：登入已經成功，不會因為沒回答而丟掉。

已經存過的 server（不管用哪種寫法指到它）不會再存第二筆，也不會再問名稱。

沒有使用者代碼，也沒有輸入碼的頁面。密碼登入的是管理介面，密碼開不了通道。

核准之後，CLI 用剛核准的金鑰向 server 確認這台機器綁到哪個帳號，並印出來。核准發生在瀏覽器
裡，那個瀏覽器登入的可能不是你：

```
Registered laptop with work as device key 3f9c…
This machine acts as morgan (Morgan Chen): every tunnel it opens is recorded under that account.
Not your account? Run 'qalum logout work': it revokes the key on the server and removes it here.
```

最後一行印在 stderr。帳號會記在金鑰檔裡，`whoami` 也會顯示。

**已經登入時，再 login 不會換金鑰。** 這台機器對同一台 server 已經有核准的金鑰時，`login` 先用它簽一個請求
問 server。server 仍然接受，就沿用這把金鑰：不印 URL、不登記新的、不動開著的通道，只把這台 server 設成目前的
server，並說明它代表哪個帳號：

```
This machine is already registered with "work" as device key 3f9c…; nothing new was registered.
This machine acts as morgan (Morgan Chen): every tunnel it opens is recorded under that account.
To act as another account, or to replace this key, run 'qalum login work --new-key'.
```

這時帶的 `--label` 不會生效，`login` 會在 stderr 說明。

只有 server 明確回答「不接受這把金鑰」（已撤銷、server 不認得、簽章驗不過，或帳號已停用）時，`login` 才會說明
原因並登記一把新的。server 連不上、暫時無法回答，或回了其他錯誤，都不代表金鑰失效：`login` 什麼都不改，直接
結束（連不上是 exit code 4），並提示用 `--new-key` 強制更換。

**`--new-key` 會撤銷被取代的金鑰。** 要改用另一個帳號，或換一把新金鑰時加上 `--new-key`。新的金鑰核准並存好
之後，`login` 用舊金鑰簽一個撤銷請求，在 server 上撤銷它——不論新金鑰是哪個帳號核准的，舊金鑰都不會留在原帳號
名下繼續有效：

```
Revoked the key this one replaces (3f9c…, which acted for alice) on "work".
```

撤銷會關掉舊金鑰開著的通道；daemon 看到金鑰檔裡已經是新金鑰，就用新金鑰重新連上，名稱不變。新金鑰若是
另一個帳號核准的，這些通道從此記在那個帳號名下。撤銷失敗（server 連不上、帳號沒有撤銷權限、帳號已停用）
只會在 stderr 警告，login 仍然成功，舊金鑰要到管理介面撤銷。舊金鑰已被撤銷或 server 不認得時，不會有任何訊息。

**確認碼。** 帳號在 console 的「我的金鑰」開了「核准 qalum login 時要求確認碼」的話，核准
之後頁面會顯示一組碼（例如 `K7Q2-M9XD`），`login` 會停下來等你輸入：

```
The account that approved this login asks for a confirmation code.
Type the code shown in the browser:
```

從 stdin 讀，所以終端機輸入或用管線送進來都可以。打錯會告訴你還剩幾次，5 次用完這次登入就被
拒絕；讀不到任何輸入時以 exit code 3 結束。確認碼只用在這裡：API key 與 `QALUM_TOKEN`
從不需要。

無法開瀏覽器也無法複製 URL 的機器（例如沒有網路的建置機），在管理介面的「授權一台機器」
畫面上有貼上公鑰的入口。

登出與查詢：

```bash
qalum whoami            # 每台 server 有沒有金鑰、是 device key 還是 QALUM_TOKEN、device key 屬於哪個帳號
qalum whoami --json
qalum logout work       # 清掉單一 server 的金鑰
qalum logout            # 清掉全部
```

`logout` 先用這把 device key 在 server 上撤銷它，再刪掉本機的金鑰檔；用它開著的通道會被 server 關掉。
server 連不上時照樣刪掉本機的金鑰檔，並提醒你金鑰在 server 上仍然有效、要到管理介面撤銷。
`QALUM_TOKEN` 提供的 API key 不受影響，logout 也移除不了它。

### 兩種金鑰

能開通道的金鑰只有兩種：

| | device key | API key |
|---|---|---|
| 給誰用 | 有人在場的機器 | 沒有人在場的機器（CI、自動化） |
| 怎麼來 | `qalum login` | 在管理介面上建立 |
| 存在哪 | 設定目錄下的金鑰檔（POSIX 上 0600） | 由 `QALUM_TOKEN` 提供 |
| server 存什麼 | 只有公鑰 | SHA-256 雜湊 |
| 怎麼認證 | server 發挑戰，客戶端簽名 | 直接比對 |

一台機器對一台 server 一把 device key。撤銷一把只影響那一台。

私鑰的處境等同 `~/.ssh/id_ed25519`：預設不加密語，因為 CLI 指令執行頻繁，每次要求輸入密語
不可行。保護來自檔案權限——同一個使用者身分下能讀到檔案的程式，本來就能直接執行 `qalum`。
權限過鬆時 `login` 會警告。

### CI 與自動化

API key 由**兩個**環境變數成對提供：

```bash
export QALUM_HOST=https://qalum.example.com
export QALUM_TOKEN=pthk_xxxxxxxx
qalum connect myapp --json
```

**`QALUM_HOST` 是必要的。** 只設 `QALUM_TOKEN` 時，真正要動用金鑰的指令會報錯並指出
缺少哪一個變數；不需要金鑰的指令不受影響。

原因是實測到的行為：設定三台 server、只匯出一個 token，三台都宣稱手上有金鑰，而其中一台
**完整收到了整串 token**。為 CI 匯出開發環境的金鑰、之後手動連一下正式環境，就足以把它送
出去。加上 `QALUM_HOST` 之後，金鑰只會送給你指名的那一台。

比對以正規化後的位址進行：尾端斜線、大小寫、該 scheme 的預設埠都不影響，所以
`https://Work.Example.com:443/` 與 `work.example.com` 是同一台。`QALUM_HOST` 指向的
位址**不需要**出現在設定檔裡，CI runner 直接指名一台沒存過設定的 server 是正常用法。
它同時就是「目前 server」，蓋過設定檔中儲存的選擇。

`whoami` 和 `doctor` 都會講明現在用的是哪一種金鑰：

```
work    https://control.example.com    credential from the API key in QALUM_TOKEN
```

## 管理

```bash
qalum admin user list
qalum admin user modify <id> --display-name "Alice Liddell"
qalum admin user set-password <id>     # 不回顯地問兩次；對方的主控台登入全部登出（會先確認）
qalum admin user suspend <id>          # 停用，並立刻關閉該使用者的通道（會先確認）
qalum admin user delete <id>           # 刪除，通道跟著消失（會先確認）
qalum admin user pending               # 等待核准的註冊
qalum admin user approve <id>
qalum admin user reject <id>           # 拒絕並刪除這筆註冊（會先確認）

qalum admin role list                  # 每個 role 包含哪些權限
qalum admin role grant <user-id> admin
qalum admin role revoke <user-id> admin                 # 會先確認

qalum admin devicekey list <user-id>
qalum admin devicekey revoke <user-id> <key-id> --reason "筆電遺失"   # 會先確認
qalum admin apikey list <user-id>
qalum admin apikey revoke <user-id> <key-id> --reason "換新的 key"    # 會先確認

qalum admin user list --status pending          # active｜pending｜suspended
qalum admin session list --active      # 現在有誰在用
qalum admin session list --user <user-id> --since 2026-09-01T00:00:00Z
qalum admin audit export --since 2026-09-01T00:00:00Z > audit.jsonl
qalum admin audit verify               # 重算雜湊鏈（含封存檔），鏈斷掉時以非零離開
qalum admin audit archive --dry-run    # 會封存哪些記錄；不加 --dry-run 才封存（會先確認）

qalum admin remote default             # 系統預設：跟隨預設的帳號能否用 Remote
qalum admin remote default deny        # 改成拒絕；跟隨預設的帳號的配對立刻撤銷（會先確認）
qalum admin user remote <user-id> allow     # follow｜allow｜deny；deny 會撤銷該帳號的配對（會先確認）
qalum admin remote devices --seen-before 2026-09-01T00:00:00Z   # 已配對的裝置，可只列久未上線的
qalum admin remote revoke <device-id>  # 撤銷配對並刪除裝置（會先確認）
```

查詢命令（`list`、`pending`）印出整份清單：server 的清單分頁，命令會讀完每一頁再印，`--json` 也是整份。
`audit export` 依 server 給的游標讀完每一頁，邊讀邊寫；遇到不分頁的舊 server 截斷了匯出，已收到的部分照寫，
命令以 exit 1 說明，不會讓一部分看起來像全部。

`audit archive` 把某個時間之前的稽核記錄寫到 server 的 `audit.archive.dir`、讀回比對後再移出資料庫，並在雜湊鏈上留下
邊界記錄；`--before` 省略時用保留期限（`audit.retention`）的截止點。server 沒有設定封存目錄時拒絕，什麼都不改。

`set-password` 不接受把密碼寫在命令列上（會出現在程序列表與 shell 歷史）。腳本從 stdin 傳一行，並加 `--force`：

```bash
printf '%s\n' "$NEW_PASSWORD" | qalum admin user set-password <id> --force
```

密碼要 8～256 個字元，不符時 server 回 400，什麼都不改。

`--reason` 可省略。給了的話，原因會記在那把金鑰上（`revoke_reason`）與這次撤銷的稽核紀錄裡；最多 200 字元，
不能有換行之類的控制字元，否則 server 回 400、什麼都不撤銷。沒給就記 `revoked from the console`。

標著「會先確認」的指令，在終端機上會先問 `[y/N]`；在腳本或 CI 裡要加 `--force`，否則以 exit 2
拒絕執行，什麼都不會送到 server（見〈互動提示〉）。

`admin` 用的是這台機器已經有的 device key，不另外發第三種金鑰——`gh`、`kubectl`、`docker`
都是客戶端手上有什麼就用什麼。能不能執行取決於你的 role 帶不帶對應的權限，被拒絕時訊息會
指名缺哪一個權限。

## 開通道

```bash
qalum connect myapp
```

預設是**前景**：指令留在那裡，Ctrl-C 就關掉通道。想讓它留著就加 `-d`：

```bash
qalum connect myapp -d
```

兩種模式的通道都是由背景 daemon 持有的，所以**兩種都會出現在 `ps`**，也**都不能被
重複開啟**——另一個終端機再 `connect myapp` 會被拒絕。細節見〈前景、背景與 daemon〉。

在終端機裡不給名稱，`qalum connect` 會列出已設定的連線，輸入編號或名稱就開那一條。
非互動時（CI、管線）不給名稱是錯誤，exit 2。

在有目錄層設定的目錄裡，`connect` 用的是疊上目錄層設定之後的連線與預設 server。連線是自動 port
（`"servicePort": "auto"`）時，`connect` 先找出根目錄裡的 server 現在用的 port 再開通道，建立後的 `forward` 一行
會寫出找到的是哪個行程：

```text
  forward   → http://127.0.0.1:5174   auto: pid 18240 node, D:\work\shop\apps\web
```

找不到時 exit 6，有好幾個候選而沒辦法問你時 exit 2；規則與開著之後的行為見〈自動 port〉。

### 本機服務還沒啟動時

開通道前會不會先確認 service port 有服務在監聽，看連線存在哪一層：

| 連線 | 沒有服務在監聽時 |
|---|---|
| 目錄層設定的連線、不先設定直接開的連線 | exit 6：`nothing is listening on 127.0.0.1:3000; start the local service first`。加 `--no-check` 就照樣開 |
| 使用者層設定的連線 | 一律照樣開，不檢查 |

照樣開的通道在本機服務啟動前，每個請求都回 `503`，內容是 `qalum: the local service is not running; this
address works again once it is back`；`qalum logs <name>` 會記一行 `nothing is listening on 127.0.0.1:3000 …`。
服務一啟動就通，不必重開。從主控台以 Remote 開啟也照這張表。

```bash
qalum connect web --no-check   # 目錄層的 web，服務還沒起來也先開
```

### 臨時覆蓋已存的設定

已存的連線也可以在 `connect` 後面加旗標，換掉這一次用的值：

```bash
qalum connect myapp --service-port 8080   # 這次轉發到 8080
qalum connect myapp --app demo            # 這次改要 demo 這個公開名稱，連接埠照存好的
```

- **只影響這一次。** 不會寫回設定，`config connection list` 看到的還是原本的值；下次只打
  `qalum connect myapp`，用的又是存好的設定。
- **沒給的旗標照存好的值。** 上面第二行換了公開名稱，轉發的仍是存好的連接埠。
- 可以覆蓋的旗標與 `config connection add` 相同：`--app`、`--service-host`、`--service-port`、
  `--service-protocol`、`--service-sni`、`--service-tls-verify`。`--server`、`-d`、`--random`／`--no-random` 本來就是每次各自決定的。
- **要永久改，用 `qalum config connection modify`。** 在已存的名稱上加 `--save` 是用法錯誤（exit 2），什麼都不會改。
- 設成背景（`--detach`）的連線不能臨時改成前景（見〈讓某條連線永遠走背景〉）。

### 不先設定，直接開

連線不必事先存好。把設定寫在 `connect` 後面就能開：

```bash
qalum connect web --service-port 3000 --app web
```

名稱（這裡是 `web`）決定這些旗標的意思，而名稱一定要給——`ps` 和 `disconnect` 靠它指到這條通道：

| `web` 是否已存 | 有沒有 `--service-port` | 結果 |
|---|---|---|
| 已存 | 有或沒有 | 旗標**只覆蓋這一次**，不會寫回設定；沒給的旗標沿用已存的值（見〈臨時覆蓋已存的設定〉） |
| 沒存 | 有 | 照旗標開通道；**通道建立成功之後**問你要不要存成連線 |
| 沒存 | 沒有 | 「尚未設定」，exit 2（名稱打錯不會變成一條新通道） |

可以用的旗標與 `config connection add` 相同：`--app`、`--service-host`、`--service-port`、
`--service-protocol`、`--service-sni`、`--service-tls-verify`，另外可以用 `--server` 選這次開在哪台。沒有給的，快速啟動用的是 `config connection add`
的預設值（`127.0.0.1`、`http`、`localhost`、不驗證憑證、`randomFallback` 沿用設定）；`--server` 沒給就是目前的 server。
存成連線時不記這次的 server。

存不存，只由你決定，不會靜默儲存：

- 能互動時，通道建好之後問 `連線 "web" 尚未儲存。要儲存嗎？ [y/N]`，只有 `y`／`yes` 才存。
  前景模式也是先問完才進入串流，通道不受影響。
- `--save`：不問，直接存。`--no-save`：不問，也不存。兩個一起給是用法錯誤。
- 非互動（CI、管線）或 `--json`：不問、不存；要存就明確加 `--save`。
- `--save` 只適用於還沒存的名稱；對已存的名稱是用法錯誤，要改請用 `config connection modify`。
- 存下來的是旗標描述的連線，不含這次的 `-d`、`--random`。存檔失敗只會說一聲，不會影響已經開好的通道。
- 存到哪裡和 `config connection add` 一樣：在目錄層之下存進目錄層設定，加 `--global` 存進使用者層設定（見
  〈寫到哪一份設定〉）。`--global`／`--local` 只對會儲存的快速啟動有意義：名稱已經存過、或同時給了 `--no-save`，
  是用法錯誤（exit 2）。`--local` 找不到目錄層設定時，在開通道之前就處理（報錯，或互動時問要不要建立）。

### 名稱被佔用時

預設是拒絕：你要的名字拿不到就失敗，不會默默給你另一個。

```bash
qalum connect myapp                    # 名稱被佔用 → 失敗
qalum connect myapp --random           # 接受 server 配的 <你要的名字>-<隨機碼>
qalum connect myapp --no-random        # 明確拒絕（預設行為）
qalum connect myapp --random-fallback=accept   # 同 --random
```

也可以寫進連線設定，省得每次打。不論走哪條路，輸出一定同時顯示「你要的名字」與
「實際拿到的名字」，所以名稱被替換時不會看不出來。

**`--random` 要 server 也允許才有作用。** server 的 `tunnels.randomFallback` 預設關閉（見
[Server 部署指南](../server/README.md)），這時帶了 `--random` 一樣失敗，server 會在拒絕時說明它不提供替換名稱：

```
✗ client: prefix refused by server; this server does not assign substitute names

  this server does not assign substitute names, so --random has no effect here; try another name
```

`ps` 那一列是 `✗ name refused · try another name (no substitute names on this server)`。這是整台 server 的設定，
不代表你要的名稱是被佔用、保留還是政策拒絕——那一點 server 刻意不說。舊版 server 不會說明，這時只提示
`try another name`；不論哪一種，已經帶了 `--random` 就不會再叫你加 `--random`。`ps --json` 以 `accept_random`
表示這條通道當初是否接受隨機名稱，server 說明不替換時另有 `no_substitute: true`。

### 機器可讀的輸出

```bash
qalum connect myapp --json
```

每行一個 JSON 物件（NDJSON）：

```json
{"event":"state","name":"myapp","state":"connecting","retryable":false,"ts":"2026-09-05T10:00:00Z"}
{"event":"tunnel_established","name":"myapp","requested":"myapp","allocated":"myapp","public":"https://myapp.tunnel.example.com","local":3000,"state":"connected","retryable":false,"ts":"2026-09-05T10:00:01Z"}
```

| `event` | 意義 |
|---|---|
| `state` | 狀態變化，`state` 欄位是 `connecting` / `connected` / `reconnecting` / `failed` / `stopped` 其中之一 |
| `tunnel_established` | 通道建立，帶 `requested` / `allocated` / `public` / `local` |
| `failed` | 失敗且不會自己重試，`reason` 說明原因 |

每一個失敗事件都帶 `retryable`，而且值是可信的：只有「連不上 server」是 `true`。
認證失敗或名稱被拒絕都是 `false`——重試不會有不同結果，該做的是改掉原因。

人類可讀模式下，失敗訊息後面會附一行修正建議，而且只在真的對得上時才出現：認證
失敗建議 `qalum login`，連不上 server 建議 `qalum doctor`，名稱被拒絕才建議換
名字。

自動 port 的連線：

- 建立成功時，`tunnel_established` 的 `local` 是找到的 port。
- 找不到 server（exit 6），或有好幾個候選（exit 2）時，送出一個 `failed` 事件，`reason` 列出搜尋的目錄
  與候選，`retryable` 是 `false`。`--json` 是給程式讀的，**有好幾個候選時不會問你**，一律失敗。
- 之後 server 換 port 或暫停轉發，沒有專屬的事件。前景（attached）的 `--json` 串流會以 `log` 事件帶出 daemon
  的紀錄（`reason` 是像 `forwarding to 127.0.0.1:5175 (pid 4242 node)` 的一句話）；要讀現況請用 `ps --json`
  的 `local`、`waiting`，背景通道的紀錄看 `qalum logs <name>`。

## 查看與關閉

```bash
qalum ps
qalum ps --json
qalum ps --no-header
qalum disconnect myapp
qalum disconnect --all
```

`ps` 列的是**正在跑的通道**，不是你設定過的連線——要看設定用
`qalum config connection list`：

```
NAME            SERVER     REQUESTED    PUBLIC                                    LOCAL  MODE      STATUS
----            ------     ---------    ------                                    -----  ----      ------
demo            work       demo         https://demo-2.tunnel.example.com         3000   detached  connected · 14 reqs
api             work       api          https://api.tunnel.example.com            8080   detached  reconnecting · #3 · 8s
tmp             work       tmp          https://tmp.tunnel.example.com            5000   attached  connected
old             staging    old          —                                         3001   detached  ✗ auth rejected · qalum login staging
```

`REQUESTED` 與 `PUBLIC` 分開兩欄，所以名稱被 server 換掉時看得出來（`demo` 拿到的是
`demo-2`）。

`MODE` 回答的是「我關掉這個終端機，它還在嗎」：

- `detached` — 在。它歸背景 daemon 管。
- `attached` — 不在。上面的 `tmp` 會跟著持有它的那個終端機一起消失。

`STATUS` 回答的是另一件事——它現在有沒有在運作：

- `connected` 後面接的是這條通道實際轉發過幾個請求，回答「到底有沒有東西打進來」。
- `reconnecting` 一定帶重試次數和倒數，代表 daemon 還在處理，你不用做任何事。
- `failed` 帶 `✗`、原因和要執行的修正指令，**沒有**次數也**沒有**倒數，代表它不會自己好起來。
  它的 `PUBLIC` 是 `—`：那個網址已經不通了。完整原因看 `qalum logs <name>`；`--json` 仍保留
  原本的 `public`、`reason`、`reason_code`。
  金鑰被撤銷或被拒時，修正方式看通道用的是哪一種金鑰（`--json` 的 `credential`）：device key
  （`device_key`）是 `qalum login <server>`；API key（`token`）是到主控台建一把新的，放進
  `QALUM_TOKEN` 後重新 `connect`——`login` 對它沒有用，`QALUM_TOKEN` 有設時 `connect` 不會用金鑰檔。
  這一列會留到你 `disconnect` 它、重新 `connect`，或 daemon 閒置關閉為止。

後兩者長得不一樣是刻意的：如果一條已經死掉的通道顯示成「還在努力」，你會一直等一件
不會發生的事。

自動 port 的通道（見〈自動 port〉）在 `LOCAL` 欄寫明 `auto`：

```
NAME  SERVER  REQUESTED  PUBLIC                            LOCAL      MODE      STATUS
----  ------  ---------  ------                            -----      ----      ------
web   work    web        https://web.tunnel.example.com    5174 auto  detached  connected · 3 reqs
shop  work    shop       https://shop.tunnel.example.com   auto       detached  connected · waiting for the local service
```

- `5174 auto`：正在轉發到根目錄裡的 server，它現在在 5174；server 換了 port，這裡跟著變。
- `auto` 加上 `waiting for the local service`：通道還在、公開網址不變，但根目錄裡的 server 已經結束（或有好幾個
  候選、沒辦法替你選），這段期間的請求一律回 `503`，不會轉給任何其他服務。根目錄裡的 server 回來就自動接上。
- `ps --json` 的自動 port 列另有 `local_auto: true`、`waiting`、`service_dir`（在哪個目錄找）、`service_pid`（正在
  轉發的行程）；`local` 是目前的 port，等待時為 `0`。server 只 listen IPv6 時 `local_host` 是 `::1`。

`disconnect` 只關通道，**不會**動你的設定。要刪設定是 `qalum config connection remove`。

## 檢視與重播請求

開發 webhook 時，常常要看剛才打進來的請求長什麼樣子，修好程式後再把同一筆送一次。
qalum 可以替通道記錄經過的請求，在終端機或本機網頁上查看，並重播到你的本機服務。

紀錄只存在你這台電腦的 daemon 記憶體裡：不會寫進磁碟，也不會送到 server。daemon 結束時
（包括閒置自動關閉），紀錄就一起消失。

### 開啟

請求檢視**預設關閉**，只做內網穿透的通道不用付出任何代價。開啟的方式：

```bash
qalum config connection modify shop --inspect   # 這條連線以後都記錄
qalum connect shop --inspect                    # 只有這一次
qalum inspect shop --enable                     # 通道已經在跑；從現在開始記錄
qalum inspect shop --disable                    # 停止記錄，已記錄的保留
```

也可以寫在目錄層設定 `.qalum/config` 的連線裡（`"inspect": true`），團隊成員 clone 下來
`connect` 就會記錄。由目錄層設定開啟時，`connect` 的輸出會多一行說明：

```
  inspect   on (from the local config) · qalum inspect shop
```

開啟後從通道一建立就開始記，所以程式回了 500、你才想去看的那一筆也會在。

每條通道預設保留最近 **100 筆、總共 32 MB**，哪個先到就丟最舊的；每個 body 每個方向保留前
**1 MB**，超過的部分只計數並標註截斷。用 `--inspect-max-entries`、`--inspect-max-mb` 可以調整。
`Authorization`、`Cookie` 等標頭**完整記錄**，所以帶認證的請求也能原樣重播。

通道關閉後紀錄仍然保留（直到 daemon 結束），同名通道重開時接續編號。

### 列表

```bash
qalum inspect shop
```

```
shop   https://shop.tunnel.example.com → 127.0.0.1:3000   recorded 4 · 2.3K/32.0M · recording

# TIME     METHOD PATH                STATUS DURATION SIZE
- ----     ------ ----                ------ -------- ----
4 14:05:02 POST   ↻1 /webhooks/stripe 200    38ms     18B
3 14:04:40 POST   /webhooks/stripe    200    41ms     18B
2 14:03:30 GET    /health             200    3ms      2B
1 14:03:21 POST   /webhooks/stripe    500    312ms    67B
```

- 最新的在最上面；狀態依類別上色（輸出導到檔案或設了 `NO_COLOR` 時不上色）。
- `↻1` 表示這一筆是 #1 的重播。
- 沒有回應的請求，狀態欄寫的是原因：`unreachable`（連不到本機服務）、`no server`（自動 port 等待中）、
  `cancelled`（呼叫端離開或超過上限）、`broke off`（body 中途斷掉）、`in flight`（還在進行）。
- 篩選：`--status 5xx`、`--status 404,429`、`--path /webhooks`、`-n 20`。
- `-f` 即時跟隨，新的請求完成時往下長一行；超過 2 秒還沒完成的（串流、長輪詢）會先出一行 `in flight`。

### 單筆詳情

```bash
qalum inspect shop 1
```

```
#1  POST /webhooks/stripe   500 Internal Server Error
    2026-11-10 14:03:21 · 312ms · from 203.0.113.9 · qalum replay shop 1

▸ Request
  Accept             */*
  Authorization      Bearer sk_test_…
  Content-Length     64
  Content-Type       application/json
  Host               shop.tunnel.example.com
  Stripe-Signature   t=1731,v1=5257a8
  X-Forwarded-For    203.0.113.9

  {
    "type": "invoice.paid",
    "id": "evt_1",
    "data": {
      "amount_paid": 4200
    }
  }
  (64B · JSON)

▸ Response
  Content-Length  67
  Content-Type    text/plain

  TypeError: Cannot read properties of undefined (reading 'customer')
  (67B · TEXT)
```

- gzip／deflate 壓縮的 body 會解壓後顯示並註明；JSON 縮排、表單拆成 `key = value`；二進位只顯示類型與大小。
- 超過 40 行或 4000 字的 body 只顯示開頭，並說明怎麼看全部（網頁上是前 200,000 字，完整內容用匯出）。
- `--body req`／`--body resp` 只輸出那個 body，方便存成檔案再修改：`qalum inspect shop 1 --body req > payload.json`。
- `--raw` 原樣顯示（不解壓、不排版）；`--curl` 印出一條把這筆送往本機服務的 curl 指令。
- 本機服務回的標頭在轉送時被改寫過（例如把指向 127.0.0.1 的 `Location` 改成公開網址），詳情最後會列出改寫前後。
- WebSocket 連線會列出每一則訊息（`→` 是呼叫端送的、`←` 是本機服務送的），壓縮過的訊息也會解開。

### 重播

```bash
qalum replay shop 1
```

```
Replay #1 POST → http://127.0.0.1:3000/webhooks/stripe (64B)? POST is not idempotent: sending it again may repeat its side effects. [y/N] y
#4 ↻1  POST /webhooks/stripe → http://127.0.0.1:3000

         original #1                              replay #4
STATUS   500                                      200
DURATION 312ms                                    38ms
response TypeError: Cannot r…(reading 'customer') {"received": true}

details: qalum inspect shop 4
```

- 重播直接打**現在的**本機服務，不經過通道；自動 port 的通道會打到 server 目前所在的 port。
- `GET`、`HEAD`、`OPTIONS` 直接送；其他方法會先問。腳本裡用 `--yes` 略過；沒有人可以問、又沒加 `--yes` 時
  以狀態碼 `2` 結束，**不會**送出。
- 修改後再送：`--method`、`--path`、`-H "Name: value"`（可重複，取代該標頭所有值）、`--remove-header`、
  `--body-file payload.json`（`-` 讀標準輸入）。
- body 記錄時被截斷的請求不能原樣重播，要用 `--body-file` 給完整的 body。
- 本機服務連不上時以狀態碼 `6` 結束。
- 重播的結果會成為新的一筆，列表中標 `↻<原編號>`。

### 本機網頁

```bash
qalum inspect --web
```

```
檢視網頁（登入連結，60 秒內有效、只能用一次）：
  http://127.0.0.1:4653/login?c=Kx9f…
已在瀏覽器開啟
```

一個 daemon 一個網頁，網頁裡可以切換通道、篩選、看詳情、重播（含修改後重播，送出前會列出改了什麼）、
清除，以及匯出成 **qalum JSON** 或 **HAR**（可以匯入瀏覽器開發者工具、Postman、Insomnia）。新的請求即時出現。
清單一次顯示 50 筆，最新的在上，較早的按「載入更多」；篩選涵蓋這條通道的所有紀錄，不只是已經顯示的部分。

- 預設 port 是 **4653**（手機九宮格的 H-O-L-E）。用 `--port` 指定這一次，或在 `~/.qalum/config` 設
  `"inspectPort": 5000` 改預設。port 被別的程式佔用時會問你要不要改用附近可用的 port；不能問的時候只說明，
  通道與記錄照常。
- 網頁只接受本機（`127.0.0.1`）連線，而且一定要登入：登入連結只能從 `qalum inspect --web` 取得，
  60 秒內有效、只能用一次。登入後閒置 8 小時自動登出；daemon 結束時全部登出。
- 懷疑登入連結外流（例如螢幕分享時被看到）：`qalum inspect --web --revoke` 立即登出所有瀏覽器。
- `--no-open` 只印出連結，不開瀏覽器。

## 前景、背景與 daemon

不論前景或背景，通道都是由**背景 daemon** 持有的。差別只在你的指令要不要留下來：

| | 指令 | 通道什麼時候關 |
|---|---|---|
| 前景（預設） | `qalum connect myapp` | 指令結束時——Ctrl-C、關掉終端機、行程被殺，都一樣 |
| 背景 | `qalum connect myapp -d` | 只有 `qalum disconnect`（或 `daemon stop`） |

因為兩者都登記在同一個 daemon 上，所以：

- **`ps` 兩種都看得到**，並且用 `MODE` 欄告訴你是哪一種。
- **同一筆連線不能被開兩次。** 另一個終端機再 `connect myapp` 會被拒絕，不管第一條是
  前景還是背景。

### 讓某條連線永遠走背景

背景與否可以寫進連線設定。設了之後**不必再加 `-d`**：

```bash
qalum config connection add myapp --app myapp --service-port 3000 --detach
qalum config connection modify myapp --detach          # 既有連線改成背景
qalum config connection modify myapp --detach=false    # 改回前景
```

解析規則：

| 連線設定 | 指令 | 結果 |
|---|---|---|
| 有 `--detach` | `connect myapp` | 背景 |
| 有 `--detach` | `connect myapp -d` | 背景（`-d` 無作用） |
| 沒有 | `connect myapp` | 前景 |
| 沒有 | `connect myapp -d` | 這次背景 |

**沒有辦法把設成背景的連線臨時改成前景。** 這是刻意的：那個設定的意思就是「這條通道
本來就該活得比終端機久」，留一個旗標把它變回會死的，等於取消掉設定本身的用途。

### daemon

```bash
qalum daemon status
qalum daemon status --json
qalum daemon start
qalum daemon stop
qalum daemon restart
qalum logs myapp
qalum logs myapp -f
```

`daemon status` 會告訴你 daemon 在哪、跑幾條通道，以及最重要的：**閒置倒數還剩多久**。

```
running    pid 50216
socket     \\.\pipe\qalum-daemon-25c5f6b1
version    dev
tunnels    0
idle       shutting down in 5m0s unless a tunnel opens
```

所有通道關掉滿 5 分鐘後 daemon 會自己結束；期間只要開一條新通道，倒數就取消。倒數
會顯示出來，是因為一個自己消失又沒先講的常駐程式，看起來就像是壞掉了。

想改這個時間，設 `daemonIdle`（`~/.qalum/config`）或環境變數
`QALUM_DAEMON_IDLE`，兩者都吃 `5m`、`30s` 這種寫法。

有程式（例如桌面版）在追蹤 daemon 的事件（`GET /events`）時也不倒數，`daemon status` 會寫
`no countdown; clients following the daemon's events: 1`；最後一個離開後才重新開始倒數。

`daemon start` 在 daemon 沒在跑時啟動它，已經在跑就直接以 `0` 結束，不會再起一個。`daemon status --json`
在 daemon 沒在跑時也會給出 `socket`，其他程式可以從這裡知道要連哪裡。

### 隨 daemon 啟動的連線、開機啟動

已存的連線可以設重啟政策，名稱比照 Docker：

```bash
qalum config connection modify web --restart always          # daemon 啟動時一律開
qalum config connection modify api --restart unless-stopped  # 沒被刻意停止就開
qalum config connection modify web --restart no              # 預設：不自動開
```

daemon 每次啟動（開機、閒置關閉後再起、`daemon restart`）都會在背景開這些連線，用你 `login` 存下的金鑰；
`daemon restart` 帶回來的通道（見下面「幾件值得知道的事」）先開，重啟政策不會再開同名的連線。
每條開在它上一次在這台機器開的那台 server（例如上次用 `connect web --server staging` 開，就回到 staging）；
從沒開過的開在使用者層設定的預設 server。之後換了預設 server，已經開過的不會跟著搬家。
`unless-stopped` 的連線若上一次是被你 `disconnect`、你結束了前景的 `connect`，或被 server 主動關閉（console 關閉、
金鑰撤銷），就維持關閉，直到你自己再 `connect`。執行期間行為不變：斷線照舊重連，被 server 關閉的不重連。
政策只能寫在使用者層設定（`--global`），daemon 只讀那一份。

要讓 daemon 在開機時就啟動（不必先登入）：

```bash
qalum daemon autostart enable --dry-run   # 先看會寫入與執行什麼
qalum daemon autostart enable
qalum daemon autostart status
qalum daemon autostart disable
```

- Windows：建立開機時執行的排程工作，以你的身分執行、不論是否有人登入、不保存密碼。需要在「以系統管理員身分執行」
  的終端機執行。
- Linux：安裝 systemd user unit，並 `loginctl enable-linger`；停用時不會關掉 linger。
- macOS：印出要用 `sudo` 執行的安裝步驟（LaunchDaemon）。

開機啟動的 daemon 不會閒置關閉（`daemon status` 顯示「以 --no-idle-shutdown 啟動」）。0.7.0 建立的開機項目沒有這個
設定，升級後重新執行一次 `qalum daemon autostart enable`。

### 幾件值得知道的事

- **一個 config home 一個 daemon。** Linux、macOS 的 socket 在 config home 底下的 `run/daemon.sock`；
  Windows 的 named pipe 名字帶了 config home 的指紋。所以用 `QALUM_CONFIG_HOME` 切不同設定時，彼此看不到對方的
  通道。daemon 的位置完全由 config home 決定，沒有其他變數可以另指；要連另一個 daemon 就換
  `QALUM_CONFIG_HOME`。config home 路徑太長、socket 放不下時會報錯，請改用較短的 `QALUM_CONFIG_HOME`。
- **查詢類命令不會啟動 daemon。** `ps`、`logs`、`daemon status` 遇到沒在跑的
  daemon 就回報 not running 並以 `0` 結束，不會為了回答一個問題而生出一個行程。
  `ps` 會說它查的是哪個 config home；`connect` 說通道已在執行、`ps` 卻說沒有 daemon，
  幾乎都是兩邊的 `QALUM_CONFIG_HOME` 不一樣。
  `connect`、`daemon start` 和 `daemon restart` 則是你明講要它動作的，所以它們會啟動。
- **daemon 在、但沒及時回應，不算沒在跑。** 查詢類命令會報錯（exit `1`），
  寫出 socket 位置並提示 `qalum doctor`；`connect` 會多等它一下，不會另外啟動一個。
- **`daemon restart` 會真的重啟，通道會跟過來。** 停掉舊的、起一個新的；本來沒在跑就直接起一個。
  舊的 daemon 停下前把開著的通道記下來，新的 daemon 用同一台 server、同一個 app 重新開：
  背景執行（`-d`）的通道由新 daemon 開，用你 `login` 存下的金鑰；前景執行的 `connect` 不會結束，
  它自己在新 daemon 上重新開啟。通道裡正在進行的請求會中斷，`inspect` 的紀錄不會保留。
  不會跟過來的會連同原因印出來，再 `connect` 一次就好：用 `QALUM_TOKEN` 的 API 金鑰在背景執行的
  （daemon 不把 API 金鑰寫到磁碟）、遠端開的、前景執行的 `qalum compose up` 開的。
  只有 `daemon restart` 這樣做；`daemon stop`、當機、重開機之後只照重啟政策開。
- **daemon 被 kill -9 之後不用手動清。** 下一次 `connect` 自己處理殘留的 socket。
- **`logs` 存在 daemon 記憶體裡。** daemon 閒置結束時歷史就沒了，這是不做檔案輪替
  換來的簡單。
- **升級之後要 `qalum daemon restart`。** 升級只換掉執行檔，升級前就在跑的 daemon
  還是舊版。0.7.0 起 CLI 和 daemon 改用有版本的 API；舊版 daemon 不會交接，重啟會關掉它的通道。遇到 0.6.0 以前的
  daemon，所有命令（包括 `daemon stop`、`daemon restart`）都會報錯，因為新版 CLI 無法停止它：
  請自行結束那個 `qalum` 行程（Windows 用工作管理員，Linux／macOS 用 `kill`）。

### daemon API

daemon 在同一個只有你能連的 named pipe／unix socket 上提供 REST API，桌面版和其他 plugin 都透過
它操作通道。規格是 [`docs/api/qalum-daemon.yaml`](../api/qalum-daemon.yaml)（OpenAPI 3.1）。
`qalum daemon status --json` 的 `socket` 就是位址；每個請求都要帶 `Host: qalum-daemon`，
帶 `Origin` 或 `Referer` 的請求一律拒絕。

```bash
# Linux／macOS
curl --unix-socket "$(qalum daemon status --json | jq -r .socket)" http://qalum-daemon/v1.0/tunnels
```

開通道時不必自己處理金鑰：只給 server 名稱，daemon 會用這台機器 `qalum login` 存下的 device key
（金鑰本身不經過 socket）；要用 API key 才自己帶 `"credential": {"kind": "token", …}`。daemon 不讀自己的
`QALUM_TOKEN`。已存的連線可以直接 `POST /v1.0/connections/<名稱>/connect`。回應、事件與 log 都不會出現
token 或私鑰。

## 遠端控制（Qalum Remote）

Remote 讓你人不在這台機器前，也能從 server 的 Web 主控台開關這台機器上的連線。
daemon 主動連回 server 待命；server 只轉送你本人的操作並簽章，daemon 再依這台機器上的設定核對後才執行。
帳號能不能用 Remote 由 server 的管理員決定（見〈管理〉的 `admin remote`）。

Remote 是為了方便：`remote on` 之後，**使用者層的連線全部**都能從主控台開關，不用逐條允許；設定改了會自動同步。
**目錄層的連線**要在本機手動允許，因為目錄層設定可能來自 repo，不該自己開放遠端操作。

```bash
# 1. 開啟 Remote（第一次會先配對）。使用者層的連線從此都能在主控台開關
qalum remote on

# 2. 需要的話：允許 shop 目錄層設定裡的 web；不想給這台 server 操作使用者層的 nas，就排除它
cd ~/src/shop
qalum remote allow web --local
qalum remote disallow nas --global

qalum remote status
qalum remote off
```

### 哪些連線能從主控台開關

| 連線 | `remote on` 之後 | 設定改了 | 手動控制 |
|---|---|---|---|
| 使用者層（`~/.qalum/config`） | 全部可以開關 | 幾秒內同步到 server，不用重新允許；改名算另一條，刪掉就從清單消失 | `remote disallow --global` 對一台 server 排除，`remote allow` 恢復 |
| 目錄層（`.qalum/config`） | 只有允許過的 | 公開名稱、協定等照樣同步；目標主機或埠改了就不再列出，再 `remote allow` 一次 | `remote allow` 允許（每台 server 都適用），`remote disallow` 取消 |

不論哪一層，下面這些一律不能從遠端開：

- **特殊目的地：** link-local（`169.254.0.0/16`、`fe80::/10`）、未指定位址（`0.0.0.0`、`::`）、multicast，以及雲端
  metadata 位址（`169.254.169.254`、`fd00:ec2::254`、`100.100.100.200`）。每次遠端開啟都以當下解析出的位址判斷。
- **自動 port**（`servicePort: "auto"`）：遠端無法確認它會轉送到哪個行程。

遠端開的通道只連開啟當下解析出的位址；通道開著時 DNS 換了位址不會跟過去，下次開啟會重新解析。

排除與允許都記在 `~/.qalum/remote.json`，只屬於你，不會寫進任何設定檔。

### 允許目錄層的連線

`remote allow <連線>` 在目錄層之下找到這條連線，顯示它要轉送的主機、解析出的 IP 與埠，確認後記下。腳本或 CI 裡
沒有人能確認，要加 `--yes`，否則以 exit `2` 拒絕、什麼都不寫。

```text
every server whose Remote is on will be able to open and close web (the local config at D:\src\shop) from its web console:
  target     127.0.0.1, port 3000
  addresses  127.0.0.1
Allow this? [y/N]
```

- **找哪一份設定。** 和其他命令一樣用 `--global`、`--local`（見〈寫到哪一份設定〉）：`--local` 是目前目錄往上
  找到的目錄層設定，`--global` 是使用者層設定；都不給時，目錄層有這條連線就用目錄層的，否則用使用者層的。
  兩個目錄層各有一條 `web` 是兩個不同的項目，要分別到那兩個目錄允許。目錄層根目錄的完整路徑只留在這台機器，
  server 只看得到最後一段目錄名稱。
- **允許一次就好。** 每台開著 Remote 的 server 都能開關它，`--server` 對目錄層的連線沒有作用。
- **只有目標改了才要重新允許。** 目標主機或埠改了，這條就不再提供給主控台，`remote status` 會標成已變更；再執行
  一次 `remote allow`，主控台看到的還是同一個項目。公開名稱、協定這類設定改了照樣能用。
- **不給連線名稱時。** 能互動就列出可以允許的連線讓你選；自動 port 的連線不會列出。

`remote disallow <連線>` 取消目錄層連線的允許。在目錄層之下，取消的是它自己的那一條；同名的允許在別的目錄
不只一條時，能互動就列出讓你選（目錄已經刪掉的也選得到），不能互動時以 exit `2` 列出，請到那個目錄加 `--local`。

### 排除使用者層的連線

`remote disallow <連線> --global [--server <名稱>]` 讓一台 server 不再列出、也不能開這條使用者層的連線；沒給
`--server` 就是目前的 server（和 `connect` 一樣；已經從設定刪掉的 server 也可以照名稱指定）。`remote allow <連線>
[--server <名稱>]` 把它恢復。沒被排除的連線執行 `allow`，只會說明不需要允許，什麼都不寫。不加 `--global` 時，
目前目錄的目錄層沒有這個名稱，就會當成使用者層的連線。

排除或取消允許後，若那條連線正由該 server 的 Remote 開著，daemon 會在幾秒內把它關掉。

### 開啟與關閉

`remote on [--server <名稱>]` 省略 `--server` 時用目前的 server——目錄層設定的 `currentServer` 優先於使用者層的；
兩者都沒有時，能互動就請你從已存的 server 選一台，否則請加 `--server` 或用 `qalum config server use` 選一台。

第一次對某台 server 開啟時會先**配對**：CLI 用這台機器的 device key（`qalum login` 存下的）向 server
登記一把新的 Remote 金鑰，印出確認網址與 8 碼代碼：

```text
Pairing this machine with work. Confirm it in the web console, signed in as the account this machine logged in as:

  https://control.example.com/console/remote/pair/rd_8c1f

Enter this code there: ABCD-EFGH
Waiting for confirmation (Ctrl-C cancels)...
```

在主控台輸入代碼確認後（會要求重新驗證身分），配對存進 `~/.qalum/keys/remote-<server 主機>.json`，
權限與 device key 相同。代碼 10 分鐘後失效；Ctrl-C 或逾時都不會留下任何東西，再 `remote on` 一次即可。
換過 device key（重新 `login --new-key`）之後，舊配對不能再用，`remote on` 會自動重新配對。

配對完成後 CLI 請 daemon 開啟 Remote（daemon 沒在跑就啟動它）。daemon 會：

- 主動連回 server 並一直保持；斷線就以退避加隨機延遲重連。
- 回報能開關的連線與每條的狀態（關閉／啟動中／執行中、本機或遠端開的）；設定或通道一有變化——包括手動改設定檔，
  幾秒內——就重新回報。
- 執行每個指令前再核對一次：server 的簽章、裝置與配對版本、是否過期或重複、Remote 是否開著、連線是否仍能開關
  且設定和主控台看到的一樣、目標位址；關閉指令還要指名是哪一次開的通道，通道重開過就不會關錯。
- Remote 開著時即使沒有任何通道也**不會閒置關閉**，`daemon status` 會寫 `no countdown; Remote is on`。
- 重啟後依**當初開啟時選定的 server** 恢復 Remote，即使之後預設 server 換了。

`remote off [--server <名稱>]` 立即生效：daemon 在跑就關掉與 server 的連線，以及**遠端開的**通道；
daemon 沒在跑也會寫進狀態檔，下一個 daemon 啟動時維持關閉。配對保留，下次 `remote on` 不必重新配對。
你在這台機器上自己開的通道不受影響。

遠端開的通道在 `ps --json` 與 daemon API 裡標成 `"origin": "remote"`，每次開啟另有新的 `instance_id`。
它們有 60 秒可續期的租約：daemon 與該 server 的
Remote 連線中斷超過 60 秒，就關閉這些通道；server 撤銷配對時立即關閉，並刪除本機的配對檔、關閉 Remote。

### 狀態

```bash
qalum remote status                 # 每台設定過 Remote 的 server
qalum remote status --server work --json
```

```text
work
  Remote is on, connected since 2026-11-22T10:00:00Z
  paired as device rd_8c1f
  connection management: off
  allowed: api (the user config) -> 127.0.0.1:8080
  excluded: nas (the user config) -> 192.168.1.20:5000; qalum remote allow nas --server work puts it back
  allowed: web (the local config at D:\src\shop) -> 127.0.0.1:3000
```

`--json` 每台 server 的 `connections` 每項有 `name`、`scope`（`global`／`local`）、`dir`、`target` 與 `status`：
`allowed`（能開關）、`excluded`（使用者層、對這台 server 排除）、`changed`（目錄層、允許後目標改了或連線不在了）。

`status` 是查詢，不會啟動 daemon；daemon 沒在跑時，開著的 Remote 顯示為等下一個 daemon 啟動時連線。
`--json` 的 `servers[]` 帶 `enabled`、`paired`、`device_id`、`state`（`off`／`connecting`／`connected`／
`retrying`／`not_running`）、`last_error`，以及 `approvals[]`（`current` 為 `false` 表示設定變了、要重新允許）。

daemon API 對應的是 `GET /v1.0/remote` 與 `PUT /v1.0/remote/<server>`（`{"enabled": true|false}`），
見 [`docs/api/qalum-daemon.yaml`](../api/qalum-daemon.yaml)。

### 讓主控台新增、修改、刪除連線

```bash
qalum remote manage on                 # 目前的 server
qalum remote manage off --server work
```

預設只能從主控台**開關**連線。`remote manage on` 之後，那台 server 的主控台（持有 `remote:configure` 權限的帳號；
內建只有 `admin`）還可以新增、修改、刪除這台機器**使用者層**的連線，目錄層的不行。從主控台存的連線只能轉送到這台
機器本身（`localhost`、`127.0.0.1`、`::1`），其他位址一律拒絕；檢查與預設值和 `config connection add` 相同。

開關每台 server 一個，記在 `~/.qalum/remote.json`，不需要 daemon 在跑。`remote status` 顯示
`connection management: on|off`，`--json` 帶 `manage_connections`；daemon API 是 `PUT /v1.1/remote/<server>`
`{"manage_connections": true|false}`（只送 `{"enabled"}` 時不會改到它）。

## plugin

`qalum <名稱>` 找不到內建命令時，會執行名為 `qalum-<名稱>` 的 plugin（Windows 是 `qalum-<名稱>.exe`），
參數原樣轉交，離開狀態碼也原樣傳回（CD-129）。內建命令永遠優先；和內建命令或別名同名的 plugin 不會執行。
Qalum Desktop 就是 plugin `qalum-desktop`：

```bash
qalum desktop          # 開啟 Qalum Desktop，然後回到終端機
qalum --help           # plugin 併在命令清單裡，名稱後有 *；無效的 plugin 另列在 Invalid Plugins:
```

`qalum --help` 的命令清單長這樣（照 Docker CLI；`*` 的意思寫在清單下面，三語）：

```text
Available Commands:
  admin       Administer a server (requires the matching permissions)
  completion  Generate the autocompletion script for the specified shell
  …
  desktop*    Open Qalum Desktop
  …
  whoami      Show the stored credential for each server and where it lives

* marks a plugin: a separate program, not a built-in command
```

`Hidden` 的 plugin 不列，照樣能執行；沒有要列的 plugin 時說明與沒有 plugin 時相同。無效的 plugin（與無法搜尋的
目錄）在下面另一節「Invalid Plugins:」（zh-TW「無效的 plugin:」、ja「無効なプラグイン:」）說明原因。

找 plugin 的位置，依序是：

1. 使用者設定的 `cliPluginsExtraDirs`（絕對路徑的清單，寫在 `~/.qalum/config`；相對路徑不採用，列在 `--help` 的無效清單）
2. `<設定目錄>/cli-plugins`（自己放的 plugin）
3. CLI 執行檔實際所在目錄的 `cli-plugins`（隨產品安裝的 plugin，安裝腳本把 Desktop 放在這裡；CLI 經 symlink 執行時看
   symlink 指向的位置）

不找 `PATH`。同名時先找到的生效。每個 plugin 都要回應 `qalum-cli-plugin-metadata` 子命令，印出
`{"SchemaVersion":"0.1.0","Version":"…","ShortDescription":"…"}`；回應不了的列在 `--help` 的無效清單。
`--help` 裡的說明要三語時，另加選填的 `"ShortDescriptions":{"en":"…","zh-TW":"…","ja":"…"}`：CLI 依自己的
顯示語言（`--lang`、`QALUM_LANG`、`config lang`、系統語系）挑一個，沒有那個語言就用 `ShortDescription`；
`ShortDescriptions` 寫錯（不是物件、值不是字串）時 CLI 只忽略它，plugin 照樣有效。

**開發 plugin 時**：建置輸出 `qalum-<名稱>(.exe)` 到 repo 的 `bin/cli-plugins/`，`bin/qalum(.exe)` 就會找到它，
不必改設定。Desktop 用 `desktop/scripts/publish-plugin.ps1`；compose 用
`go build -o bin/cli-plugins/qalum-compose(.exe) ./cmd/qalum-compose`。

### 連線組：`qalum compose`

compose 檔 `qalum-compose.yaml` 描述一組一起開的連線（規格 `docs/design/DESIGN.qalum-compose.md`）。頂層鍵與目錄層
設定相同，另加 `name`；連線另加 `dependsOn`、`profiles`：

```yaml
name: shop
currentServer: staging
connections:
  api:
    app: shop-api
    servicePort: 8080
  web:
    app: shop
    servicePort: auto
    serviceDir: web
    dependsOn: [api]
  inspector:
    app: shop-debug
    servicePort: 9229
    profiles: [debug]
```

```bash
qalum compose up            # 照相依順序開，Ctrl-C 一起關
qalum compose up -d --profile debug
qalum compose ps            # 各連線的狀態；qalum ps 看到的名稱是 shop-api、shop-web
qalum compose logs -f web
qalum compose down
qalum compose config        # 印出解析後的結果，不開任何東西
qalum compose -f other.yaml up
```

從目前目錄往上找 `qalum-compose.yaml`。連線組由 daemon 登記，Desktop 的「連線組」頁看得到並能開關；compose plugin
不會自行啟動 daemon，daemon 沒在執行時請先 `qalum daemon start`。

## 診斷

```bash
qalum doctor
qalum doctor --json
```

檢查項目：

- 設定目錄與設定檔是否可讀
- 每台 server 是否連得上（只做一次輕量的 HTTP 探測，不會建立通道）
- 每台 server 用的是哪一種金鑰（device key 或 `QALUM_TOKEN`）
- 每筆連線的本機連接埠是不是真的有人在聽
- 本機服務是 https 卻關掉 TLS 驗證時的提醒
- 目前目錄有目錄層設定時：用的是哪一份（`project_file`），讀不了或與你的設定衝突時直接 fail；之後各項檢查
  都以疊上目錄層設定之後的 server 與連線為準
- 自動 port 的連線：實際找一次，回報找到的 port、PID 與行程（ok）、沒有 server 在 listen（fail），或有好幾個
  候選（warn，`connect` 時會問你或失敗）

任一項 fail 時離開狀態碼非 0，適合放在 CI 裡當前置檢查。

## Tab 補全

```bash
qalum completion install               # 依 $SHELL 判斷是哪種 shell（Windows 上沒有 $SHELL 時視為 PowerShell）
qalum completion install powershell    # 或直接指定：bash | zsh | fish | powershell
qalum completion install --uninstall   # 移除 install 設定的內容
```

只要執行一次，之後開新的 shell 就能對 `qalum` 的子命令與旗標按 Tab。`completion install`
做兩件事，每一步都會印出寫了哪個檔案：

1. 把補全腳本寫到設定目錄的 `completion/` 底下（fish 則寫進它自己會自動載入的
   `~/.config/fish/completions/qalum.fish`）。
2. 在 shell 的啟動檔裡加一段用 `# >>> qalum completion >>>` 與 `# <<< qalum completion <<<`
   框起來的載入設定：bash 是 `~/.bashrc`（macOS 是 `~/.bash_profile`）、zsh 是
   `$ZDOTDIR/.zshrc` 或 `~/.zshrc`、PowerShell 是各版本的 `profile.ps1`（Windows PowerShell 5.1
   與 PowerShell 7 都裝時兩份都寫；路徑向 PowerShell 本身查詢，所以 OneDrive 重新導向過的文件
   資料夾也找得到）。

- 重複執行是安全的：框起來的那一段會被換掉，不會疊上第二份。`--uninstall` 只移除這一段和腳本檔，
  啟動檔裡你自己寫的內容不動。
- 腳本是安裝當下產生的檔案，升級 qalum 之後想拿到新的腳本就再執行一次 `install`；用安裝腳本升級時會自動做
  （見〈安裝腳本〉）。補全的候選每次按 Tab 都向 `qalum` 本身查詢，所以新版加的子命令與旗標不重新 `install`
  也補得到。
- 啟動檔裡已有框起來的開始標記卻找不到結束標記時，指令會停下來並且**不改任何檔案**，請手動修正。
- 補全腳本每次按 Tab 都用名稱呼叫 `qalum`，所以 `qalum` 必須在 `PATH` 上。`install` 做完會檢查：
  找不到就在 stderr 警告（安裝本身仍成功，exit 0），並印出**給正在安裝的那種 shell** 的加 `PATH` 命令；
  `PATH` 上排在前面的是另一個 `qalum` 時也會警告，但不給命令。qalum 只顯示命令，不會替你改 `PATH`。
  - bash／zsh：在啟動檔附加一行 `export PATH="$PATH":'<目錄>'`（Windows 的 Git Bash 會自動轉成 `/d/...` 的寫法）。
  - PowerShell（Windows）：`[Environment]::SetEnvironmentVariable('Path', … 'User')`，開新視窗生效。這個寫法會把
    使用者 `PATH` 裡的 `%USERPROFILE%` 之類變數展開成字面路徑，路徑仍然有效，只是不再隨變數變動。
  - fish：`fish_add_path '<目錄>'`。
- `$SHELL` 是登入 shell，不一定是正在用的那一個；偵測到什麼會先印出來，不對就直接指定。
- 目前補的是子命令與旗標；`connect <name>` 這類位置參數還不會補出已儲存的名稱。

## 語言

顯示語言以 `qalum config lang <語言>` 設定，寫進設定檔後每次執行都套用。`--lang`
和 `QALUM_LANG` 只用來臨時覆蓋（例如 CI），不需要平常帶著。

```bash
qalum config lang zh-TW    # 寫進設定，之後每次都生效
qalum config lang          # 顯示目前生效的語言
qalum --lang ja config server add work --host …   # 只影響這一次
```

支援 `en`、`zh-TW`、`ja`。解析順序：`--lang` → `QALUM_LANG` → 設定檔 → 系統語系 →
`en`。

會跟著語言變的：

- `--help` 的全部內容（指令說明、旗標說明、`用法:`／`旗標:` 這類固定字樣）
- 表格的欄位標題（`ps`、`config server list`、`config connection list`）與狀態字
- 各指令印給人看的訊息、錯誤與建議（`connect`、`disconnect`、`daemon`、`doctor`、
  `login`、`logout`、`whoami`、`config`）

**不會跟著變的**，這些是契約或不是本程式產生的文字：

- `--json` 與 NDJSON 事件（欄位名稱與值不翻譯）
- 建議你輸入的指令本身（例如 `qalum login work`）
- server 回傳的錯誤內容、`admin` 子命令印出的 JSON
- 指令列解析錯誤，例如 `unknown flag: --x`（由 cobra 產生）
- `completion` 子命令的長篇說明（只有一行簡介會翻譯）

新增指令或旗標時，在 `en.toml`、`zh-TW.toml`、`ja.toml` 補上 `help.<指令路徑>` 或
`help.flag.<旗標名>`；漏了的話 `go test ./internal/cli/commands/` 會失敗。反過來也一樣：
刪掉指令、旗標或訊息後，語言檔裡留下沒有人用的條目，同一組測試也會失敗。

## 離開狀態碼

| 碼 | 意義 |
|---|---|
| 0 | 成功 |
| 1 | 一般錯誤 |
| 2 | 命令列或設定有問題，重試不會改變結果。也包括：目錄層設定讀不了或與你的設定衝突、自動 port 的設定不合法、自動 port 有好幾個候選而沒辦法問你 |
| 3 | 認證失敗 |
| 4 | 連不上 server（可重試） |
| 5 | 通道建立失敗，例如名稱被拒絕 |
| 6 | 本機連接埠沒有服務在聽（只檢查目錄層與直接開的連線，`--no-check` 不檢查）；自動 port 時是根目錄裡沒有 server 在 listen |
| 130 | 被 Ctrl-C 中斷 |

## 檔案與環境變數

設定檔是 **`~/.qalum/config`**——單一個 JSON 檔，三個平台同一條路徑
（Windows 上就是 `C:\Users\<你>\.qalum\config`）。可用 `QALUM_CONFIG_HOME`
指定別的目錄。

CLI 寫到磁碟的東西全都在這個目錄底下，刪掉它就等於清空這台機器上的 qalum 狀態：

```text
~/.qalum/
├── config          設定（server、connection、偏好）
├── remote.json     Remote 的目錄層允許與使用者層排除（`qalum remote allow`／`disallow` 寫入）
├── daemon-state.json  daemon 跨重啟記住的狀態：被停止的連線、對哪些 server 開著 Remote
└── keys/           device key 的私鑰，一台 server 一個檔，POSIX 0600；
                    Remote 配對 remote-<server 主機>.json 也在這裡，權限相同
```

> **v0.2 起改到這裡。** 舊版放在各平台的系統設定目錄（Windows `%AppData%\qalum`、
> macOS `~/Library/Application Support/qalum`、Linux `~/.config/qalum`）。
> 從舊版升上來的話，第一次執行任何指令時會自動把舊設定複製到新位置——是複製不是搬移，
> 舊檔案留在原地，所以退回舊版也還在。之後兩邊就各走各的。

目錄裡還可以有一份目錄層設定 `.qalum/config`（由 `qalum config init` 建立；在它之下執行的寫入命令預設寫它，見〈寫到哪一份設定〉），格式相同，
疊在上面這份之上。它只有名稱與位址，可以 commit 進 repo；見〈目錄層設定與自動 port〉。

| 環境變數 | 作用 |
|---|---|
| `QALUM_CONFIG_HOME` | 設定目錄位置 |
| `QALUM_HOST` | API key 屬於哪一台 server；與 `QALUM_TOKEN` 成對 |
| `QALUM_TOKEN` | 直接提供 API key |
| `QALUM_LANG` | 顯示語言 |
| `QALUM_NO_INTERACTIVE` | 設為真值時不做任何互動提示 |

請求檢視的紀錄（見〈檢視與重播請求〉）只在 daemon 記憶體裡，不會出現在這個目錄。

## 安全提醒

- **通道會讓本機服務公開可達。** 任何拿到網址的人都能直接打你的服務，qalum 不會
  在前面加一層認證。要保護的話，讓服務自己有認證。
- **本機服務指向 https 時預設不驗憑證。** 這是為了讓自簽憑證的開發伺服器能用；指向
  正式環境時請加上 `--service-tls-verify`。
- **本機服務的 TLS 主機名稱若指向 cloud metadata 端點（169.254.169.254）或其他
  link-local 位址，CLI 會警告。** 那條路徑可以從通道外部觸達雲端執行個體的認證資料。
- 登入完成後 CLI 只保留 qalum 金鑰，不保留身分供應商的 token。
- **請求檢視會完整記錄 `Authorization`、`Cookie` 等標頭。** 紀錄只在本機 daemon 記憶體，本機網頁一定要
  經由 `qalum inspect --web` 取得的一次性連結登入；不需要時讓它保持關閉（預設）。

## 目前的限制

- **`app`、`domain` 子命令尚未提供**，它們需要 server 端的登錄查詢介面。
- **自動 port 找不到 Docker 或 WSL 裡的 dev server。** 那種情況下 listen 的是轉發用的行程，
  它的工作目錄不在目錄層根目錄裡。請在目錄層設定改寫固定的 `servicePort`。以系統管理員身分（或別的使用者）
  啟動的 dev server 也讀不到，`connect` 會說明有幾個行程無法檢查。
- **自動 port 在 macOS 上尚未實機驗證**（透過系統內建的 `lsof` 取得資訊）。
- **兩個目錄層都有名為 `web` 的連線時，同時只能開一條。** daemon 以連線名稱區分通道。
