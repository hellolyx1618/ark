# DataV GeoAtlas 离线行政区划边界

- 文件：`region_boundaries.json`（约 3.4 MB，475 条区划，含 `name`、`province`、
  `level`、`adcode`、`bbox`、`polygons`、`center`）
- 来源：DataV.GeoAtlas `areas_v3/bound/*_full.json` 的裁剪结果
- 上游数据：高德开放平台（见阿里云 DataV 文档）
- 用途：由 `internal/media` 在本地按经纬度反查行政区划地名，不发网络请求

## 使用限制：仅供学习交流

阿里云文档说明 DataV.GeoAtlas 的数据来自高德开放平台，“for learning and
communication purposes only”，版权以高德开放平台条款为准。这份数据仅供学习
交流使用，请勿用于商业用途。

本数据不在 Ark 的 MIT 许可证范围内；如需商用或其他授权，以高德开放平台
条款为准并自行确认。
