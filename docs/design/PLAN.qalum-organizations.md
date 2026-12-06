# PLAN — qalum 組織、project 與網域服務

**狀態：** 草稿，討論中（2026-11-19）。**尚未排入 ROADMAP，尚未開工。**
**相關：** `DESIGN.qalum-identity.md` §1.8（權限）、§8（範圍外）·
`QALUM-Edge-Proxy-Specification-v0.1.md` §5（主機比對）、§9（TLS）·
[`PLAN.qalum-daemon-api.md`](PLAN.qalum-daemon-api.md)（P1 通道協定版本協商）·
[`PLAN.qalum-remote.md`](PLAN.qalum-remote.md) · [`PLAN.qalum-plugin-authorization.md`](PLAN.qalum-plugin-authorization.md)

這份文件是執行計畫，不是規格。凡是標「提議」的，是依已定案的決定推導出來、使用者尚未逐條確認的規則。

---

## 1. 目的

讓一台 server 給多個團隊使用：團隊之間有成員與管理的邊界，每個案子有自己的通道、成員與網址，網域與憑證由 server
統一取得與保管。

這等於修改兩項既有決定，所以先寫計畫討論：

- ROADMAP「不做」的「SCIM、組織：不排」，以及 `DESIGN.qalum-identity.md` §8 把「Organisations, teams, groups」列為
  範圍外。當初擱置的理由是：對團隊開發很實用，但複雜度太高。
- 規格 §9 把公開 TLS 完全交給部署（TLS-001、TLS-003），server 不處理憑證；ROADMAP「不做」也排除了逐名稱簽發憑證。

## 2. 現況（已查證）

| 項目 | 現況 | 出處 |
|---|---|---|
| 擁有者 | 通道、device key、API key 都只屬於一個人 | `DESIGN.qalum-identity.md` AUTH-074 |
| 權限 | role–permission，多對多；程式只檢查 permission，不檢查 role | AUTH-070、AUTH-072 |
| 權限的範圍 | 只有兩級：自己的，以及 `.any`（任何人的） | AUTH-073 |
| role | 表上已有 `builtin` 欄位；API 只能列出 role、授予與收回，不能新增或修改 role 與其 permission | `internal/db/ent/schema/identity.go:69`、`internal/console/handler.go:272` |
| 群組 | 只是登入時讀到的 claim，不存起來；沒有群組或組織的資料表 | `docs/server/README.md:779` |
| 通道網域 | 設定檔的 `domains:` 清單，可以多個，一個 `default: true` | `internal/config/config.go:69`、規格 CFG-001 |
| 主機比對 | 萬用比對只吃一層；前綴是「要求」，由 server 決定後回報 | HM-004、HM-009 |
| TLS | 由部署終結；萬用憑證只能用 DNS-01；規格明寫不得排除 server 之後自己終結 | TLS-001～003 |
| CLI 連線 | 只有 `server`、`app`（要求的前綴）與本機服務欄位，不能選網域 | `internal/cli/config/state.go:86` |
| 通道登記 | 訊息只帶 `prefix` | `pkg/protocol/wire.go:109` |
| 秘密的保管 | OIDC client secret 以 AES-256-GCM 封存，金鑰放在同一個資料庫的 `server_secret` | `internal/identity/sqlitestore/oidcprovider.go:20-54` |
| schema 遷移 | 啟動時套用，遇到未知的較新版本拒絕啟動，所以升級後不能換回舊 binary | ID-019 |

## 3. 已定案的決定（2026-11-13～2026-11-19 討論）

