# Qalum 操作手冊（Docusaurus）

本目錄為 Qalum 官方多國語言操作手冊，採用 **Docusaurus 3**、**Mermaid 圖表**與系統原生的 **四時穿山甲配色（清晨／白天／傍晚／夜晚）**，支援 **正體中文**、**English** 與 **日本語** 站內即時切換。

## 本機預覽（單一指令，直接切換三語）

```bash
cd docs/website
npm install
npm run start
```

開啟 `http://localhost:3000/qalum/` 後，可直接在右上角語系選單自由切換 **正體中文 / English / 日本語**，無需另外開啟不同語系的指令。

## 建置與預覽正式產物

```bash
cd docs/website
npm run typecheck
npm run preview    # 等同 npm run build && npm run serve
```

> 預設 `baseUrl` 為 `/qalum/`（對應 GitHub Pages）。若需部署於根網域，可設定 `DOCUSAURUS_BASE_URL=/` 後再執行 `npm run build`。
