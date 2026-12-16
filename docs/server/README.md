# Qalum Server 部署指南

`qalum-server` 接受客戶端從外面建立進來的 WebSocket 通道，並把打到公開網址的
請求沿著通道送回客戶端。它只講 HTTP：TLS、憑證、以及 443 埠的擁有權都交給前面的
反向代理。

```
Internet ──▶ 反向代理 (TLS + wildcard 憑證) ──▶ qalum-server ──▶ 通道 ──▶ 使用者的機器

qalum-server
  ├─ 公開監聽埠 (:18080)  通道流量、控制通道 /connect、console API
  ├─ 管理監聽埠 (:18081)  /healthz、/readyz、/metrics
  └─ 除錯監聽埠 (127.0.0.1:8082)  /debug/pprof/
```

管理監聽埠與除錯監聽埠各是獨立的 listener，都不應該經過反向代理對外開放。

## 部署前提

你需要三樣東西：

| 項目 | 說明 |
|---|---|
| **Control Host** | 客戶端連進來的主機名稱，例如 `control.example.com` |
| **Tunnel Domain** | 通道網址的父網域，例如 `tunnel.example.com`；每條通道拿到的是 `<名字>.tunnel.example.com` |
| **Wildcard DNS + 憑證** | `*.tunnel.example.com` 要能解析到反向代理，而且要有涵蓋它的憑證 |

Tunnel Domain 比 Control Host 深一層是刻意的：通道網址是使用者可控的字串，讓它和
控制平面共用同一層會讓兩者的信任邊界糊掉。

Wildcard 憑證只能透過 DNS-01 challenge 取得，HTTP-01 不支援 wildcard。另外要注意
wildcard 只涵蓋**一層**：`*.example.com` 不涵蓋 `myapp.tunnel.example.com`，所以
`tunnel.example.com` 需要自己的那一張。

## 最小部署（Docker，不需反向代理）

適合 CI 與本機開發：server 直接跑在 loopback 上。

```bash
cd deployments/docker
docker compose up -d
```

這個 compose 只把連接埠發布在 `127.0.0.1`，所以外部連不到。設定檔有兩份，差別只在
綁定位址：

| 檔案 | 用途 | listen |
|---|---|---|
| `config.container.yaml` | 給容器掛載用 | `0.0.0.0` |
| `config.yaml.example` | 直接在主機上跑 binary | `127.0.0.1` |

容器裡必須綁 `0.0.0.0`。Docker 發布連接埠是 NAT 到容器的 bridge 位址，綁在容器自己
的 loopback 上從主機是連不到的——連線會被 docker-proxy 接受然後直接關閉，看起來像
空回應。更麻煩的是健康檢查是在容器**內**跑的，所以照樣通過：容器顯示
`Up (healthy)`，主機卻打不通。限制外部存取的是 compose 裡的
`127.0.0.1:18080:18080` 發布規則，不是綁定位址。

直接跑 binary：

```bash
go build -o bin/qalum-server ./cmd/qalum-server
bin/qalum-server -config deployments/docker/config.yaml.example
```

## 放在反向代理後面

不論用哪一種代理，四件事必須成立：

| 要求 | 為什麼 |
|---|---|
| **保留原始 Host** | server 靠 Host 決定這個請求屬於哪一條通道。代理若改寫成後端位址，所有通道都會找不到 |
| **關閉緩衝** | 通道是串流的。代理若把回應整包收完才送出，串流回應會卡住直到結束 |
| **idle timeout ≥ 120 秒** | 控制通道是長連線，代理的閒置逾時比 keepalive 短就會週期性斷線重連 |
| **不限制讀取 request 的時間** | 通道裡的上傳可以很久。代理對「讀完整個 request」設上限時，超過的上傳會被代理切斷（Traefik 2.11 與 3.x 預設 60 秒） |
| **設定 `proxy.trustedProxies`** | 沒有它，`X-Forwarded-For` 不會被採信，所有記錄下來的來源位址都會是代理的位址。設錯時 server 會在 log 警告（見疑難排解） |

### trustedProxies 要填代理的位址，不是代理所在的網路

這是最容易寫錯的一項。填一整段網段有兩個實際後果：

1. **任何能到達那個網段的東西都能偽造來源。** 在 docker 環境裡，共用網路上的其他
   容器都算在內，它們送的 `X-Forwarded-For` 與 `X-Forwarded-Host` 都會被採信。
2. **真正的來源位址反而會被丟掉。** 代理自己的位址也在範圍內，於是由右往左走
   forwarded 鏈時，真正的客戶端會被當成另一個受信任的 hop 略過——session 記錄、
   稽核記錄與 console 的即時視圖裡，每一筆的來源位址都會變成代理的位址。

代理的位址通常會隨環境重建而變，所以適合在啟動時讀，而不是寫死在設定檔裡：

```bash
EDGE=$(docker inspect <代理容器> --format \
  '{{(index .NetworkSettings.Networks "<網路名稱>").IPAddress}}')
QALUM__PROXY__TRUSTED_PROXIES="$EDGE/32" docker compose up -d
```

寫單一位址（`192.0.2.10`）與寫 `/32` 的效果相同。（2026-10-30 之前，單一位址會通過設定檢查、
卻在解析時被丟掉，結果什麼都不信任。）

如果代理的位址真的無法預知，`proxy.trustedHopCount` 是另一條路：直接說明代理鏈有
幾層，不看位址。兩者互斥，同時設定會讓 server 啟動失敗。這個模式不看 peer 是誰，所以只有確實從轉送鏈
取到的位址會標成經受信任的代理（console 連線表的「proxy」標籤、紀錄的 `client_address_trusted`）；
沒帶 `X-Forwarded-For` 直接連進來的請求，記錄的是傳輸對端，不會標。

**沒設好的代價不只是記錄錯位址。** 密碼登入的節流以來源位址計數（`ID-022`）：所有請求看起來都
來自代理時，大家共用同一個來源，任何人一小時內錯二十次密碼，所有人的密碼登入都要開始等待；任何人對
一個帳號錯五次，那個帳號的擁有者就要等——「誰猜錯誰等」只在看得到真正的來源時成立。

### Traefik

```yaml
services:
  traefik:
    image: traefik:v3.1
    command:
      - --entryPoints.web.address=:80
      - --entryPoints.websecure.address=:443
      - --entryPoints.websecure.transport.respondingTimeouts.idleTimeout=180s
      # 預設 60 秒：超過的上傳會被切斷（504）
      - --entryPoints.websecure.transport.respondingTimeouts.readTimeout=0
      - --entryPoints.web.http.redirections.entryPoint.to=websecure
      - --entryPoints.web.http.redirections.entryPoint.scheme=https
      - --providers.docker=true
      - --providers.docker.exposedbydefault=false
      # wildcard 憑證需要 DNS-01
      - --certificatesResolvers.le.acme.dnschallenge=true
      - --certificatesResolvers.le.acme.dnschallenge.provider=cloudflare
      - --certificatesResolvers.le.acme.email=admin@example.com
      - --certificatesResolvers.le.acme.storage=/acme.json
    ports:
      - "80:80"
      - "443:443"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
      - acme:/acme

  qalum-server:
    image: qalum-server:latest
    volumes:
      - ./config.yaml:/etc/qalum/config.yaml:ro
      - qalum-data:/var/lib/qalum
    labels:
      - traefik.enable=true
      # Traefik v3 這裡吃的是 Go regexp。v2 的 `{name:pattern}` 寫法解析得過、
      # router 也會顯示啟用，但什麼都比對不到。
      - 'traefik.http.routers.qalum.rule=Host(`control.example.com`) || HostRegexp(`^[a-z0-9-]+\.tunnel\.example\.com$`)'
      - traefik.http.routers.qalum.entryPoints=websecure
      - traefik.http.routers.qalum.tls=true
      - traefik.http.routers.qalum.tls.certResolver=le
      - traefik.http.routers.qalum.tls.domains[0].main=example.com
      - traefik.http.routers.qalum.tls.domains[0].sans=*.tunnel.example.com
      - traefik.http.services.qalum.loadbalancer.server.port=18080

volumes:
  acme:
  qalum-data:
```

Traefik 預設就是串流轉發、也保留 Host，所以上面只需要處理逾時與憑證。`readTimeout` 只能設在 entrypoint 上，
同一個 entrypoint 的其他服務也一起生效。若反向代理位址在容器環境中動態指派，可改用 `trustedHopCount: 1`。

### Nginx

```nginx
upstream qalum_backend {
    server 127.0.0.1:18080;
    keepalive 32;
}

map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 443 ssl;
    http2 on;
    server_name control.example.com *.tunnel.example.com;

    ssl_certificate     /etc/nginx/ssl/wildcard.crt;
    ssl_certificate_key /etc/nginx/ssl/wildcard.key;

    proxy_set_header Host $http_host;                 # 保留原始 Host
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;

    proxy_buffering off;                              # 關閉緩衝
    proxy_request_buffering off;

    proxy_read_timeout 180s;                          # idle timeout
    proxy_send_timeout 180s;

    location / {
        proxy_pass http://qalum_backend;
    }

    # 控制通道
    location /connect {
        proxy_pass http://qalum_backend;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
    }

    # Remote 的待命連線（0.7.0 起，只在 Control Host 上）
    location /v1/remote/connect {
        proxy_pass http://qalum_backend;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
    }
}
```