| 項目 | 決定 |
|---|---|
| project 這個字 | 保留給 server 端的 project，不和 CLI 的目錄層設定類比，也不改名 |
| project 的能力 | 四種都要：案子、一組通道（compose 的單位）、名稱空間、環境隔離；尤其是名稱空間。project 會成為子網域 |
| 組織成員 | 一個使用者可以屬於多個組織 |
| 授權原則 | permission-based：「誰可以做某件事」不是設計問題，一律定義成 permission，由持有者決定 |
| 網域的歸屬 | 網域管理獨立成一個服務，project 向它要資源；project 不包山包海。一個 project 可以要多個網域 |
| 組織主網域 | 組織可以指定 1 個主網域，未指定時由 server 依規則分配。project 只能在組織主網域底下開子網域，不能自己指定主網域；project 名稱只需在組織內唯一 |
| 分配規則 | 獨立設定，可以多組，其中一組是預設（§5.2 的 `organizations.domainZones`） |
| 共用通道網域 | 現有的 `domains:` 維持為 server 層級的共用通道網域，不是任何組織的主網域；它是必要的，維持靠反向代理 |
| 入口方式 | 每個通道網域有「入口方式」屬性：反向代理終結 TLS，或 server 自己依 SNI 終結 |
| 自訂網域 | 組織可以隨時申請使用自訂網域 |
| 更換主網域 | 新舊並行的過渡期長度放在 server 系統設定，由平台部署者設定；過期後管理員仍可解除 |
| 網域來源 | 用 provider 封裝。server 內的機制叫 **domain-provider**（一律寫全名，因為已經有 OIDC provider）；客戶端部署的程式叫 **domain-provider-agent**。domain-provider 可以接 console 內建的實作，或經網路連入的 agent |
| 照顧不會架設的人 | 不是所有使用者都有能力架 domain-provider-agent，所以 server 必須內建可用的實作 |
| 憑證來源 | 不一定走 ACME，也可以由 domain-provider 提供（非 Let's Encrypt 的憑證） |
| ACME | server 自己取得憑證，已定案。用現成套件，參考 Traefik 的接法（lego）。程式不得出現任何特定 DNS 供應商，也不需要、不應該知道部署用哪一家 |
| 憑證交付 | 兩種都允許：簽署請求（server 產生私鑰，對方只回憑證），以及直接交付（連私鑰一起） |
| 部署前提 | 平台管理方有能力分配專用網域並取得憑證。做不到的部署違反前提，不做退路：不把 project 壓進單一標籤，也不做只能用共用網域的特例 |

## 4. 資源模型

```text
平台（server）
├── 共用通道網域（domains:，靠反向代理）
├── domain-provider（內建實作、連入的 agent）
└── 組織 ──┬── 成員（使用者 × role）
           ├── 主網域（指定的，或依 domainZones 分配）
           ├── API key
           └── project ──┬── 成員（使用者 × role）
                         ├── 子網域（在主網域底下，可以多個，各有代號）
                         ├── 共用通道網域的使用
                         └── 通道
```

- **組織**：成員、管理委派與「不屬於個人的擁有者」的邊界。
- **project**：範圍加上綁定。它本身不管理網域、憑證或 TLS，只向網域服務要網域，拿到一個綁定。
- **網域服務**：負責網域的登記、入口方式、憑證、名稱規則與回收。規格的名詞定義本來就把 domain registry 列為 server
  的獨立一塊（規格 §2.2）。

**提議：**
- device key 屬於人，跨組織通用；API key 屬於建立它的組織。
- 共用通道網域所有 project 都能用，由 permission 控制。

## 5. 設計

### 5.1 授權（提議）

- **role 指派改成「主體 × role × 範圍」**，範圍有三種：平台、組織、project。判斷時由小到大找。
- **程式仍然只檢查 permission（AUTH-072）**，檢查時多帶「被操作的資源」，由資源推出它所屬的範圍。
- **自訂 role**：開放 role 的新增、修改、刪除；`builtin` 的 role 不能改刪。範圍化之後，自訂 role 才有實際用途（例如只給
  某個組織的稽核權限）。
- **新 permission**（照 AUTH-073 的命名）：

  | permission | 用途 |
  |---|---|
  | `organizations:create` / `organizations:write` / `organizations:delete` | 組織的建立、修改、刪除 |
  | `organizations:members` | 管理組織成員 |
  | `projects:create` / `projects:write` / `projects:delete` | project 的建立、修改、刪除 |
  | `domains:request` | 向網域服務申請網域（主網域、子網域、自訂網域） |
  | `domains:transition` | 更換主網域、延長或解除過渡期 |
  | `domainproviders:write` | 設定 domain-provider |
  | `domainproviders:serve` | 以 domain-provider-agent 的身分連入 |
  | `domainproviders:fulfil` | 手動完成工作單（manual 實作） |
  | `roles:write` | 自訂 role 的新增、修改、刪除 |

- 內建 role 的初始內容另訂，不屬於規則。

### 5.2 網域

