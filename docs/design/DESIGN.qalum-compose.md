# qalum 連線組（stack）與 compose plugin 規格

**定案：** 2026-11-30
**名詞：** 照 [`GLOSSARY.md`](GLOSSARY.md) §2a。連線組（stack）是一個 compose 檔描述的一組連線；compose plugin 是管理它的
CLI plugin。
**介面：** daemon API 1.2 的 `/stacks`（[`qalum-daemon.yaml`](../api/qalum-daemon.yaml)）。

## 1. 為什麼有它

`qalum connect` 一次開一條連線；一個 repo 常常要同時開好幾條，而且有先後（例如 API 先開，前端再開）。
目錄層設定（`CD-090`）描述「有哪些連線」，沒有地方表達「要開哪幾條、照什麼順序」。compose 檔比照
docker compose：docker compose 的一個 service 等於一次 `docker run` 的選項；這裡的一條連線等於一次
`qalum connect` 的選項，再加上 compose 才有的相依（`dependsOn`）與 profile。

連線組由 daemon 登記與執行，不由 plugin 執行：Desktop 只能使用 daemon API（`DT-`），要在 Desktop 加入並啟動
連線組，daemon 就必須認得它；解析與排序也因此只有一份 Go 實作。compose plugin 是 daemon API 的薄 client。

## 2. compose 檔

**ST-001** — 格式是 YAML，頂層鍵與目錄層設定相同，另加 `name`：

```yaml
name: shop
servers:
  staging:
    host: tunnel.example.com
currentServer: staging
randomFallback: reject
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
    inspect: true
    profiles: [debug]
```

- `servers` 的每一項是 `host`（同 `ServerEntry`，名稱是鍵）。`currentServer`、`randomFallback` 同目錄層設定。
- `connections` 的每一項是一條連線，名稱是鍵，欄位同目錄層設定的連線（`app`、`serviceHost`、`servicePort`
  ——數字或 `auto`——、`serviceDir`、`servicePortRange`、`serviceProtocol`、`serviceSni`、`serviceTlsVerify`、
  `randomFallback`、`inspect`、`inspectMaxEntries`、`inspectMaxMB`），另加 `dependsOn`（連線名稱的清單）與
  `profiles`（profile 名稱的清單）。連線不指定 server（同 `ConnectionEntry`）。
- 不收 `detach`（由 `up -d` 決定）與 `restart`（daemon 啟動時不恢復連線組）。
- 不認得的鍵、型別不符、`dependsOn` 指到不存在的連線、`connections` 是空的，都是錯誤（`stack_invalid`），
  訊息指出檔案與位置。v1 不做變數替換（`${VAR}`、`.env`）。
- 連線自足：不引用使用者已存的連線。

**ST-002** — 找檔：從起點目錄往上找最近的 `qalum-compose.yaml`，規則同 `CD-090`（不越過使用者的家目錄，
家目錄本身不算）。`qalum compose -f <檔案>` 直接指定，檔名不限。compose 檔所在的目錄是連線組的
**目錄**：`serviceDir` 相對於它，自動 port 在它底下找 server（`CD-095`、`CD-096`）。

**ST-003** — `name`：小寫英數、`-`、`_`，以英數開頭（同 docker compose 的 project name）。沒寫時取連線組目錄的
名稱，轉小寫並去掉不合法的字元；結果是空字串就是錯誤，要求在檔案裡寫 `name`。連線名稱沿用 CLI 的規則
（不是空白）。

**ST-004** — `dependsOn`：一條連線等它相依的每一條都 connected 才開。照相依排序（拓撲排序；同一層依檔案中的
順序），一條一條開。有循環是錯誤，一條都不開。

**ST-005** — 開哪些：
- 沒指定連線時，開沒有 `profiles` 的全部連線，加上 `--profile` 指定的 profile 的連線。
- 指定連線名稱時只開那些；指定的連線即使有 profile 也開。
- 被選到的連線所相依的連線一起開（不論它有沒有 profile）。

**ST-006** — server：一次 `up` 的全部連線開在同一台 server：`--server`，否則 compose 檔的 `currentServer`，
否則連線組目錄的有效預設（`CD-091`：目錄層設定、使用者層）。不支援同一個連線組分散在多台 server。
compose 檔的 `servers` 與目錄層設定的 server 一樣是外來輸入，`CD-092` 照樣適用：同名異址報錯、同址異名改用
使用者的名稱、新的 server 沒有金鑰要先登入（client 以 `POST /logins` 帶位址與名稱登入，成功後存進使用者層）。

**ST-007** — compose 檔是跟著 repo 來的外來輸入，與目錄層設定相同：`CD-024`（非 loopback 的本機服務位址要警告）、
`CD-104`（repo 開啟的錄製要說明）、關閉中的固定 port 在開啟前拒絕（同目錄層設定的連線；連線組沒有 `--no-check`）。

## 3. 登記

**ST-010** — daemon 把連線組記在 `<設定目錄>/stacks.json`（`CD-019`）：名稱、compose 檔的完整路徑、目錄。
- 名稱在 daemon 內唯一。另一個檔案要以同名登記時拒絕（`stack_exists`），說明是哪個檔案占用、請在檔案裡寫
  不同的 `name`。同一個檔案再登記一次，回傳既有的那一筆。
- `qalum compose up` 會先登記，所以從 CLI 開過的連線組也出現在 Desktop 與 `GET /stacks`。

