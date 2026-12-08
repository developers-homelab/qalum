# Qalum 視覺設計資產

**Qalum** 是台灣穿山甲的布農語名稱。本目錄保存 Qalum 品牌標誌與「四時巢穴意象」的設計基準稿與高解析分層素材（`986×725`），供 Web Console（`web/console/public/`）與 Desktop（`desktop/src/Qalum.Desktop/Assets/`）共用。

## 四時巢穴意象（Four-Time Burrow System）

以 [qalum-concept-draft-v1.jpg](concepts/qalum-concept-draft-v1.jpg) 為設計基準，以台灣穿山甲的夜行生態對應四個自然光影時段，同時驅動介面語意配色與穿山甲姿態：

| 時段 | 中文名稱 | 生態姿態 | 介面色系 |
|---|---|---|---|
| `dawn` | 清晨・回巢 | 頭朝左下沿右側斜坡爬入巢穴、尾端伸出洞口 | 淺色・晨霧藍 |
| `day` | 白天・巢中睡覺 | 在巢中蜷縮成球、臉朝右下安睡（搭配向量 `z Z Z`） | 淺色・晴朗天藍 |
| `dusk` | 傍晚・甦醒 | 站起伸展面向右側洞口（搭配向量甦醒線 `\ | /`） | 深色・暮色紫灰＋暖杏桃 |
| `night` | 夜晚・起床活動 | 沿右側斜坡向上爬出巢穴、前爪攀於洞口仰望弦月 | 深色・深邃星夜藍 |

## 目錄結構

```text
design/
├── README.md
├── concepts/
│   └── qalum-concept-draft-v1.jpg         # 四時巢穴與介面設計基準稿
├── logos/
│   ├── qalum-logo-sheet.png               # 四時光影穿山甲標誌合稿
│   ├── qalum-logo-dawn.png                # 清晨標誌稿
│   ├── qalum-logo-day.png                 # 白天標誌稿
│   ├── qalum-logo-day.webp                # 白天標誌輕量版（README 亮色主題）
│   ├── qalum-logo-dusk.png                # 傍晚標誌稿
│   ├── qalum-logo-night.png               # 夜晚標誌稿
│   └── qalum-logo-night.webp              # 夜晚標誌輕量版（README 暗色主題）
└── source/
    ├── burrow-master-layer.png            # 986×725 鎖定主洞穴透明底層（白底反混色抗鋸齒）
    ├── pangolin-dawn-layer.png            # 986×725 獨立穿山甲透明角色圖層（清晨・回巢）
    ├── pangolin-day-layer.png             # 986×725 獨立穿山甲透明角色圖層（白天・睡覺）
    ├── pangolin-dusk-layer.png            # 986×725 獨立穿山甲透明角色圖層（傍晚・甦醒）
    ├── pangolin-night-layer.png           # 986×725 獨立穿山甲透明角色圖層（夜晚・出洞）
    └── layer-verification.json            # 圖層尺寸與座標驗證紀錄
```