**分配規則（設定檔）：**

```yaml
organizations:
  domainZones:
    - id: staging
      template: "{organization}.qalum.example.com"
      default: true
```

- 啟動時檢查，不通過就拒絕啟動（CFG-003 的做法）：
  - `{organization}` 剛好出現一次，而且自成一個標籤。
  - 展開後不得和 `domains:` 的共用通道網域、Control Host 重疊。
  - 每一組 zone 都要指到一個 domain-provider，缺了就拒絕啟動（提議）。
- 預設組織的主網域同樣照 `domainZones` 分配，沒有特例（提議）。

**網域的種類：**

| 種類 | 例子 | 誰能用 | 入口方式 |
|---|---|---|---|
| 共用通道網域 | `tunnel.qalum.…` | 所有 project（依 permission） | 反向代理（現況） |
| 組織主網域 | `acme.qalum.…`，或組織的自訂網域 | 組織 | 不直接開通道，只是子網域的上層 |
| project 子網域 | `shop.acme.qalum.…`，通道是 `web.shop.acme.qalum.…` | 一個 project | server 依 SNI 終結 |

- 萬用憑證只涵蓋一層，所以每個 project 子網域都需要自己的萬用憑證 `*.<子網域>.<主網域>`。
- 子網域在 project 內有**代號**（例如 `demo`、`internal`），CLI 用代號，不用主機名稱。
- HM-004 不用改：每個子網域底下仍然只比對一層。前綴唯一性本來就是以通道網域為範圍，不同 project 各有一個 `web` 自然成立。
- **名稱規則**：子網域名稱在主網域內唯一；保留字沿用 HM-006 的清單。

**更換主網域：**
- 新舊主網域並行一段過渡期，長度取自 server 系統設定。
- 提議的細節：
  - 期限在過渡開始時算好並存下，之後改系統設定只影響新的過渡。
  - 過期等於停用：舊網域上的請求回 `403`（規格 §11「Tunnel suspended by policy or quota」），不刪任何東西。
  - 持有 `domains:transition` 的人可以解除停用，給一個新期限或標明不設期限，並寫入稽核。
  - 釋放名稱是另一個明確的動作，之後進入冷卻期。

**回收的冷卻期（提議）：** 放掉的子網域或主網域，名稱不能馬上被別人拿走，否則舊網址會指到別人的服務。和前綴的保留期
（HM-015，預設 60 秒）同一個道理，但時間要長得多。長度放在系統設定。

**自訂網域：** 組織隨時可以申請。所有權由 server 獨立驗證（TLS-006），憑證另由 domain-provider 處理（§5.4）。

**Cookie 範圍：** SEC-003 現在剝掉放寬到通道網域的 `Domain=`。換成 project 子網域後，同一個 project 內的通道要不要
共用 cookie，**待討論**（§9）。

### 5.3 入口方式與 TLS 終結

每個通道網域有一個入口方式屬性：

| 入口方式 | 誰終結 TLS | 憑證從哪來 |
|---|---|---|
| 反向代理 | 部署的反向代理（現況） | 部署自己準備，server 不碰 |
| server | server 自己，依 SNI 選憑證 | domain-provider |

- **server 方式**：
  - server 多一個 TLS listener，有一個憑證庫，依 SNI 選憑證，不重啟就能加入新憑證。
  - 反向代理對兩層的主機名稱做 SNI 直通，不解 TLS；來源 IP 用 PROXY protocol 帶入（TP-012：逐 listener 明確開啟）。
  - DNS 只要一筆萬用記錄，涵蓋所有組織與 project 底下的名稱（DNS 萬用記錄的標準行為；尚未在正式 DNS 環境實測）。
- **入口要對得上，否則拒絕（提議）**：屬於 server 方式的主機名稱從代理的明文 listener 進來，或反過來，一律拒絕。兩條路的
  信任模型不同，混用等於繞過其中一邊的檢查。
- **scheme 與來源 IP 的推導分兩套**：代理方式照規格 §7；server 方式取自 TLS 連線與 PROXY protocol。
- **沒有可用的憑證時**：TLS 握手就會失敗，回不了錯誤頁，所以在開通道時就擋下，`connect` 報錯並說明這個子網域的憑證
  狀態（提議）。
