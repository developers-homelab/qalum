# 名詞字典（GLOSSARY）

**適用範圍：** `docs/cli/`、`docs/server/`、`docs/api/`、`README.md`、CLI 訊息（三語）、Web Console 文字（三語）、Desktop 文字（三語）、通道與 Remote 協定、daemon API。

## 1. 設定層

| 概念 | zh-TW | en | ja | 旗標／JSON／程式 | 不用 |
|---|---|---|---|---|---|
| `config init` 建立、從目前目錄往上找到的 `.qalum/config` | 目錄層設定，簡稱目錄層 | local config | ディレクトリ設定 | `--local`、`"local"`、`dir`、`LocalRoot` | 專案層、專案設定、project config、プロジェクト設定、本機層 |
| `~/.qalum/config` | 使用者層設定，簡稱使用者層 | user config | ユーザー設定 | `--global`、`"global"` | 全域設定、你自己的設定 |
| `.qalum/` 所在的目錄 | 目錄層的根目錄，簡稱根目錄 | the local config's root | ディレクトリ設定のルート | `LocalRoot`、`dir` | 專案目錄、專案根目錄 |

## 2. 連線組（stack）

| 概念 | zh-TW | en | ja | 檔案／旗標／JSON／程式 | 不用 |
|---|---|---|---|---|---|
| 一個 `qalum-compose.yaml` 描述的一組連線 | 連線組 | stack | スタック | `stacks.json`、`/stacks`、`TunnelInfo.stack` | project、專案、堆疊、群組 |
| 描述連線組的 YAML 檔 | compose 檔 | stack file | compose ファイル | `qalum-compose.yaml` | — |
| 管理連線組的 CLI plugin | compose plugin | compose plugin | compose プラグイン | `qalum-compose`、`qalum compose` | — |

## 3. 核心名詞

| zh-TW | en | ja | 不用 | 說明 |
|---|---|---|---|---|
| 通道 | tunnel | トンネル | 隧道 | |
| 連線 | connection | 接続 | — | 存起來的連線設定 |
| 主控台 | console | コンソール | 控制台 | |
| 金鑰 | key | キー（デバイスキー、API キー） | 密鑰 | |
| 金鑰（device key 與 API key 統稱） | credential | 資格情報 | 我的憑證、已儲存的憑證、通道憑證、撤銷憑證、兩種憑證 | 量詞用「把」 |
| 憑證 | certificate | 証明書 | 證書 | 只指 TLS certificate |
| 設定 | config | 設定 | 配置 | |
| plugin | plugin | プラグイン | 外掛、擴充元件、擴充功能、extension | 透過 daemon API 與主程式協作的獨立程式 |
| 網域 | domain | ドメイン | 域名 | |
| 稽核 | audit | 監査 | 審計 | |
| 除錯監聽埠 | debug listener | デバッグ用の待ち受け | — | `server.debugListen` / `QALUM__SERVER__DEBUG_LISTEN` |

## 4. 測試護欄

- `internal/cli/commands/help_i18n_test.go`：`TestNoFlagIsNamedProject`
- `internal/conformance/glossary_test.go`：`TestTheGlossaryListsEveryForbiddenTerm`、`TestNoForbiddenTermIsUsedWhereTheGlossaryApplies`
