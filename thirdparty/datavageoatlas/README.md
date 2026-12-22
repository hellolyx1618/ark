# DataV GeoAtlas 离线行政区划边界

- 文件：`region_boundaries.json`（约 3.4 MB，475 条区划，含 `name`、`province`、
  `level`、`adcode`、`bbox`、`polygons`、`center`）
- 来源：DataV.GeoAtlas `areas_v3/bound/*_full.json` 的裁剪结果
- 上游数据：高德开放平台（见阿里云 DataV 文档）
- 用途：由 `internal/media` 在本地按经纬度反查行政区划地名，不发网络请求

## 许可状态：未确认，**不可再分发**

阿里云文档说明 DataV.GeoAtlas 的数据来自高德开放平台，“for learning and
communication purposes only”，版权以高德开放平台条款为准；没有可再分发的开源许可。
数据文件自身的 `source` 字段也写着 `prototype use; verify redistribution terms
before shipping`。

**在拿到明确许可或换成有许可的数据之前，不能随开源仓库公开发布。**
候选替换源见 geoBoundaries 的 CHN ADM1（Public Domain）/ ADM2（PDDL 1.0），
但字段、年份和行政层级都需要重新处理。相关历史记录见 `docs/ui-design.md`
（内部文档，不入库）。