- **TLS-001 仍然成立**：server 方式是新增的第二條路，不要求 server 擁有 443。
- **不在範圍**：Control Host 繼續靠反向代理（§10）。

### 5.4 domain-provider

server 核心只認 domain-provider 的介面，負責：保管憑證、依 SNI 終結、追蹤到期並開續期工作單。

**實作（提議）：**

| 實作 | 做什麼 | 對象 |
|---|---|---|
| `static` | 設定檔或 console 直接放憑證與私鑰 | 已有憑證的部署 |
| `manual` | 開工作單，由持有 `domainproviders:fulfil` 的人在 console 完成（交付憑證，或上傳簽好的憑證） | 不會架設任何程式的人；公司內部 CA |
| `acme` | server 自己用 lego 走 DNS-01 取得（§5.5） | 一般部署 |
| agent | domain-provider-agent 經網路連入 server，接工作單並回報 | 自己有網域與 DNS 系統的客戶 |

- **介面是非同步的**：開工作單 → 準備中 → 完成或失敗。manual 與 agent 共用同一套佇列與狀態；acme 與 agent 共用同一個
  套件（agent 可以在客戶那邊跑同一套 acme 程式）。
- **交付的兩種方式**：
  - 簽署請求：server 產生私鑰與 CSR，對方只回憑證，私鑰從不離開 server。
  - 直接交付：對方連私鑰一起交。
- **server 一律自己檢查交付的憑證**：與私鑰或 CSR 相符、名稱涵蓋所要求的網域、效期有效。不要求公開信任（公司內部 CA 的
  憑證也收）。
- **所有權驗證與憑證分開**（TLS-006：持有憑證不代表有權使用）：server 自己查 DNS 驗證；查不到的內部網域，由持有
  permission 的人手動核可（提議）。
- **順序（提議）**：工作單佇列與三個內建實作先做，agent 接在後面。

### 5.5 acme 實作

- **套件**：lego（`github.com/go-acme/lego/v5`）。以 v5.6.0 查證：`Certifier.ObtainForCSR(ctx, ObtainForCSRRequest)` 存在，
  文件寫明「The private key for this CSR is not required」；另有 `Obtain` 與 `Renew`。這是新相依（目前 `go.mod` 沒有），
  實作時採用當時的最新版。
- **續期走 `ObtainForCSR`**，不走 `Renew`：私鑰由 server 保管，送出去的只有 CSR。
- **續期門檻**：沿用 Traefik `getCertificateRenewDurations`（`pkg/provider/acme/provider.go`）依效期分級的表：

  | 憑證效期 | 到期前多久續期 | 檢查間隔 |
  |---|---|---|
  | ≥ 1 年 | 4 個月 | 1 週 |
  | ≥ 90 天 | 30 天 | 1 天 |
  | ≥ 30 天 | 10 天 | 12 小時 |
  | ≥ 6 天 | 2 天 | 2 小時 |
  | ≥ 1 天 | 6 小時 | 10 分鐘 |
  | 其他 | 20 分鐘 | 1 分鐘 |

- **失敗要退避並設上限**，不能形成無限重試（CA 有張數與失敗次數的限制）。
- **DNS 供應商不寫進程式**（提議的做法）：
  - Traefik 以供應商名稱建立 DNS challenge（`dns.NewDNSChallengeProviderByName`），供應商的帳號資訊從行程環境讀。
  - server 不能照搬：行程環境只有一份，多個 zone 用同一家供應商的不同帳號會互相衝突，也無法在 console 設定。
  - 改成每個 acme 實例一組 key/value 設定，鍵名照 lego 文件，程式不認識任何一個鍵；設定封存保管（§5.6）。
  - 每個實例在自己的子行程執行，子行程的環境只放該實例的值。
  - 子行程的介面、資源限制與錯誤回報，**實作前要先 spike**。

### 5.6 私鑰與秘密的保管（提議）

- 沿用 OIDC client secret 的封存做法（AES-256-GCM，資料列 id 當驗證資料，`oidcprovider.go:20-54`）。
- 現行做法的金鑰放在同一個資料庫，只防得住「看到資料表」，防不住拿到整個檔案的人（該檔案的註解自己這麼寫）。憑證私鑰
  風險更高，所以金鑰要能由部署者從環境提供；沒提供才退回 `server_secret`，並在啟動時警告。