### Caddy

```Caddyfile
control.example.com, *.tunnel.example.com {
    tls {
        dns cloudflare {env.CF_API_TOKEN}    # wildcard 需要 DNS plugin
    }

    reverse_proxy 127.0.0.1:18080 {
        flush_interval -1                     # 串流，不緩衝
        transport http {
            read_timeout 180s
            write_timeout 180s
        }
    }
}
```

### 代理與 server 之間

如果代理與 server 之間會跨過不受信任的網路，那一段需要自己的保護（mTLS 或
WireGuard）——server 這一側是純 HTTP。

如果代理是用 HTTP/2 或 HTTP/3 連到 server，WebSocket 需要 extended CONNECT
（RFC 8441）才能成立；`Upgrade` 標頭在 HTTP/2 裡並不存在。最省事的做法是把往
server 的那一段固定成 HTTP/1.1。

同一張 wildcard 憑證被所有通道共用，這也代表個別通道的主機名稱不會出現在
Certificate Transparency 記錄裡。使用者想用自己的網域時，可以用
`_acme-challenge` CNAME 委派過來。

## 本機驗收環境（runestone）

`deployments/runestone/` 是接上既有 runestone 環境的版本，該環境已經提供 Traefik、
wildcard DNS 與 mkcert 簽發的 wildcard 憑證。

**runestone 一律用它自己的 CLI 操作，不要直接對它下 `docker compose`。**

```bash
runestone up          # 啟動環境：Traefik、共用網路、volumes
runestone status
runestone down
```

`runestone up` 除了起容器，也會建立 `runestone-network` 與共用 volumes；qalum 的
compose 以 `external: true` 接上那個網路，所以環境必須先起來。

> runestone 的 compose project 名稱就是 `runestone`，所以 `docker compose -p runestone down`
> 會關掉你的 Traefik。qalum 的 compose 已經用 `name: qalum-runestone` 固定自己的
> project 名稱，避免從目錄名推導出同名 project。
>
> 兩個 qalum deployment 的 project 名稱也必須不同（`qalum` 與
> `qalum-runestone`）：同 project + 同 service 名稱只會有一個容器，在其中一個
> 目錄下 `docker compose up` 會把另一個的容器換掉，換回來的那個會帶著另一份設定、
> 而且離開了共用網路。

憑證要多簽一張給 Tunnel Domain，否則每個通道主機名都會拿到 Traefik 的預設自簽憑證：

```bash
runestone certs create tunnel.local.developers-homelab.net
runestone certs install    # 把 root CA 裝進 OS 信任存放區，CLI 走 wss:// 需要
```

簽完之後要在 runestone 的 dynamic TLS 設定加一筆才會載入，見
`deployments/runestone/docker-compose.yml` 開頭的 TLS 說明。

然後啟動完整本機驗收生態（`qalum-postgres` PostgreSQL 16、`qalum-redis` Redis 7 與 `qalum-server`；`qalum-server` 透過 Traefik labels 掛載至 `runestone-network`，資料庫與快取僅留在專案私有 `default` 網路並僅對 `127.0.0.1` 開放整合測試埠）：

```bash
cd deployments/runestone
EDGE=$(docker inspect runestone --format '{{(index .NetworkSettings.Networks "runestone-network").IPAddress}}')
QALUM_TRUSTED_PROXIES="$EDGE/32" docker compose up -d
```

若需要一併驗證 MySQL 8.4，加上 `--profile mysql`：

```bash
docker compose --profile mysql up -d
```

本機整合測試可直接指向這些僅監聽 loopback 的服務（PostgreSQL 資料庫使用獨立 schema 隔離、Redis 使用 DB 1 與 server 的 DB 0 分隔）：

```bash
QALUM_TEST_POSTGRES_URL="postgres://qalum:qalum@127.0.0.1:25432/qalum?sslmode=disable" \
QALUM_TEST_REDIS_URL="redis://:qalumredis@127.0.0.1:26379/1" \
QALUM_TEST_MYSQL_URL="mysql://root:qalumroot@127.0.0.1:23306/qalum" \
go test -count=1 -tags integration ./internal/server/... ./tests/servercontract/...
```

## 設定

一份能跑的最小設定：

```yaml
server:
  listen: "0.0.0.0:18080"
  adminListen: "127.0.0.1:18081"
  dataDir: "/var/lib/qalum"
proxy:
  forwardedHeaders: true
  trustedProxies:
    - "172.21.0.5/32"        # 代理的位址
control:
  host: "control.example.com"
domains:
  - id: default
    host: tunnel.example.com
    default: true
    reservedLabels: [www, api, admin, control]
```

### 設定項目

**server**

| key | 預設 | 說明 |
|---|---|---|
| `server.listen` | `127.0.0.1:8080` | 公開監聽位址 |
| `server.adminListen` | `127.0.0.1:8081` | 管理監聽位址（健康檢查與 metrics） |
| `server.debugListen` | `127.0.0.1:8082` | 除錯監聽位址（pprof，見〈除錯監聽埠〉）；空字串關閉 |
| `server.dataDir` | `.` | 資料庫位置。**容器部署一定要設**，否則會落在行程工作目錄，也就是容器的可寫層，重建容器等於丟掉所有金鑰、session 與稽核記錄 |
| `server.drainTimeout` | `30s` | 收到終止訊號後，進行中的請求還有多久可以完成 |
| `server.nodeID` | 主機名稱 | 這個行程在 console 即時視圖裡的名字；容器裡的預設值是 container id |

**proxy**

| key | 預設 | 說明 |
|---|---|---|
| `proxy.forwardedHeaders` | `false` | 是否採信 `X-Forwarded-*`。開啟時必須同時設定 `trustedProxies` 或 `trustedHopCount`，否則啟動失敗 |
| `proxy.trustedProxies` | — | 受信任的代理位址（CIDR 清單） |
| `proxy.trustedHopCount` | — | 改用「代理鏈有幾層」判斷，與 `trustedProxies` 互斥 |
| `proxy.proxyProtocol` | `false` | 啟用時，這個 listener 上的每一條連線都**必須**帶 PROXY protocol v1 或 v2 header，否則連線會被關閉。header 指名的位址成為傳輸對端，稽核與 session 記錄用它（`TP-011`…`TP-013`）。放在 L4 負載平衡器後面時要開，否則每一筆紀錄的來源都是負載平衡器 |

**control**

| key | 預設 | 說明 |
|---|---|---|
| `control.host` | — | Control Host，客戶端連進來的主機名稱 |
| `control.keepaliveInterval` | `30s` | 控制通道的 ping 間隔 |
| `control.pongTimeout` | `10s` | 多久沒收到 pong 就判定斷線 |
| `control.allowedOrigins` | 空 | 控制通道允許的 `Origin`。瀏覽器不是支援的客戶端，帶著不在清單上的 Origin 的連線會被拒絕 |

**domains**（可以有多筆，`default: true` 的那筆是預設）

| key | 說明 |
|---|---|
| `domains[].id` | 這筆設定的識別名稱 |
| `domains[].host` | Tunnel Domain |
| `domains[].default` | 客戶端沒指定時用哪一個 |
| `domains[].reservedLabels` | 額外不允許配出去的名字 |

Tunnel Domain 不可以和 Control Host 相同，重複的 domain 也不行——兩者都會在啟動時
被擋下來。

`reservedLabels` 是**加在**內建清單之上，不是取代它。內建保留的是 `www`、`api`、
`admin`、`control`、`mail`、`smtp`、`imap`、`ftp`、`ns`、`mx`、`autodiscover`、
`_domainkey`、`_dmarc`——這些名字若被配給通道，會蓋掉這個網域下的郵件、探索與
驗證用途。

**limits**

| key | 預設 | 說明 |
|---|---|---|
| `limits.maxRequestBody` | `32MiB` | 單一請求 body 上限 |
| `limits.maxResponseBody` | `1GiB` | 單一回應 body 上限 |
| `limits.maxHeaderBytes` | `64KiB` | 標頭總大小上限 |
| `limits.responseHeaderTimeout` | `30s` | 整個請求（含 body）送進通道之後，等本機服務回應標頭的時間；上傳本身花的時間不算。應該設得比代理的上游逾時短，否則超時的是代理，錯誤訊息會變得沒有意義 |
| `limits.requestBodyIdleTimeout` | `60s` | 呼叫端多久完全沒有送來 body 就放棄這個請求：本機服務那邊的請求以錯誤結束，通道的並行名額釋放，直連的呼叫端收到 408。算的是兩次收到資料之間的空檔，持續有進度的慢速上傳不受影響。代理把讀取逾時關掉的部署（Traefik `readTimeout: 0`），停住的上傳只有這一道限制。0.7.0 起也管另一個方向：呼叫端這麼久完全沒有讀走回應，就結束那個回應（只有它，通道與其他請求照常） |
| `limits.maxStreamsPerTunnel` | `128` | 單一通道的並行請求數 |
| `limits.maxTunnelsPerIdentity` | `10` | 一個身分同時能持有幾個名字，`0` 表示不限 |

**tunnels**