**ST-011** — 每次 `up`、`GET /stacks/{stack}` 都重讀 compose 檔，檔案改了就生效。檔案不見了、讀不到、內容不合法時
連線組仍然在，`error` 說明原因，可以移除。檔案裡的 `name` 與登記的名稱不同時 `up` 拒絕
（`stack_name_changed`），說明要先移除再重新加入。

**ST-012** — 移除（`DELETE /stacks/{stack}`、Desktop 的「移除」）：先 down，再從 `stacks.json` 刪除；compose 檔不動。

## 4. 開與關

**ST-020** — `up`：照 ST-004 的順序一條一條開，每一條走 `POST /connections/{name}/connect` 同一條路（合併、`CD-092`、
自動 port、關閉中的 port 檢查）。已經以這個連線組的身分在執行的連線不動。自動 port 有多個候選時回
`auto_port_ambiguous` 與候選，client 選定後帶 `pids` 再送一次。

**ST-021** — 一條連線失敗或進入重試，就不開後面的；回應是那個錯誤，`connection` 指出是哪一條。detached 時已經開好的
保留；attached 時這次開的通道與串流同生共死（ST-022），串流以 `end` 結束時一併關閉。開啟任何通道之前能查出的拒絕
（name 改了、指定的連線不存在、通道名稱被占用、server 沒有金鑰、自動 port 有多個候選、固定 port 關閉中）一條都不開。

**ST-022** — attached（compose 預設）：daemon 回串流，逐一報告各連線的通道與日誌；client 關閉串流（Ctrl-C）時，
daemon 關閉這次開的通道，不動這次之前就在執行的。detached（`-d`、Desktop 一律如此）：全部 connected 後回應，
通道由 daemon 持有。

**ST-023** — `down`：照反向相依順序，關閉 compose 檔中每一條連線以這個連線組身分執行的通道，不論是誰開的
（compose、Desktop）。通道屬於這個連線組、但連線已經不在檔案裡的是孤兒：`--remove-orphans` 時先關；否則留著。
檔案不見或不合法時沒有順序可依，關閉這個連線組的全部通道。`down` 之後連線組仍然登記，可以再 `up`。

## 5. 通道

**ST-030** — 連線組的通道在 daemon 裡叫 `<連線組>-<連線>`（`shop-web`）。`TunnelInfo.stack` 是連線組名稱、
`stack_connection` 是檔案中的連線名稱、`dir` 是連線組目錄。歸屬一律看 `stack` 欄位，不從名稱拆
（`shop` 的 `web-api` 與 `shop-web` 的 `api` 都叫 `shop-web-api`）。這個名稱已經被不屬於這個連線組的通道占用時
（`already_running`），說明占用者是哪個連線組，或不是連線組的通道。

主程式的命令看到完整名稱（`qalum ps`、`qalum disconnect shop-web`）；compose 的命令用檔案中的短名稱
（`qalum compose logs web`）。

**ST-031** — Remote 不處理連線組：連線組的通道不進 Remote 快照（`RM-030`），主控台不能操作；`remote allow` 沒有
連線組的選項。

## 6. compose plugin

**ST-032** — `qalum-compose` 是 CLI plugin（`CD-129`），以 Go 寫成，輸出 `bin/cli-plugins/qalum-compose(.exe)`，
由安裝腳本的 plugin 目錄表安裝。命令：

| 命令 | 做什麼 | daemon API |
|---|---|---|
| `qalum compose up [-d] [--profile <p>]... [--server <名稱>] [<連線>...]` | 登記並開啟（ST-020～022） | `POST /stacks`、`POST /stacks/{stack}/up` |
| `qalum compose down [--remove-orphans]` | 關閉（ST-023） | `POST /stacks/{stack}/down` |
| `qalum compose ps` | 列出各連線與狀態 | `GET /stacks/{stack}` |
| `qalum compose logs [-f] [<連線>...]` | 合併各通道的日誌，行首加連線名稱 | `GET /tunnels/{name}/logs` |
| `qalum compose config` | 印出 daemon 解析、驗證後的結果，不登記、不開啟 | `POST /stacks?dry_run=true` |

檔案以 `--file <檔案>` 指定，簡寫 `-f`（同 docker compose：`qalum compose -f <檔案> logs -f`）；`logs` 命令之後的
`-f` 是 `--follow`，那裡的檔案要寫在命令前或用 `--file`。沒有指定時以目前目錄為起點（ST-002）。`up` 的 401
`not_logged_in` 帶著缺金鑰的 server 名稱與位址（`APIError.server`），plugin 以兩者登入。自動 port 有多個候選時，可以互動就讓使用者選、
再送一次；不能互動就列出候選並失敗（同 `CD-095`）。server 缺金鑰時，可以互動就經 `POST /logins` 登入後
再送一次；不能互動就說明哪台 server 缺金鑰。

**ST-033** — 語言與互動：plugin 讀不到使用者層，從 `GET /info` 的 `language`、`interactive` 取得；命令列的全域旗標
（原樣轉交給 plugin，`CD-129`）優先。

**ST-034** — 邊界：plugin 只透過 daemon API 使用 qalum。不讀寫 `~/.qalum`、不 import 讀寫 qalum 檔案的套件
（`internal/cli/config`、`internal/cli/remote`）、不解析 compose 檔、不執行 `qalum` CLI。依賴測試機械式地守住
這條邊界（比照 Desktop 的 `PluginBoundaryTests`）。plugin 自己算出 daemon 的 IPC 端點（API 文件的
「Finding the endpoint」）。daemon 沒在執行時不自行啟動（那要執行 CLI）：說明 daemon 沒在執行，並給出
`qalum daemon start`。