- 每次交付都寫稽核：方式、交付者、憑證指紋。私鑰本身絕不寫進稽核或 log。

### 5.7 通道、CLI 與通道協定（提議）

- **CLI 連線設定只多兩個選填欄位**：project，以及子網域代號。不填 project 時落在預設組織的預設 project；不填代號時用
  該 project 的預設網域。
- **主機名稱由 server 決定並回報**（HM-009）。一條通道對應多個網址時，回報一份清單。
- **project 名稱重複**：使用者屬於多個組織、有同名的 project 時，寫成 `<組織>/<project>`；server 回報候選，不自動挑。
- **通道協定**：登記訊息加 project 與子網域代號，回應能帶多個網址。這是協定變更，排在 daemon API 計畫的 P1（版本協商）
  之後，以新版本加入；舊 CLI 照第 2 版，落在預設 project。
- **compose**：一個 compose 檔對應一個 server project（預定照 docker compose 的做法，尚未細談）。

### 5.8 遷移

- 建立預設組織與預設 project，既有使用者成為預設組織的成員，既有的 role 指派變成平台範圍。
- 既有通道、API key 歸屬預設組織的預設 project，繼續用共用通道網域，**既有網址一個都不變**。
- 新增資料表屬 schema 遷移：升級後不能換回舊 binary（ID-019）。
- 遷移本身要有 dry-run、筆數比對，並在單一交易內完成（比照 0.6.0 封存的做法）。

### 5.9 console 與稽核

- console：組織、project、成員、網域（含憑證狀態與到期）、domain-provider、工作單的頁面。
- 稽核事件帶組織與 project，供範圍內的 `audit:read` 篩選。現有每個寫入端點都有對應的稽核事件（CN-086 的表），新端點照
  同一張表補齊。

## 6. 對其他計畫的影響

這幾份是使用者自己的文件，本計畫只列出需要的修改，不直接改。

| 計畫 | 現在寫的 | 需要的修改 | 原因 |
|---|---|---|---|
| Remote v1 | `qalum remote allow web --project . --server work`；畫面以「shop / web」「個人 / nas」分組，「shop 專案目錄」指目錄層設定 | 改成 `--local`／`--global`，分組不叫專案 | project 是 server 端的保留字；CLI 規格選設定層用的是 `--global \| --local`（`DESIGN.qalum-cli.md:162`），沒有 `--project` |
| Remote v1 | 資格是系統預設加上每個帳號「跟隨系統／允許／拒絕」的專用設定 | 改成一個 permission（例如 `remote:use`），範圍可以限定組織；「系統預設拒絕」就是預設的 `user` role 不含它 | 授權一律 permission-based |
| Remote v1 | 預計網址 `https://shop-web.tunnel.example.com`；送指令前驗證帳號、裝置、配對 | 快照帶 project 與子網域代號；送指令前也要驗證操作者在該 project 有開通道的 permission；網址範例改成 `<通道>.<子網域>.<主網域>` | 通道一定屬於某個 project；把兩個名稱壓進同一個標籤是已排除的形式 |
| 外掛授權 | 授權綁定「server／通道名 → 本機目標」，換發行者、server 位址、目標時要重新核准 | 授權範圍加上 project 與子網域代號，兩者改變也要重新核准；審核畫面的公開網址標明是「預計」 | 同一個 `web` 換 project 或網域就是公開到另一個網址；實際網址由 server 決定（HM-009） |
| daemon API | M1 的內容與完成條件沒有本機 IPC 驗證；只在 M4 後面加了一段指向外掛草稿 | 把擁有者憑證與 `401` 寫進 M1 的內容、完成條件與 §6 的規格修改 | 外掛草稿要求 M1–M2 起只知道 socket 的程式一律 `401`；這會影響每一個 client，包括桌面版 |
| ROADMAP | 「不做」：「SCIM、組織：不排」；「逐名稱即時簽發憑證取代 wildcard 憑證」 | 本計畫定案後，移除「組織」；憑證那一條改寫成「不逐通道簽發，每個子網域一張萬用憑證」，理由（CT log、張數上限）仍然成立 | 本計畫推翻了這兩項 |

## 7. 里程碑（提議）

高風險的兩塊（多租戶邊界、私鑰保管與 TLS 終結）分開做、分開回滾。

