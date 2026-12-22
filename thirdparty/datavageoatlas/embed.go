// Package datavageoatlas 以内嵌资源的形式提供第三方离线行政区划边界数据。
//
// 数据来源与许可状态见同目录 README.md；这份数据目前还不能随开源仓库分发。
package datavageoatlas

import _ "embed"

// RegionBoundariesJSON 是 DataV GeoAtlas 行政区划边界的裁剪结果。
//
//go:embed region_boundaries.json
var RegionBoundariesJSON []byte