| key | 預設 | 說明 |
|---|---|---|
| `tunnels.gracePeriod` | `60s` | 客戶端斷線後名字保留給原主人多久；這段期間對外回 503 並附上 `Retry-After` |
| `tunnels.randomFallback` | `false` | 要的名字被佔用時，是否允許 server 配一個隨機名字。預設關閉：要求特定名字的客戶端應該被告知拿不到，而不是默默拿到另一個。關閉時，對帶了 `--random` 的客戶端，拒絕會說明這台 server 不提供替換名稱 |

**audit**

| key | 預設 | 說明 |
|---|---|---|
| `audit.retention` | 365 天 | 稽核記錄保留多久，server 啟動時處理超過這個期限的記錄：有 `audit.archive.dir` 時先封存再移出，沒有時直接刪除（刪了就沒了）。`0` 表示不刪 |
| `audit.archive.dir` | 空 | 封存目錄。到期的記錄寫成 `audit-<第一個 seq>-<最後一個 seq>.jsonl` 與旁邊的 `.manifest.json`，讀回逐筆比對後才從資料庫移出；任何一步失敗都不刪。建議用絕對路徑並放在持久化的 volume 上 |

**console**

| key | 預設 | 說明 |
|---|---|---|
| `console.enabled` | `true` | 是否提供 console 頁面與 API |
| `console.accessTokenTTL` | `5m` | access token 壽命，上限 15 分鐘 |
| `console.sessionTTL` | `720h` | session 的絕對壽命 |
| `console.idleTimeout` | `72h` | 多久沒使用就結束 session |
| `console.pollInterval` | `5s` | console 即時視圖的間隔：變更串流每隔多久比對一次並送 heartbeat，以及沒有串流時畫面多久輪詢一次；最小 1 秒 |

`accessTokenTTL` 不能大於 `sessionTTL`，否則 access token 會活得比發出它的 session
還久，這在啟動時就會被擋下來。

**database**

| key | 預設 | 說明 |
|---|---|---|
| `database.url` | 空 | 紀錄放在哪裡：帳號、金鑰、session、稽核。空的話用 `server.dataDir` 底下的內嵌 SQLite；設成 `postgres://user:password@host:5432/dbname`（或 `postgresql://…`）就改用 PostgreSQL，設成 `mysql://user:password@host:3306/dbname` 就改用 MySQL |

`database.url` 帶密碼，建議用 `QALUM__DATABASE__URL` 提供，不要寫進設定檔。它不會出現在 log
或錯誤訊息裡：只記錄遮蔽過使用者資訊與查詢參數的位址。

- 設了但啟動時連不上，server **拒絕啟動**，不會退回 SQLite。
- PostgreSQL 使用獨立 migrator。部署時以資料庫管理者連線執行 `qalum-server -migrate`，
  建立 framework 的非登入角色、schema 和資料表授權後結束程序。啟動 server 時的 `database.url`
  使用繼承 `pangolin_app` 的低權限登入帳號，僅檢查 migration 版本，不執行 DDL。
  資料庫須事先建立，管理者與 app 的連線須指向同一資料庫。
  Runestone Compose 只需 `qalum-migrate`，由它建立資料庫角色、套用 migration 及建立 app 登入帳號，成功後才啟動 server。
  Runestone Compose 的管理者連線可用 `QALUM_MIGRATION_DATABASE_URL` 覆寫，app 連線則用 `QALUM_DATABASE_URL`。
  直接執行 `qalum-server -migrate` 時，可用 `QALUM_MIGRATION_RUNTIME_URL` 指定同一 PostgreSQL 資料庫的 app 連線，
  由 migrator 建立缺少的登入角色並授予 `pangolin_app`。省略則由 DBA 管理登入角色。這個變數只在 migration 模式讀取。
  直接執行指令時，migrator 與 server 各自在自己的程序中設定 `QALUM__DATABASE__URL`。
  本機範例的 app 密碼由 `QALUM_POSTGRES_APP_PASSWORD` 提供，既有角色不會被重新設定密碼或提升權限。