| 里程碑 | 內容 | 風險 | 完成條件 |
|---|---|---|---|
| O1 範圍化授權 | 主體 × role × 範圍；自訂 role；permission 檢查帶資源 | 中 | 既有的權限測試全部不改並通過；每個 permission 在三種範圍下的允許與拒絕都有測試；`builtin` 的 role 不能改刪 |
| O2 組織與 project | 資料表、遷移、成員、通道與 API key 的歸屬；console 頁面；稽核帶範圍 | **高**（多租戶邊界、不可逆遷移） | 遷移 dry-run 筆數與實際相同；跨組織讀寫一律拒絕（API 逐一測）；既有網址不變；用 runestone 實際驗證兩個組織各自看不到對方的通道與稽核 |
| D1 網域服務與 server 終結 | 網域登記、入口方式、TLS listener、憑證庫；`static`、`manual`；工作單佇列；私鑰封存 | **高**（私鑰、TLS） | 入口不符一律拒絕；交付的憑證不符私鑰或 CSR、名稱不涵蓋、過期都拒收；稽核與 log 不含私鑰（測試斷言）；runestone 上以 SNI 直通實際連通 |
| D2 acme | lego、每個實例的設定與子行程、續期與退避 | 中 | 用 Let's Encrypt staging 環境實際取得與續期；程式碼裡沒有任何 DNS 供應商名稱（測試或 lint 斷言） |
| D3 主網域與子網域 | `domainZones`、組織主網域、project 子網域與代號、更換主網域的過渡期、回收冷卻期；CLI 連線欄位；通道協定新版本 | 中～高（協定變更） | 依賴 daemon API 的 P1；新舊 CLI 交叉實測（舊 CLI 落在預設 project）；過渡期到期回 `403`、解除後恢復 |
| D4 自訂網域 | 所有權驗證、自訂主網域 | 中 | 未通過驗證的網域不能綁定；驗證失效後的行為有測試 |
| D5 domain-provider-agent | agent 連入、工作單、兩種交付方式 | 中（新的對外介面） | agent 只能完成派給它的工作單；以簽署請求交付時私鑰不離開 server |

順序：O1 → O2；D1 → D2；D3 需要 O2、D1 與 daemon API 的 P1；D4、D5 在 D3 之後。O 與 D1、D2 可以平行。

## 8. 風險與回滾

- **O2 的遷移不可逆**（ID-019）：回滾只能從遷移前的備份還原。0.9.0 的系統資料匯出若先完成，可以當作遷移前的備份手段。
- **D1 牽涉私鑰**：server 方式的入口可以整個關掉（網域改回反向代理方式），不影響共用通道網域。
- **D3 是通道協定變更**：靠 P1 的版本協商，新舊兩端協商出共同版本，不必同時升級。
- **部署變更**：反向代理要加 SNI 直通規則、DNS 要加萬用記錄。「正式部署範本」（ROADMAP〈不排版號〉）會受影響，
  兩者的順序要排。

## 9. 待討論

- 同一個 project 內的通道要不要共用 cookie（SEC-003 的邊界改在哪一層）。
- 內建 role 的初始內容。
- compose 檔格式與外掛探索機制的細節（預定照 docker compose）。
- 版號與排程（尚未排入 ROADMAP）。

## 10. 不在範圍

- Control Host 由 server 終結 TLS（完全不需要反向代理）：會動到 console 與控制通道的 TLS，範圍大很多。
- 逐通道簽發憑證：每個子網域一張萬用憑證，不為單一通道簽發。
- SCIM 與目錄同步。
- 單一主機名稱直接對應一個服務（`demo.customer.com` → 某 project 的某個服務）：需要 server 端有穩定的對象可以指，規格裡
  這個角色是 App Registry（HM-010 的 Claimed 前綴），它目前實作到什麼程度要另外查。

## 11. 來源

- lego：https://pkg.go.dev/github.com/go-acme/lego/v5/certificate
- Traefik ACME provider：https://github.com/traefik/traefik/blob/master/pkg/provider/acme/provider.go
- Docker CLI 外掛機制：https://github.com/docker/cli/blob/master/cli-plugins/manager/manager.go
- docker compose 的 project name：https://docs.docker.com/compose/how-tos/project-name/
