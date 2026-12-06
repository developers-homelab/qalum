# Qalum 路線圖

Qalum 是從 `0.8.0` 分叉建立的開源專案，作為技術驗證先行版本。

版號只表示順序，不是要把每一版填滿：同一塊程式碼、同一種風險的項目放在同一版，風險不同的拆開。
版號規則與發版步驟見 [`docs/RELEASING.md`](docs/RELEASING.md)；各版實際的變更與破壞性變更見
[`CHANGELOG.md`](CHANGELOG.md)。

## 總覽

| 版本 | 內容 | 狀態 |
|---|---|---|
| 0.5.0 | 通道完整轉送重複標頭（通道協定第 2 版）、`qalum inspect`／`replay` | 已發佈（歷史里程碑，2026-11-11） |
| 0.6.0 | 分頁與稽核：清單分頁補齊、console 稽核頁、稽核匯出與封存 | 已發佈（歷史里程碑，2026-11-12） |
| 0.7.0 | 協定改版：daemon API（IPC 改成 REST，加上桌面版需要的 daemon 端點、connect 生命週期）＋通道協定版本協商；Remote v1；權限、設定系統與存取管理；另有吞吐量量測、pprof、console 即時畫面改用推送、語言檔清理、整理 0.7.0 的 CHANGELOG | 已發佈（歷史里程碑，2026-11-25） |
| 0.8.0-dev（Phase 1） | Qalum 開源分叉移植：完整更名為 `qalum`、台灣穿山甲四時光影主題（Web Console 與 Desktop）、Apache-2.0 授權、GitHub Actions／GHCR／公開 Releases 安裝腳本；保留桌面版（Qalum Desktop）與移除 0.7.0 舊協定 `stop` | 進行中 |
| 0.8.0（Phase 2） | 以 [panGOlin Framework v0.5.0](https://pangolin-framework.github.io/pangolin/docs/0.5.0/) 重構 `qalum-server` 結構 | 下一階段（規劃中） |
| 0.9.0 | 事件通知（右上角鈴鐺）＋系統資料匯出／匯入；管理員 session 管理 | 未開工 |
| 1.0 之後 | TCP／UDP 通道 | 未開工 |
| 不排版號 | 正式部署範本；CHANGELOG 維護方式 | — |

## 0.5.0 — 已發佈（2026-11-11）

- 通道轉送重複標頭的每一個值（多個 `Set-Cookie` 等）；通道協定改為第 2 版，CLI 與 server 必須一起升級。
- WebSocket 握手的 `101` 回應補上保留標頭與 Cookie `Domain=` 的剝除，並帶上 `X-Qalum-Request-Id`。
- 請求 body 帶著呼叫端的 `Content-Length` 送到本機服務，不再改成 chunked。
- 請求檢視與重播：`qalum inspect`、`qalum replay`、本機檢視網頁。
- 文件更正：`audit.retention` 的預設是 365 天（文件原本寫永久保留）；〈資料與備份〉依資料庫種類（SQLite、
  PostgreSQL、MySQL）分開說明；移除 CLI〈目前的限制〉裡已過時的兩條。

## 0.6.0 — 分頁與稽核（已發佈，2026-11-12）

需求：所有清單都支援分頁；所有使用者的操作都要稽核，稽核要能匯出與封存。規格：console `CN-044`、
`CN-084`～`CN-086`，CLI `CD-111`，Identity `ID-063`～`ID-067`。

- **清單分頁**：每個清單端點都用 cursor 分頁（`next_cursor`，預設 50、上限 200），即時連線與待核准另帶 `total`；
  console 用共用的「載入更多」，輪詢保留已載入的頁數。CLI 的查詢命令讀完所有頁，`--json` 不會被安靜截斷。
  `qalum inspect --web` 本機網頁的請求清單也分頁，篩選改在 daemon 對所有紀錄做（`CD-112`）。
- **console 稽核頁**：篩選、新到舊分頁、匯出整份 JSON Lines。
- **稽核匯出**：依 seq 分頁，游標在 `X-Qalum-Next-Cursor`；`qalum admin audit export`（原本就有）改為讀完每一頁。
  時間界線依實際時刻比較（原本界線那一秒的記錄會放錯邊）。
- **稽核事件盤點**：每個寫入端點對照稽核事件（`CN-086` 的表，由測試對照路由），補上原本沒有紀錄的五處。
- **稽核封存**：`audit.archive.dir`。到期記錄先寫成 JSONL 與 manifest（含鏈頭、鏈尾雜湊）、讀回逐筆比對，
  再與鏈上的邊界記錄一起刪除；任何失敗都不刪。隨時封存：`qalum admin audit archive [--before] [--dry-run]`
  （`POST /admin/audit/archive`，`audit:export`）。`verify` 跨封存邊界驗證，並檢查封存檔。
- **一併修正**：`verify` 遇到斷鏈回 500 而不是斷點；`admin user list --status pending`、`session list --user` 回 400；
  CLI 清單與匯出被安靜截斷。
- **時程**：到期刪除在 server 啟動時執行，預設保留 365 天，所以封存必須趕在第一批稽核記錄滿 365 天之前發佈。

風險：

- 清單的回應形狀與預設上限改變，屬**破壞性**。0.5.0 以前的 CLI 對 0.6.0 的 server，
  `qalum admin` 的清單只印 50 筆、不會報錯，CLI 要一起升級。
- 封存會刪資料，屬**高風險**：有 dry-run；寫出的檔案讀回逐筆比對、筆數不符就不刪；刪除與邊界記錄在同一交易。
  **回滾**：0.6.0 沒有 schema 變更（仍是 13），可以換回 0.5.0 的執行檔，但要先從設定檔與環境變數拿掉 `audit.archive`：
  0.5.0 不認得這個 key，以狀態碼 2 結束。已封存移出的記錄留在封存目錄的 JSONL，不會自動回到資料庫；
  在封存過的資料庫上，0.5.0 的 `verify` 會回 `internal error`。

隨 0.6.0 一起發佈、但不在上面的規劃內：

- `login --qrcode`：登入網址下方多顯示 QR code（CD-110）。
- `config` 寫入命令寫到哪一份設定，照 `git config` 的規則（CD-093），屬**破壞性**。
- 安裝腳本裝完自動設定 Tab 補全。
- console：瀏覽器回報固定偏移時區（`Etc/GMT±N`）時，依偏好語言的地區推測地點並提示。

## 0.7.0 — 協定改版＋可以提前做的項目（已發佈，2026-11-25）

**A. 協定改版：daemon API＋通道協定**（M1–M6、P1、P2 已完成，2026-11-22）

CLI 和 daemon 之間的 IPC 從逐行 JSON 改成 REST，比照 Docker Engine API：傳輸照樣走只有擁有者能存取的
named pipe／unix socket（CD-012），API 路徑帶版本、有 OpenAPI 規格，CLI 也改用這套 API。同一版加上桌面版需要的
daemon 端點，以及比照 Docker container 的 connect 生命週期：可以設定隨開機啟動；server 主動切斷不重連；
server 重啟會重連。CLI 和 server 之間的通道協定則從「版本必須完全相同」改成可以協商版本，為之後的擴充做準備。
設計、端點對照與完成條件見
[`docs/design/PLAN.qalum-daemon-api.md`](docs/design/PLAN.qalum-daemon-api.md)；桌面版本身另有計畫
[`docs/design/PLAN.qalum-desktop.md`](docs/design/PLAN.qalum-desktop.md)，排在 0.8.0。

| 里程碑 | 內容 | 風險 |
|---|---|---|
| M1 骨架 | HTTP over IPC、`Host`／`Origin` 檢查、`/_ping`、`/version`、`/info`、OpenAPI 初版、版本協商；先讓 `ps` 走新協定 | 中 |
| M2 全部換成端點 | 其餘 op 全部換成端點；移除逐行 JSON；加上過渡用的舊協定 `stop`；改寫 DESIGN §5 | 中；升級時屬破壞性 |
| M3 daemon 生命週期 | `qalum daemon start`；`daemon status --json` 在 daemon 沒跑時也輸出 socket；`/events` 訂閱期間暫停閒置倒數（增訂 CD-013、CD-014） | 低～中 |
| M4 依名稱連線 | 設定與憑證的解析抽成共用套件；`/connections` 端點，只用已存的憑證 | 中 |
| M5 由 daemon 負責登入 | `runLogin` 抽成共用套件；`/logins` 端點；私鑰不離開 daemon 行程；CLI `login` 的行為不變 | **高** |
| M6 connect 生命週期 | 重啟政策；三個平台隨開機啟動（開機時就啟動，不需要先登入）的安裝與移除；server 主動切斷不重連，server 重啟會重連 | 中 |
| P1 通道協定版本協商 | 交握時交換支援的版本範圍，取最高的共同版本；新舊版本互通，加入協商本身不破壞相容性 | 中 |
| P2 通道訊框 | 依 B 的吞吐量量測結果決定要不要換 binary 訊框；要換，就作為可以協商的新版本 | 中 |

**B. 吞吐量量測**（已完成，2026-11-22）

- 在 Linux 上量測位元組吞吐，作為 P2 通道協定改用 binary 訊框的依據。

**C. pprof**（已完成，2026-11-24；`OBS-008`）

- 採建議方案 B2：獨立 debug 埠，預設綁 `127.0.0.1`。問題現場能直接抓，規定不用改；代價是多佔一個埠。
- 其他方案：A：admin 埠＋開關，預設關（要修改「admin listener 只提供 health 與 metrics」的規定，要重啟才能開）；
  B1：獨立 debug 埠，預設關（要重啟）；C：admin 埠永遠開。
- 任何方案都不得掛 `/debug/pprof/cmdline`：命令列上的密碼會原樣吐出。

**D. 正式部署範本**：移到〈不排版號〉（2026-11-24 決定）。

**E. console 即時畫面改用推送**（已完成，2026-11-22）

- 總覽、通道等即時畫面從輪詢改為由 server 推送。

**F. 語言檔清理**（已完成，2026-11-22）

- 加上反向測試：語言檔出現沒有人用的條目時測試失敗。

**G. 整理 0.7.0 的 CHANGELOG**（已完成，2026-11-24）

- CHANGELOG 的維護方式本身移到〈不排版號〉（2026-11-24 決定）。

**H. [Remote v1：從 Web Console 開關裝置上的既有通道](docs/design/PLAN.qalum-remote.md)**（已完成）

- 隨 0.7.0 發佈。

**I. 權限、設定系統與存取管理**（已完成）

- 權限改由 provider 授予（`AUTH-070`～`AUTH-075`）；設定系統照 ABP（`SET-001`～`SET-009`，
  [`DESIGN.qalum-settings.md`](docs/design/DESIGN.qalum-settings.md)）；主控台「存取管理」取代「使用者」
  「待核准」「角色」，可以建立、改名、刪除自訂角色。

風險：

- A 升級時屬**破壞性**：新版 CLI 和升級前就在跑的 daemon 協定不同。
- A 的 M5 牽涉身分驗證，屬**高風險**。回滾方式：CLI `login` 不經過 daemon，拿掉 `/logins` 路由即可回滾。
- A 的 M6 會在作業系統寫入開機項目，安裝可能需要管理員權限。macOS 開機時啟動的 daemon，socket 路徑必須和登入後的
  CLI 一致；目前沒有 Mac，無法實測。
- A 的 P1 協商本身不能破壞相容性：用改動前的舊 binary 和新 binary 交叉實測新舊四種組合。
- E 是 console 與 server 之間的 API 變更，屬中風險。B、C、F、G 屬低風險；B、G 不動程式。
- H、I 讓資料庫 schema 從 13 升到 18：升級後不能直接換回舊版 binary（`ID-019`），回滾要還原升級前的資料庫備份。
  I 牽涉授權，屬**高風險**。

## 0.8.0-dev — Qalum 開源分叉移植（Phase 1）＋桌面版＋移除升級過渡

**A. Qalum 開源分叉與品牌移植（Phase 1）**

- 完整更名為 `qalum`（Go module `github.com/developers-homelab/qalum`、CLI `qalum`、`qalum-compose`、`qalum-server`、`Qalum.Desktop`、環境變數 `QALUM_*`、標頭 `X-Qalum-*`）。
- Web Console 與 Desktop 換裝為台灣穿山甲四時光影主題（清晨・回巢／白天・巢中睡覺／傍晚・甦醒／夜晚・起床活動），單一四時軸同時驅動全頁 WCAG 2.2 AA 語意色票與多層洞穴插畫。
- 採用 **Apache-2.0** 授權（[`LICENSE`](LICENSE)），CI／發版與安裝腳本全面遷移至 GitHub Actions、GitHub Releases 與 GHCR（`ghcr.io/developers-homelab/qalum-server`），保留本機驗收環境 `deployments/runestone/`。

**B. 桌面版（Qalum Desktop）**

- 原生桌面版已實作，包含通道、資料夾、連線組、日誌、登入、本機憑證、Remote、系統匣及四時光影外觀。
  設計與實作界線見 [`DESIGN.qalum-desktop.md`](docs/design/DESIGN.qalum-desktop.md) 與
  [`PLAN.qalum-desktop.md`](docs/design/PLAN.qalum-desktop.md)。
- 比照 Docker Desktop：桌面版是 daemon 的另一個 client，安裝時附帶 CLI；不裝桌面版，CLI 照樣能用。用 Avalonia（C#）
  開發，支援 Windows、macOS、Linux，只透過 0.7.0 的 daemon API 和 daemon 溝通。

**C. 移除升級過渡**（已完成）

- 移除 0.7.0 為升級過渡保留的舊協定 `stop`，以及相關文件。

風險：

- repo 多一套 .NET 工具鏈，CI 多一條建置流程；目前沒有 Mac，macOS 版沒有實機驗證。

## 0.8.0（Phase 2）— `qalum-server` 以 panGOlin Framework 重構

- 在 Phase 1 更名與品牌移植驗證完成後，以 [panGOlin Framework v0.5.0](https://pangolin-framework.github.io/pangolin/docs/0.5.0/) 重構 `qalum-server` 的模組與啟動架構。
- 範圍限定於 server 內部結構重構，維持既有通道協定、Console API、資料庫 schema 與所有合規／整合測試通過。

## 0.9.0 — 事件通知＋系統資料匯出／匯入

兩者合併在同一版。匯入屬高風險，回滾時仍要能單獨關閉匯入。

**A. 事件通知（右上角鈴鐺）**

- 對象：管理員的待辦，以及使用者自己的安全事件。只做站內通知，用輪詢。
- 新增 `notification` 表（schema migration：升級後不能換回舊的 binary，見 `ID-019`）。
- 事件從稽核的寫入點扇出；列表（沿用 0.6.0 的分頁）、未讀數、標為已讀；已讀的通知到期清理。
- 憑證閒置提醒（`ID-033`）。

**B. 系統資料匯出／匯入（資料備援）**

- 範圍：身分與設定（users、roles、憑證、OIDC providers）。稽核走 0.6.0 的封存；暫存資料不備份。
- 用**邏輯匯出**（經由 ent 讀寫），不複製資料庫檔：SQLite、PostgreSQL、MySQL 通用，也能用來跨資料庫搬移。
- `qalum admin backup export`／`restore`：檔案帶 schema 版本與各表筆數；只接受同版或較舊的 schema；
  dry-run、需要確認、單一交易、失敗零寫入。
- 動工前要先決定：加密的 secret 欄位要不要隨匯出（依 [`DESIGN.qalum-identity.md`](docs/design/DESIGN.qalum-identity.md) 的加密段落）。

**C. 管理員 session 管理**

- 管理員可以看、撤銷 console 登入 session；和 A 一樣會產生通知與稽核事件，所以和 A 放在同一版。

## 1.0 之後

- **TCP／UDP 通道**：建立在 0.7.0 P1 的版本協商上，以新的協定版本加入，舊 CLI 的 HTTP 通道不受影響。

## 不排版號

**正式部署範本**

- 範本只是部署檔與文件，不在發佈的執行檔裡，不必等版號。
- 要等[組織計畫](docs/design/PLAN.qalum-organizations.md)有結論：它會要求反向代理加 SNI 直通、DNS 加萬用記錄，
  先做範本可能要重做。
- 建議方案 T1：Traefik＋DNS-01（參數化的正式反向代理範本；本機開發驗收環境已提供 `deployments/runestone/`）。
  其他方案：T2：Caddy＋DNS-01（需自建映像）；T3：維持現狀。範本不放密碼。

**CHANGELOG 維護方式**

- 處理 CHANGELOG 的維護成本，方案待討論。

## 授權

- 本開源專案採用 **Apache License 2.0**（見 [`LICENSE`](LICENSE)）。

## 不做

- **webhook、email 通知**：沒有需求證據。之後有具體情境再加通道；事件來源設計成不用改。
- **SCIM、組織**：不排。
- **公開網址的存取控制**：交給被公開的服務自己。用途是讓使用者即時操作原型、一起討論，多一層驗證反而不方便。
- **逐名稱即時簽發憑證取代 wildcard 憑證**：每個通道名稱都會進 Certificate Transparency log 而公開，
  Let's Encrypt 對同一註冊網域也有每週 50 張的上限。