- panGOlin 根模組、OIDC 與 Redis 子模組固定為 `v0.8.5`，建置與 CI 使用 `GOWORK=off`。
  升級既有資料庫時，先停止舊 server 的登入、角色管理與背景寫入，再執行 migrator，完成後啟動新版 server。
  migrator 以既有 `qalum_role_grant_sources` 紀錄準備框架 `4920005` 的角色來源對帳：
  `manual`／`seed` 保留為人工來源，`claim` 保留為 Qalum 的獨立 `qalum:claim` 來源。
  人工與 claim 來源可同時存在，撤銷其中一個來源不會撤銷另一個來源的授權。
  缺乏來源紀錄的舊指派會阻擋升級，須依框架的
  [角色來源對帳指南](https://github.com/pangolin-framework/pangolin/blob/v0.8.0/docs/guides/oidc-origin-reconciliation.md)
  明確分類後重試。既有 migration 與成功紀錄均不會被改寫。
  若舊庫已套用 Qalum 的 `5000000+` migration，使用框架 `v0.8.5` 的原生亂序補跑功能，在校驗通過後套用尚缺的框架 migration，
  包括新增的 API Key 索引 `4930001`。PostgreSQL／MySQL 沿用框架部署鎖，不再使用 Qalum 的替代補跑實作。
  執行中的 PostgreSQL server 使用原生完整集合檢查，核對必要 migration 與已記錄的 checksum；缺少 `4930001` 或 checksum 不符都會拒絕啟動。
  checksum 查詢權限由管理者 migrator 授予 `pangolin_app`，僅限讀取，不授予修改 migration 帳本或執行 DDL 的權限。
  新 API Key 使用 creator-bound 模式並在每次驗證時檢查建立者目前的權限；歷史金鑰保留框架遷移記錄的原模式，
  同樣受 Qalum 的帳號狀態與 tunnel 權限限制。
- SQLite 與 MySQL 保留啟動時建立 schema 的行為。多台 server 的 migration 使用資料庫鎖排隊
  （PostgreSQL 用 advisory lock，MySQL 用 `GET_LOCK`），只有一台建 schema。
- 已驗證的版本：PostgreSQL 16、MySQL 8.4。MySQL 需要 8.0.13 以上（部分唯一索引用到 functional index）。
- MySQL 的資料庫建議用 `utf8mb4` 與 `utf8mb4_bin`；server 建的欄位都明指 `utf8mb4_bin`，所以帳號、
  hash、名稱的比對與 SQLite、PostgreSQL 一樣區分大小寫，連線也用同一個 collation。
- MySQL 的 DDL 不能回滾：migration 中途失敗（例如斷線）會留下建到一半的 schema。直接重新啟動即可，
  migration 可重複執行，版本號最後才寫入，不需要手動清理。
- MySQL 連線字串可帶 `?tls=true`、`?tls=skip-verify` 等，其餘查詢參數交給驅動。
- 既有的 SQLite 資料**不會**自動搬進 PostgreSQL 或 MySQL：換資料庫等於從空的開始。
- 稽核表的 append-only（AUD-010）由程式與 panGOlin 稽核模組強制；PostgreSQL 與 MySQL 上建議限制應用程式帳號對稽核資料表僅能新增與查詢（保留期滿的 retention 刪除再另行處理）。

**cache**

| key | 預設 | 說明 |
|---|---|---|
| `cache.url` | 空 | 登入狀態放在哪裡：device key 的 challenge、待核准的註冊、密碼節流的計數。空的話放在這個行程的記憶體；設成 `redis://host:6379/0`、`rediss://…` 或 `unix://…` 就放進 Redis（Valkey 相容） |

`cache.url` 通常帶密碼，建議用 `QALUM__CACHE__URL` 提供，不要寫進設定檔。它不會出現在
log 裡：啟動時只記錄遮蔽過密碼的位址。

- 設了但啟動時連不上，server **拒絕啟動**，而不是默默改用記憶體。
- 執行中 Redis 斷線，login、challenge、密碼登入回 503 `unavailable`，Redis 回來就恢復；
  不會被報成「challenge 過期」或「密碼錯誤」。
- 一個 Redis database 只給一個部署用；兩個部署共用一台 Redis 時用不同的 database 編號。
- 放進 Redis 的全是會自行過期的暫存狀態，不需要備份——但**它的存取權限要和資料庫同級**：能寫入
  這個 Redis 的人，可以偽造一筆核准讓任何帳號多出一把金鑰。用專用的實例或 database、設定密碼或
  ACL、只在內部網路開放，跨主機時用 `rediss://`。
- 需要 Redis 6.2 以上（或相容的 Valkey）；較舊的版本啟動時會被拒絕。
- 建議設定 `maxmemory` 並用 `maxmemory-policy noeviction`：記憶體滿了時寫入失敗，登入回 503，
  而不是悄悄淘汰掉密碼節流的計數。待核准的註冊另有 10 萬筆上限。
- 每次呼叫的逾時預設很短（連線 2 秒、讀寫 1 秒、重試 1 次），Redis 不回應時登入很快得到 503。
  需要時可以在 URL 加 `?dial_timeout=…&read_timeout=…` 覆寫。
- 這**不是**水平擴充：通道登錄、名字分配與 SQLite 仍在單一實例上，部署仍然只能跑一個實例。
  它帶來的是重啟後進行中的 login 與密碼節流不會歸零，以及將來多實例的前置條件。
- 不設的話，server 重啟會讓進行中的 `qalum login` 失效（CLI 會說要重新執行），密碼節流也
  從零開始，並忘掉每個帳號「熟悉的來源」。

**identity** 見下方「身分驗證」。

### 三個設定來源

設定有三個來源，**逐 key 合併**，優先序由高到低：

```
命令列    --server.listen=0.0.0.0:18080
環境變數  QALUM__SERVER__LISTEN=0.0.0.0:18080
設定檔    -config 指到的 YAML
內建預設
```

「逐 key」的意思是覆蓋 `control.host` 不會動到 `control.pongTimeout`。整段覆蓋會讓
改一個 key 順手把兄弟 key 清掉，那正是這條規則要防的。

### 環境變數的名稱怎麼推出來

`QALUM__` 開頭，路徑段之間也是**兩個底線**，每段是設定檔的 key 轉大寫、並在
「小寫字母後面接大寫字母」的地方插入一個底線。陣列元素用索引當一段。把
`QALUM__` 切掉，剩下的就是純粹的 key path。

| key path | 環境變數 |
|---|---|
| `server.listen` | `QALUM__SERVER__LISTEN` |
| `server.adminListen` | `QALUM__SERVER__ADMIN_LISTEN` |
| `limits.maxRequestBody` | `QALUM__LIMITS__MAX_REQUEST_BODY` |
| `proxy.trustedProxies` | `QALUM__PROXY__TRUSTED_PROXIES` |
| `domains[0].host` | `QALUM__DOMAINS__0__HOST` |
| `identity.providers[0].clientSecret` | `QALUM__IDENTITY__PROVIDERS__0__CLIENT_SECRET` |

段與段之間用兩個底線，是為了讓單一段裡本來就有的底線（`ADMIN_LISTEN`）不產生歧義。
**前綴也用兩個底線**則是另一個理由：名稱全大寫，沒有任何東西標出前綴在哪裡結束。
前綴只用一個底線的話，`QALUM_SERVER_CONFIG`（它選檔案，不是 key）在形式上就跟一
個 key path 分不出來。

完整清單不必用背的，直接問 binary——它是從 schema 產生的，不會跟實作脫節：

```bash
qalum-server -h
```

### 命令列的名稱

`--<dotted.key.path>=<value>`，`=` 是必要的。用點號區分「設定覆蓋」和「操作旗標」，
兩個命名空間就不會撞在一起：

```bash
qalum-server -config /etc/qalum/config.yaml \
  --server.listen=0.0.0.0:18080 \
  --domains.0.host=tunnel.example.com
```

### 值的寫法

三個來源共用同一套語法，所以把一個值從檔案搬到環境變數不必改寫法：

| 型別 | 寫法 |
|---|---|
| duration | `30s`、`5m`、`1h30m` |
| 大小 | `33554432`、`32MiB`、`64KiB`、`1GiB` |
| 布林 | `true` / `false` |
| 清單 | `a,b,c` — **整份取代**，不是附加 |
| 群組清單（`identity.providers[].allowedGroups`、`adminGroups`） | 一行一個群組 — 群組常是含逗號的目錄 DN（`CN=ops,OU=Groups,DC=corp`），所以不用逗號分隔；同樣整份取代 |

清單是整份取代：如果是附加，你就沒辦法移除設定檔裡已經有的項目了。

群組清單以環境變數給的時候，值裡要放真的換行，例如 compose 在雙引號字串裡寫 `\n`：

```yaml
environment:
  QALUM__IDENTITY__PROVIDERS__0__ADMIN_GROUPS: "CN=admins,OU=Groups,DC=corp\nops"
```

設定檔照常寫 YAML 陣列。

陣列索引超過現有長度會往後補，補出來的元素一樣要通過驗證，所以只填一半的元素會在
啟動時失敗，而不是帶著半成品跑起來。

### 打錯字會讓 server 起不來

不認得的 key 是啟動失敗，不是忽略。忽略打錯的 key 正好會製造這一節要防的狀況：
server 起來了、回報成功，然後做的事跟你要的不一樣。

```
$ QALUM__CONTROL__HSOT=x qalum-server -config config.yaml
qalum-server: config load failed: environment: QALUM__CONTROL__HSOT:
  no such configuration key "control.HSOT"; did you mean "control.host"
  (QALUM__CONTROL__HOST)?
$ echo $?
2
```

只有 `QALUM__` 開頭的變數會被當成 key 覆蓋，所以 `QALUM_SERVER_CONFIG` 和
CLI 自己的 `QALUM_TOKEN`、`QALUM_LANG` 天生就在命名空間之外，不會互相干擾。

反過來，少打一個底線的名字**不會被靜靜忽略**——它在命名空間外，所以不會讓 server
起不來，但會被指出來：

```
WARN QALUM_CONTROL_HOST is not a configuration key and was ignored;
     QALUM__CONTROL__HOST sets control.host
```

### 驗證跑在合併後的結果上

驗證與警告都跑在合併後的設定上，不是只跑設定檔。環境變數完全有能力造出應該被擋下
的狀態：

```bash
# 設定檔沒有 trustedProxies，環境變數把 forwardedHeaders 打開 → 離開狀態碼 2
QALUM__PROXY__FORWARDED_HEADERS=true qalum-server -config config.yaml
```

### 啟動時會記錄誰蓋了哪個 key，但不記錄值

```
level=INFO msg="configuration override" detail="control.host set from environment (QALUM__CONTROL__HOST)"
level=INFO msg="configuration override" detail="identity.providers.0.clientSecret set from command line (--identity.providers.0.clientSecret=...)"
```

值一律不寫進 log——會想從設定檔搬出來的 key，通常正是 secret。

> 環境變數在多數系統上會出現在 process listing 裡。這條路適合用過即丟的基礎設施，
> 不適合多人共用的主機。要更嚴格就用掛載的檔案（docker secret、Kubernetes secret
> volume）。

### 不是設定 key 的環境變數

| 變數 | 作用 |
|---|---|
| `QALUM_SERVER_CONFIG` | 選**哪一個檔案**當底稿，不是覆蓋任何值。優先序：`-config` > 這個 > 內建預設。被指名的路徑必須存在，不會偷偷退回預設 |
| `GOMEMLIMIT` | Go 的軟性記憶體上限，例如 `256MiB` |
| `GOMAXPROCS` | 平行度。不設會看到主機全部 CPU，`--cpus` 的限制不會被看到 |
| `SSL_CERT_FILE` / `SSL_CERT_DIR` | 對外 TLS 的 CA。OIDC issuer 用私有 CA 簽發時要設 |

`TZ` 無效：映像沒裝 tzdata，log 時間一律 UTC。

### 離開狀態碼

| 碼 | 意義 |
|---|---|
| 2 | 設定問題：命令列有誤、覆蓋了不存在的 key、指名的檔案不存在、無法解析、或驗證不通過。什麼都還沒啟動 |
| 1 | 執行期問題：設定已接受，但 listener 或資料庫失敗 |

### map 型別的 key 只能寫在檔案裡

`identity.allowedClaims`、`identity.providers[].labels`，以及 `integrations` 這個
namespace 都是 map，key 是使用者自訂的任意文字，環境變數的大小寫轉換對它不可逆
（而且環境變數名稱的大小寫並非在所有平台上都保留）。這類路徑的覆蓋會被拒絕，而不是
用猜的。

## 建立第一個管理員

全新部署裡沒有任何帳號。第一個管理員來自部署設定：

```yaml
seed:
  username: admin
  password: "…"          # 首次登入後請自行更換
  name: Administrator    # 選填，預設用 username
```

或用環境變數，這是容器部署的常用形式（`CFG-006`：三個設定來源共用同一個鍵命名空間）：

```bash
QALUM__SEED__USERNAME=admin
QALUM__SEED__PASSWORD=…
```

**只在沒有任何啟用中的管理員時套用。** 這一條同時涵蓋首次啟動與「管理員把自己鎖死」兩種
情況，而且**不會覆蓋你自己改過的密碼**——那種情況下存在啟用中的管理員，條件不成立。

沒有設 `seed` 也沒有管理員時，server 仍然正常啟動，並在日誌裡指出應該設哪些鍵。**沒有內建
預設密碼。**

### 忘記密碼

```yaml
seed:
  username: admin
  password: "…"
  resetAdmin: true       # 這一次啟動強制套用
```

`resetAdmin` 會寫入稽核——它在沒有人登入的情況下改動了一組帳號密碼，「誰進來的、怎麼進來的」
應該留下紀錄。套用之後把這行拿掉。

接著就能登入了：

```bash
qalum config server add work --host https://control.example.com
qalum login work
```

`qalum login` 會在那台機器上產生一把 device key、印出核准用的 URL，你以管理員身分在
console 上核准它。密碼登入的是 console，密碼開不了通道。

## 身分驗證

### 本機帳號

`identity.localAccounts` 預設開啟，所以在還沒接身分供應商之前，部署就是可用的。
帳號由 console 的管理員建立，或由上面的 `seed` 區塊建立第一個。

每個本機帳號都能在 console 的「帳號」頁改自己的顯示名稱與密碼（改密碼要附上目前的密碼，其他地方的
console 登入會被登出）。忘記密碼的帳號，由持有 `users:write` 的管理員在「使用者」頁的詳細資料裡按「編輯」
設定新密碼，或用 `qalum admin user set-password <id>`、`PUT /v1/console/admin/users/{id}/password`。
透過身分提供者登入的帳號沒有密碼。

設定密碼時一律要 8～256 個字元；登入不檢查，既有的短密碼仍可登入。`seed` 的密碼不受這條規則擋下，
但短於 8 個字元時啟動會記一行 WARN，登入後請立刻更改。

```yaml
identity:
  localAccounts: true
```

### OIDC

```yaml
identity:
  registration: approval            # auto | approval | disabled，預設 approval
  allowedClaims:                    # 每次認證都會重新檢查
    domain: "example.com"
  adminClaim: ["role", "admin"]     # 符合時自動取得 admin role
  providers:
    - id: keycloak
      issuer: https://idp.example.com
      clientID: qalum
      clientSecret: "secret"        # 或用 QALUM__IDENTITY__PROVIDERS__0__CLIENT_SECRET
      registration: auto            # 選填：只對這個供應商覆寫上面的 registration
      labels:
        display: "Corporate SSO"
```

端點是從 `<issuer>/.well-known/openid-configuration` 自動探索的，不需要手動設定。
`labels.display` 是驗證頁面上顯示的名稱。

#### adminClaim 與 admin 角色

`adminClaim` 符合時，登入會指派 admin 角色；這份指派**跟著 claim 走**，之後某次登入不再符合，
下次登入就移除。

- 只有 claim 指派的角色會被 claim 移除。管理員在 console 手動指派的、seed 指派的 admin
  不受 OIDC 登入影響。若某人先由 claim 指派、之後管理員又手動指派同一角色，該角色改歸手動，
  不再跟著 claim。
- 沒有設定 `adminClaim` 時，OIDC 登入完全不動角色。
- 因此設定過 `adminClaim` 之後又拿掉，先前由 claim 指派的 admin 不會被自動移除（沒有設定就
  不動角色）；要拿掉請手動移除。
- claim 造成的指派與移除都會寫稽核（`role_granted`／`role_revoked`，detail 為
  `source: claim`，不記 claim 的值），而且只在角色實際改變時才寫。

`allowedClaims` 每次認證都會重算，不是只在建立帳號時檢查一次——所以在 IdP 那邊把人
移出群組，下一次登入就會被擋下來。`adminClaim` 只有兩個元素（key 與 value），設成
其他長度會讓 server 啟動失敗。

`registration` 決定 OIDC 登入找不到對應使用者時會發生什麼：

| 值 | 行為 |
|---|---|
| `auto` | 直接建立帳號並讓他進來 |
| `approval` | 建立一筆待核准的帳號，等管理員在 console 上核准（預設） |
| `disabled` | 不建立新帳號，訊息指向管理員 |

三種模式都**只管建立新帳號**。找不到對應使用者時，登入頁一律提供第二條路：**綁定到既有
帳號**——輸入那個帳號的密碼證明是本人，之後這個身分就能用來登入。它不產生新使用者，所以
在 `disabled` 底下也可行。

`autoProvision: true` 仍然被讀成 `registration: auto`，既有設定檔不必改。

#### 每個供應商各自的 `registration`

`identity.registration`（或 `QALUM__IDENTITY__REGISTRATION`）是**預設值**；每個供應商可以用
自己的 `registration` 覆寫它，值同樣是 `auto`／`approval`／`disabled`。這就是「信任這個供應商、
它放行的人直接進來」的開關：

```yaml
identity:
  registration: approval            # 預設：新帳號等管理員核准
  providers:
    - id: corp
      issuer: https://sso.corp.example
      clientID: qalum
      registration: auto            # 公司自己的 IdP：直接放行
    - id: google
      issuer: https://accounts.google.com
      clientID: ...                 # 沒寫 registration：沿用上面的 approval
```

- 空白或沒寫＝沿用 `identity.registration`；所以不設任何供應商層級的值時，行為與以前完全相同。
- 環境變數用供應商在清單裡的位置：`QALUM__IDENTITY__PROVIDERS__0__REGISTRATION=auto`。
- 在 console 的「登入供應商」頁新增或編輯供應商時，表單有「新帳號的處理」下拉，預設
  「沿用伺服器預設」；列表的狀態欄會標出每個供應商目前生效的值。來自設定檔／環境變數的供應商在那裡
  只能檢視，要改請改設定檔。
- 設錯值（不是三種之一）：設定檔裡會讓 server 啟動失敗，console 裡存檔時回 400。不會悄悄退回預設——
  預設可能比你想要的更寬鬆。
- 判斷依據是**這次登入所經過的供應商**，而且在按下「建立帳號」的當下重新讀取，不是登入回來時的
  值：管理員在這期間把供應商關起來，會被遵守。若那個供應商已經被刪除或停用，一律當成 `disabled`。
- 稽核：`oidc_provider_created`／`oidc_provider_updated` 的 detail 帶 `registration`，`auto`
  是對供應商的信任聲明，改動要查得到是誰改的。
- 這只管**新帳號**。已綁定的身分、綁定到既有帳號、`allowedClaims`／`allowedGroups` 都不受影響，
  後兩者每次登入照樣檢查。

升級前請先備份資料庫；**升級後不能直接換回舊版 binary**，要回滾請還原升級前的資料庫備份。

OIDC 的 redirect URL 由 server 從 `control.host` 組出來（`https://<control.host>/v1/console/auth/oidc/callback`），
不必設定；舊設定檔裡的 `redirectURL` 會被忽略，啟動時印一行警告提醒刪掉。只有瀏覽器會走到這裡；
CLI 產生的 device key 由人在 console 上核准。

Qalum `v0.9.2` 採用 panGOlin `v0.8.5`，issuer 必須與 IdP discovery／ID Token 的值精確一致，包含尾端 `/`。
設定檔及主控台新增的 provider 皆保留尾端斜線；既有設定與身分綁定不會自動改寫。
更改 issuer（包括新增或移除尾端斜線）仍須建立另一個 provider，不會把兩個 issuer 合併為同一身分。
升級前請核對 IdP 公布的實際 issuer；先前已正確匹配的無尾端斜線設定可繼續沿用。
subject 大小寫有別，不裁切前後空白；空值、超過 255 bytes、無效 UTF-8、前後空白或控制字元會被拒絕，
中間空格與可列印 Unicode 則保留。請使用 API 列出的原始 identity ID 解綁，不要自行正規化 subject。

#### 供應商的兩個來源

provider 可以從兩個地方來，console 的「登入供應商」頁（需要 `settings:write`）會列出全部，
每一筆標明來源與是否使用中：

| 來源 | 在哪裡改 | 在 console 上 |
|---|---|---|
| 設定檔／環境變數（`identity.providers`、`QALUM__IDENTITY__PROVIDERS__…`） | 只能改設定檔或環境變數，然後重啟 | 唯讀，沒有編輯與刪除 |
| 主控台 | console 頁面，存在資料庫 | 可新增、編輯、停用、刪除，**不必重啟**立即生效 |

- 兩邊的 provider 同時有效，登入頁一起列出。**ID 相同時設定檔優先**：console 不能建立與設定檔
  同 ID 的 provider；若是先建了、之後設定檔才加同 ID，console 那一筆標為未使用，登入走設定檔的。
- 在 console 建立後，`id` 與 `issuer` 不能再改。已綁定的外部身分以 `(issuer, subject)` 為鍵，
  換 issuer 等於另一個 provider；要換就刪掉重建（用相同 issuer 重建，既有綁定會接回來）。
- client secret 以加密形式存入資料庫，API 與稽核紀錄都不會回傳
  或記錄它，只告知「有沒有設定」。由於金鑰環同樣保存在資料庫內，這是
  避免 secret 在備份或一般查詢中明文外露，**不能防住拿到整個資料庫檔案的人**。要求更高的部署，
  請在設定檔定義 provider，secret 從環境變數注入。
- 為免把自己鎖在門外：密碼登入（`identity.localAccounts`）關閉、而且沒有其他使用中的
  provider 時，console 拒絕刪除或停用最後一個 provider（回 `409`）。
- `allowedClaims`、`adminClaim` 是整個部署共用的政策，仍然只在設定檔設定，對兩個來源的
  provider 一體適用。`registration` 在設定檔是部署預設，每個 provider（兩個來源都可以）能用自己的
  值覆寫它，見上面「每個供應商各自的 `registration`」。
- 建立、修改、刪除都會寫進稽核紀錄（`oidc_provider_created`／`_updated`／`_deleted`）。

#### 每個 provider 的選填設定

console 表單的「範圍與群組」「憑證與連線」兩段預設收合；設定檔 provider 的 `scopes`、
`groupsClaim`、`allowedGroups`、`adminGroups` 同樣有效（憑證設定目前只在 console 提供）。

| 設定 | 說明 |
|---|---|
| 範圍（`scopes`） | 照使用者填的原樣送出，不同 IdP 的 scope 名稱不同。缺少 `openid` 會自動補上；留空表示 `openid profile email`。 |
| 群組聲明名稱（`groupsClaim`） | ID token 中列出群組的 claim，留空表示 `groups`。可用 `realm_access.roles` 這樣的點號路徑讀巢狀 claim；claim 可以是字串陣列或單一字串。 |
| 允許登入的群組（`allowedGroups`） | 設了之後，不在這些群組的人登入會被拒絕；留空表示不限制。每次登入都重算。 |
| 新帳號的處理（`registration`） | `auto`／`approval`／`disabled`，空白＝沿用部署預設 `identity.registration`。表單上是醒目的下拉，不收在折疊段裡，因為 `auto` 是對這個 provider 的信任聲明。列表的狀態欄標出生效的值。 |
| 管理員群組（`adminGroups`） | 成員取得 admin 角色，離開群組後下次登入移除。沿用 `adminClaim` 的規則：只移除由群組／claim 指派的角色，手動或 seed 指派的不動。這是 provider 自己的規則，不需要部署層級的 `adminClaim`。 |
| CA 憑證 | PEM。IdP 由私有 CA 簽發時貼在這裡，只對這個 provider 生效，取代系統根憑證。 |
| 略過憑證驗證 | **只給本機測試用的 IdP。** 打開後能攔截連線的人就能冒充 IdP、以任何人登入。預設關閉，只作用在這一個 provider，列表上會標示「未驗證憑證」，稽核紀錄記下 `insecure_skip_verify`。 |

群組並不是 qalum 內部的實體（沒有群組或組織資料表）：它們只是登入時從 token 讀到、用來決定
「能不能登入」與「要不要 admin 角色」的值，不會被存起來。IdP 端沒有送出 groups claim 時，
成員身分視為空——設了 `allowedGroups` 會擋下所有人，設了 `adminGroups` 會移除先前由群組指派的
admin，請確認範圍有要求到該 claim。

## Web console

Console 頁面在 Control Host 的 `/console/`，API 在 `/v1/console/`。Control Host 的 `/`
在 console 啟用時，對 GET／HEAD 回 `302` 導向 `/console/`（不帶 query；其他方法與 console
關閉時仍是 `404`）。Tunnel Host 的 `/` 屬於使用者的服務，不受影響。授權看的是**權限**：
使用者持有 role，role 帶著 permission，程式碼檢查 permission。管理操作就是帶著對應權限的
普通 API 呼叫，沒有另一條認證路徑。

它**不在**管理監聽埠上：一般使用者本來就得從外網進得來，而管理監聽埠的分離是為了
把健康檢查與 metrics 跟公開流量分開，不是一種授權機制。

Console 的頁面與 API 只在 Control Host 上提供。同一組路徑打到 Tunnel Domain 不會進到
console——那只是一個普通的通道請求，會被原樣轉發給該通道背後的本機服務。

### 誰能做什麼

`/v1/console/me/*` 的對象一律來自 session 本身，沒有任何參數可以指定別人。
`/v1/console/admin/*` 各自要求對應的 permission，而且是**每個請求**重新解析——把某人的
role 移除，下一個請求就生效，不必撤銷他的 session。

permission 授予給 role 或直接授予帳號（`permission_grant` 表，授予來源 `role`、`user`）；一個人能做什麼，是他
持有的所有 role 的授予與直接授予他的權限合起來。權限的定義唯讀；授予可以在主控台「存取管理」修改：角色的授予需要
`roles.permissions:write`，帳號的授予需要 `users.permissions:write`，而且只能授予自己持有的權限（`AUTH-075`）。
內建 role 的預設授予在每次 schema 升級時補上缺少的，不會收回你改掉的。

### 設定

server 的設定集中在主控台「管理 / 設定」（`docs/design/DESIGN.qalum-settings.md`）。每個值取自最具體的來源：
帳號自己的值、全伺服器的值（存在資料庫）、部署設定（設定檔、環境變數、命令列），最後是內建預設。下列設定可在主控台
改、不必重新啟動：`console.pollInterval`、`accessTokenTTL`、`sessionTTL`、`idleTimeout`、`identity.registration`、
`limits` 的請求／回應本文、逾時、每通道串流與每帳號通道上限、`tunnels.gracePeriod`、`randomFallback`、`audit.retention`，
以及新增通道網域（`domains`）與 OIDC 提供者。其他鍵只能在部署端改，主控台只顯示它們目前的值與來源；多台 server 時，
別台的變更最晚 10 秒內生效。

出貨兩個 role：

| | admin | user |
|---|:--:|:--:|
| 自己的 device key／API key／通道 | ✓ | ✓ |
| 綁定自己的外部身分 | ✓ | ✓ |
| 任何人的 device key／API key／通道 | ✓ | |
| 建立、檢視、修改、停用、刪除使用者 | ✓ | |
| 核准待審註冊、指派 role | ✓ | |
| 讀取與匯出稽核 | ✓ | |
| 修改系統設定 | ✓ | |

命名採 `資源:動作`（`tunnels:read`、`users:delete`），以 `.any` 後綴區分「別人的」：
`tunnels:read` 是自己的，`tunnels:read.any` 是任何人的。`qalum admin role list` 會列出
每個 role 實際帶的權限。

**管理員調閱他人的連線或 session 明細，這個動作本身會寫入稽核**，記錄操作者、對象與時間。
看別人的來源位址、裝置、用量是一個權力，行使它應該留下紀錄。同一個人在短時間內重複查看
同一個對象只記一次，否則一個開著的明細畫面每幾秒就會寫一列。

查詢：

| 路徑 | 方法 | 說明 |
|---|---|---|
| `/v1/console/auth/methods` | GET | 這個部署提供哪些登入方式 |
| `/v1/console/auth/login` | POST | 本機帳號密碼登入 |
| `/v1/console/auth/oidc/start` | GET | 開始 IdP 登入 |
| `/v1/console/auth/oidc/callback` | GET | IdP 的落點 |
| `/v1/console/auth/refresh` | POST | 換發 access token |
| `/v1/console/auth/logout` | POST | 撤銷 session |
| `/v1/console/me` | GET | 自己的帳號、role、permission、session 到期時間 |
| `/v1/console/me/connections` | GET | 自己目前活著的通道 |
| `/v1/console/me/devicekeys` | GET | 自己的 device key |
| `/v1/console/me/apikeys` | GET | 自己的 API key |
| `/v1/console/me/identities` | GET | 綁在自己帳號上的外部身分；每筆的 `provider` 是 issuer 相同的 OIDC provider 的顯示名稱（provider 已刪除時不出現），使用者列表與待核准列表裡的外部身分也一樣 |
| `/v1/console/device/pending/{handle}` | GET | 登入 URL 指名的那一筆待核准 device key；不提供列表（`AUTH-024`） |
| `/v1/console/admin/users` | GET | 使用者列表；`status`、`role` 篩選，`q` 搜尋顯示名稱或帳號 |
| `/v1/console/admin/users/{id}` | GET | 單一使用者，含 device key 數（`devices`）、API key 數（`api_keys`）與各自已撤銷的數量 |
| `/v1/console/admin/users/pending` | GET | 等待核准的註冊 |
| `/v1/console/admin/users/{id}/devicekeys` | GET | 任一使用者的 device key（每把帶 `connected`：是否正持有通道） |
| `/v1/console/admin/users/{id}/apikeys` | GET | 任一使用者的 API key |
| `/v1/console/admin/roles` | GET | 每個 role 帶的權限與持有人數（`user_count`） |
| `/v1/console/admin/permissions` | GET | 權限定義：每項的功能分類（`group`）與資源範圍（`scope`） |
| `/v1/console/admin/oidc/providers` | GET | 全部 OIDC provider（含來源、是否使用中、各自的 `registration`）、部署預設 `default_registration` 與要登記的 redirect URL；需 `settings:write` |
| `/v1/console/admin/connections` | GET | 這個節點上所有活著的通道 |
| `/v1/console/admin/sessions` | GET | session 歷史 |
| `/v1/console/admin/audit/events` | GET | 稽核頁讀的稽核紀錄：新到舊、分頁，`since`／`until`／`principal`／`type` 篩選（`type` 可重複，符合其一即可），附提到的帳號名稱；需 `audit:read` |
| `/v1/console/admin/audit/export` | GET | 稽核匯出（JSON Lines），舊到新、同樣的篩選；一頁最多 10000 行，還有下一頁時回應標頭 `X-Qalum-Next-Cursor` 帶游標；需 `audit:export` |
| `/v1/console/admin/audit/verify` | GET | 重算雜湊鏈；斷掉時回 200 與 `intact: false`、`first_broken_id`；有封存目錄時一併檢查封存檔（`archives`） |

變更：

| 路徑 | 方法 | 說明 |
|---|---|---|
| `/v1/console/me/devicekeys/{key_id}` | DELETE | 撤銷自己的 device key；別人的 key 在這裡一律 404 |
| `/v1/console/me/apikeys` | POST | 建立 API key；祕密只回這一次 |
| `/v1/console/me/apikeys/{key_id}` | DELETE | 撤銷自己的 API key；別人的 key 在這裡一律 404 |
| `/v1/console/me/identities/{id}` | DELETE | 解除綁定一個外部身分 |
| `/v1/console/me/connections/{session_id}/close` | POST | 關閉自己的某一條通道 |
| `/v1/console/device/pending/{handle}/approve` · `/reject` | POST | 核准或拒絕一把待審的 device key；核准需 `devicekeys:create` |
| `/v1/console/device/manual` | POST | 直接貼上公鑰註冊；需 `devicekeys:create` |
| `/v1/console/admin/oidc/providers` | POST | 建立主控台來源的 provider；ID 與設定檔衝突回 409 |
| `/v1/console/admin/oidc/providers/{id}` | PUT · DELETE | 修改或刪除；設定檔來源的回 409。PUT 的 `client_secret` 留空表示沿用 |
| `/v1/console/admin/users` | POST | 建立本機帳號；已存在回 409 |
| `/v1/console/admin/users/{id}` | PATCH | 只能改顯示名稱 |
| `/v1/console/admin/users/{id}` | DELETE | 刪除；該使用者的通道一併消失 |
| `/v1/console/admin/users/{id}/approve` · `/reject` | POST | 核准或拒絕待審的註冊 |
| `/v1/console/admin/users/{id}/roles` | POST | 指派 role |
| `/v1/console/admin/users/{id}/roles/{role}` | DELETE | 移除 role |
| `/v1/console/admin/users/{id}/suspend` · `/resume` | POST | 停權／恢復；待核准的帳號兩者都回 409，請用 `approve`／`reject` |
| `/v1/console/admin/users/{id}/devicekeys/{key_id}` | DELETE | 撤銷該使用者的 device key；需 `devicekeys:revoke.any`；不屬於這位使用者的 key 回 404 |
| `/v1/console/admin/users/{id}/apikeys/{key_id}` | DELETE | 撤銷該使用者的 API key；需 `apikeys:revoke.any`；不屬於這位使用者的 key 回 404 |
| `/v1/console/admin/connections/{session_id}/close` | POST | 關閉任一條通道 |
| `/v1/console/admin/audit/archive` | POST | `{"before": "<RFC3339>", "dry_run": false}`：把 `before` 之前的稽核記錄封存到 `audit.archive.dir` 再移出；`before` 省略時用保留期限的截止點，不能在未來；`dry_run` 只回報會封存哪些 seq；沒有封存目錄回 409；需 `audit:export` |

Remote（0.7.0 起）的端點——配對、我的裝置、開關連線、管理員的系統預設與帳號設定——列在
[`DESIGN.qalum-remote.md`](../design/DESIGN.qalum-remote.md) 的 RM-060 與附錄 A。裝置的待命連線是 Control Host 上的
`POST /v1/remote/challenge` 與 WebSocket `GET /v1/remote/connect`；反向代理要讓後者升級成 WebSocket（見上面的 nginx 範例）。

四個撤銷 device key／API key 的 `DELETE` 都可以帶 `{"reason": "…"}`，說明為什麼撤銷。原因記在那把金鑰的
`revoke_reason` 與稽核紀錄裡；最多 200 字元、不能有控制字元，否則回 400 且不撤銷。沒有 body 時記
`revoked from the console`。原因放在 body 而不是 query string，因為 query string 會進存取紀錄。

列表端點一律分頁：`limit` 預設 50、上限 200，`cursor` 走的是 keyset 而不是 offset
——管理員一邊停權一邊翻頁時，offset 會讓某一列被跳過，而被跳過的那列正好是正在被
處理的那個人。回應帶 `next_cursor`，最後一頁是空字串；把它當成下一次的 `cursor` 讀下去。
不是這個端點的參數、不是這台 server 發的 `cursor` 都回 400。`/me/connections`、`/admin/connections`、
`/admin/users/pending` 另帶 `total`：整份清單的筆數。`qalum admin` 的查詢命令會自己讀完每一頁。

### 幾個會被擋下來的操作

- **改帳號的 issuer 或 subject 一律 400。** 那兩個欄位是身分鍵，改掉等於把這個人名下
  所有資源與歷史稽核記錄悄悄轉移給另一個人。
- **不能移除最後一個還能指派 role 的人**（停權、刪除、移除 role 都擋）。問的不是「他是不是
  管理員」，而是「拿掉之後還有沒有人進得來」——所以一個帶著 `roles:assign` 的自訂 role 一樣
  算數。否則部署會把自己鎖在外面，唯一的回路是 `seed.resetAdmin` 加一次重啟。
- **停權會在回應之前先關掉該帳號所有活著的通道。** 停權但通道還在跑不算停權。停權
  **不會**撤銷金鑰——`resume` 之後原本的金鑰照樣能用，這是「停權」與「終止」的差別。
- **刪除保留稽核記錄。** 帳號那一列會消失，session 與稽核記錄保留識別碼與當時的顯示
  名稱；金鑰是撤銷而不是刪除，因為 session 記錄指名了開它的那把金鑰。刪除**不會**因為對象
  還有活躍通道而拒絕：通道跟著使用者一起消失，整筆在一個交易內完成。

### 關閉通道

- 關的是**一條通道**，不是一把金鑰。一把金鑰可以同時持有多條通道，按金鑰關會把不相干
  的一起關掉。
- 客戶端會把它當成終局狀態，不會重連——否則背景重試幾秒內就把人關掉的通道接回來了。
- 名字立刻釋放，不進入 grace period。grace period 是為非預期斷線存在的；主動關閉之後
  那個名字馬上可以再配出去，公開網址直接 404 而不是 503。

每一個變更操作都會寫稽核記錄，記的是「誰對誰做了什麼」——事件掛在被影響的帳號上，
細節裡帶著操作者。

### Token 模型

- **access token 是短命的 JWT**（預設 5 分鐘，上限 15 分鐘），但授權不看 token。每個
  請求都會回資料庫讀帳號的狀態與 role 指派，所以停權與移除 role 下一個請求就生效，不必等
  token 過期。
- **refresh token 是不透明字串，資料庫只存雜湊**，每次使用就輪替；被輪替掉的舊值再出現
  會撤銷整條 session 並寫稽核記錄。它放在 `HttpOnly; Secure; SameSite=Strict` 且 path
  限定在 refresh 端點的 cookie 裡；access token 只回在 response body，前端只放記憶體。

簽章金鑰存在資料庫裡，所以重啟 server 不會把所有人登出，也不會讓進行中的登入流程
失效。

### Console 的 IdP 登入

設好 `identity.providers` 之後，登入頁會自己去問 `/v1/console/auth/methods`，把每個
provider 畫成一個按鈕；沒設 IdP 就只有密碼表單。Provider 這一邊的 redirect URL 要
另外加一筆：

```
https://<control.host>/v1/console/auth/oidc/callback
```

走的是 authorization code flow 加 PKCE。

認證成功**不等於**有帳號。IdP 證明的是「這是哪一組 `(issuer, subject)`」，而這個身分在這個
部署上是誰，只有 qalum 自己答得出來。找不到對應使用者時，瀏覽器會落在一個頁面上，提供
兩條路：**建立新帳號**（由 `identity.registration` 決定是否開放）或**綁定到既有帳號**（輸入
那個帳號的密碼）。

`allowedClaims` 每次認證都重算，`adminClaim` 也是——符合就持有 `admin` role，不符合就移除，
所以在 IdP 那邊被移出群組的人，下一次登入就失去管理權限，不必等人發現。

登入完成後會回到發起登入的那一頁——最重要的是核准頁，它的 handle 就在網址裡；首次登入先
經過建立或綁定帳號時也一樣。回跳位址存在已簽章的交易 cookie 裡，不會送給 IdP，而且只接受
console 自己的路徑，其他一律回到 `/console/`。

失敗時導回同一頁，原因放在 fragment（`#login_error=...`）裡，所以不會落進 server 或反向
代理的 access log。

**Console 登入不會發通道金鑰。** Console session 與通道金鑰是兩回事：走 IdP 登入
console 之後 device key 清單仍然是空的，要開通道還是得跑 `qalum login`。反過來也一樣，
撤掉所有 device key 不會踢掉 console session。

一個例外，方向相反：`qalum admin` 用的是機器已經有的 device key，簽署請求打管理 API。
它拿到的是同一組 permission，只是沒有 session——`gh`、`kubectl`、`docker` 都是客戶端手上有
什麼就用什麼，管理與非管理操作差在授權而不在金鑰種類。

## 健康檢查與 metrics

都在管理監聽埠上，不要經過反向代理對外開放。

| 路徑 | 說明 |
|---|---|
| `/healthz` | liveness |
| `/readyz` | readiness |
| `/metrics` | Prometheus 格式 |

目前提供的指標：

| 指標 | 型別 | 說明 |
|---|---|---|
| `qalum_requests_total{category}` | counter | 公開請求數，依狀態碼分類 |
| `qalum_request_duration_microseconds_sum{category}` | counter | 請求耗時總和 |
| `qalum_active_tunnels` | gauge | 目前活躍的通道數 |
| `qalum_active_channels` | gauge | 目前活躍的控制通道數 |
| `qalum_channel_events_total{event}` | counter | 控制通道生命週期事件 |

## 除錯監聽埠（pprof）

Go 的 runtime profile 在獨立的除錯監聽埠上（`server.debugListen`，`OBS-008`），預設開啟、只綁
`127.0.0.1:8082`：出問題的當下就能抓，不必改設定或重啟。和管理監聽埠一樣，不要經過反向代理對外開放；
CPU profile 與 trace 會吃 CPU，任何能連到這個埠的人都能觸發。

| 路徑 | 說明 |
|---|---|
| `/debug/pprof/` | 索引 |
| `/debug/pprof/goroutine?debug=2` | 每個 goroutine 的 stack，卡住時先抓這個 |
| `/debug/pprof/heap`、`allocs` | 記憶體 |
| `/debug/pprof/profile?seconds=30` | CPU profile |
| `/debug/pprof/trace?seconds=5` | 執行 trace |
| `/debug/pprof/block`、`mutex`、`threadcreate`、`symbol` | 其他 profile |

`/debug/pprof/cmdline` 回 `404`：命令列上可能有密碼（索引頁仍會列出它，那是 Go 寫死的清單）。

- 容器裡的 `127.0.0.1` 是容器自己，在容器內抓：
  `docker exec <容器> wget -qO- 'http://127.0.0.1:8082/debug/pprof/goroutine?debug=2'`。
- 位址被占用時 server 照常啟動，log 記一筆 `debug listener not started` 的警告；改成空閒的位址，或設成空字串
  （`server.debugListen: ""`）關閉。
- 同一台機器跑多個 server 時，只有第一個拿得到預設位址，其他的要各自指定。

## 資料與備份

要留下來的狀態都在資料庫裡：帳號、金鑰、session、稽核記錄。放在哪裡由 `database.url` 決定：

- **沒設（預設）**：`server.dataDir` 底下的一個 SQLite 資料庫。它走 WAL 模式，所以備份時記得一併處理
  `-wal` 與 `-shm` 檔，或用 `sqlite3 .backup`。
- **設了 `postgres://…` 或 `mysql://…`**：資料在那台資料庫伺服器上，`server.dataDir` 底下沒有資料庫檔。
  備份用該資料庫自己的工具（`pg_dump`、`mysqldump` 或快照），qalum 不處理。

只活幾分鐘的登入狀態不在資料庫裡，見上方的 `cache.url`。

> **`v0.8.0` → `v0.9.0` 重大變更**：`v0.9.0` 起 `qalum-server` 改採 panGOlin Framework 模組化架構與新版資料庫結構，**無法直接掛載 `v0.8.0` 舊資料庫原地升級**。從 `v0.8.0` 升級時，請先備份舊資料庫，再以全新資料庫或 Volume 啟動 `v0.9.0` 並透過 `seed` 重新建立初始管理員（既有 CLI／Desktop 可繼續相容，只需重新執行 `qalum login`）。

升級前先備份：schema 只往前走，舊版 binary 無法直接沿用新版 schema 的資料庫，回滾 binary 時要
一起還原備份。舊版也不認得新版才有的設定 key，會以狀態碼 2 結束。

`audit.retention` 決定稽核記錄保留多久，預設 365 天，到期後在 server 啟動時移出資料庫；要永久保留要明確設成 `0`。
設定 `audit.archive.dir` 後，到期的記錄會先封存成 JSON Lines 再移出，封存目錄要和資料庫一起備份。
封存失敗時 server 記錄 ERROR、不刪任何東西並照常啟動，下次啟動再試。`qalum admin audit verify`
會連同封存檔一起檢查：每個檔案與 manifest 的 SHA-256、檔內的雜湊鏈、檔案之間與資料庫的銜接。
也可以隨時封存：`qalum admin audit archive --dry-run` 先看會封存哪些記錄，再不加 `--dry-run` 執行。

## 從原始碼建置

```bash
go build ./cmd/qalum-server
```

Console 前端（Vue 3 + Vite）的建置產物是直接編進 binary 的，沒有 runtime 靜態目錄，
頁面也不會去外部 CDN 抓任何東西：

```bash
cd web/console
npm ci
npm run build            # 產物寫進 internal/server/transport/console/assets/dist
cd ../.. && go build ./cmd/qalum-server
```

**沒有 Node 也建得起來**：乾淨 clone 上 `go build ./...` 與 `go test ./...` 照樣過。
代價是這樣產出的 binary 在 `/console/` 服務的是一頁「前端沒有被編進來」的說明頁，
而不是 console，所以：

- server 啟動時會用 WARN 說出來；
- release 檢查會擋：`QALUM_RELEASE=1 go test ./internal/server/transport/console/assets/` 在沒有真正
  建置產物時會失敗。`deployments/docker/Dockerfile` 的 builder 階段就跑這一行，所以
  映像不可能帶著空 console 出去。

Docker build 會自己處理：多一個 Node 階段先建前端，只把產物帶進 Go 階段，最終映像裡
沒有任何 JavaScript 工具鏈。

**版本**：`qalum-server -version` 印出版本後結束，不讀設定檔；啟動 log 的第一行
`qalum-server starting` 也帶著 `version=`。發版的執行檔與映像是 `v<版本>`，自己建置的
是原始碼裡寫的下一版加 `-dev`（例如 `v0.2.0-dev`）。要蓋上版本：

```bash
go build -ldflags "-X main.version=v0.2.0" ./cmd/qalum-server
docker build -f deployments/docker/Dockerfile --build-arg VERSION=0.2.0 .
```

`VERSION` 不加 `v`。發版流程見 [`docs/RELEASING.md`](../RELEASING.md)。

**CLI 與 server 可以分開升級（0.7.0 起）。** 通道協定有版本：0.4.0 以前是第 1 版，0.5.0 起是第 2 版。0.7.0 起兩端在
交握時協商：CLI 說出自己支援的範圍，server 選雙方都支援的最高版本（CD-123）；每個 release 都支援前一個 minor 版支援的
版本，所以哪一端先升級都可以。0.7.0 支援第 2、3 版：兩端都是 0.7.0 時用第 3 版，body 以 binary 訊息傳送（CD-124）；
0.5.0、0.6.0 的 CLI 與 0.7.0 的 server 照第 2 版溝通。每條通道用哪一版記在 `prefix allocated` 那行 log 的 `protocol`。

沒有雙方都支援的版本時（例如 0.4.0 以前的 CLI），server 會在配發名稱之前拒絕這條控制通道，關閉原因寫出兩邊的版本與
要升級哪一端（`protocol mismatch: client speaks wire protocol 1, server 2-3; upgrade the CLI`），並記一行 WARN：
`control channel refused: the client speaks no wire protocol version this server does`，後面帶著
`client_protocol_min`／`client_protocol_max` 與 `server_protocol_min`／`server_protocol_max`。

開發時 `npm run dev` 會把 `/v1/console` 代理到 `127.0.0.1:18080`，所以前端程式碼裡不
需要任何 base URL——正式環境是同源。

介面語言跟 CLI 同一組：`en` / `zh-TW` / `ja`。每個語系檔都宣告成 `typeof en`，少一個
key 會讓 `npm run build` 失敗，而不是在使用者面前顯示 key 名稱。

即時視圖（總覽、我的通道、所有連線）由 server 推送（0.7.0 起，CN-075）：頁面開著時對
`/v1/console/events` 開一條串流，server 只說「哪個畫面有變」，頁面再用原本的端點重讀。通道開關立刻推送；
計數器與待核准帳號每個 `console.pollInterval` 比對一次，有變才推，同時送一個 heartbeat。串流斷掉、或被
會緩衝回應的代理擋住時，頁面改回每個間隔輪詢，並逐漸拉長間隔重試串流，所以放在任何反向代理後面都能用。
nginx 這類代理不必另外設定：回應帶 `X-Accel-Buffering: no`，heartbeat 也讓連線不會因為閒置被切斷。

## 疑難排解

**容器顯示 healthy，但主機連不上。** 容器裡的 listener 綁在容器自己的 loopback 上。
健康檢查是在容器內跑的所以照樣通過。改綁 `0.0.0.0`，由 compose 的發布規則
（`127.0.0.1:18080:18080`）限制存取範圍。

**每一筆記錄的來源位址都是代理的位址。** server log 裡會有下面其中一則警告（每次啟動各最多一次），
`peer=` 後面是代理的位址：

- `forwarded headers from a peer outside proxy.trustedProxies were ignored`：代理不在
  `trustedProxies` 裡，它送來的 `X-Forwarded-For` 被忽略了。把 `peer=` 的位址加進 `trustedProxies`。
  只有 loopback、私有或 link-local 位址的 peer 會觸發這則；直接對外的 server 收到客戶端自己帶的
  `X-Forwarded-For` 不會警告，那種位址也不該加進信任清單。
- `every address in the forwarded chain is in proxy.trustedProxies`：`trustedProxies` 填得太寬，
  把客戶端也含進去了，由右往左走鏈時每一筆都被當成代理略過。收窄到代理自己的位址。

**通道網址拿到的是自簽憑證。** Tunnel Domain 比 Control Host 深一層，host 網域的
wildcard 憑證涵蓋不到，需要第二張。

**server 啟動就退出，狀態碼 2。** 設定問題，錯誤訊息會指名是哪一個 key。常見的是
`forwardedHeaders: true` 但沒設 `trustedProxies`，或 Tunnel Domain 跟 Control Host
撞名。

**`/console/` 顯示「前端沒有被編進來」。** 這個 binary 是在沒有前端建置產物的情況下
編的。跑一次 `npm run build` 再重新 `go build`，或直接用 Docker 映像。

**設定改了卻沒生效。** 看啟動 log：`configuration loaded` 會說出實際讀了哪一個檔案，
`configuration override` 會列出每一個被覆蓋的 key 和它的來源。命令列的 `-config`
優先於 `QALUM_SERVER_CONFIG`，所以 compose 裡多寫一個 `command:` 會讓環境變數
失效。
