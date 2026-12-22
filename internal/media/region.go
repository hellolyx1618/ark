package media

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/hellolyx1618/ark/thirdparty/datavageoatlas"
)

// thirdparty/datavageoatlas/region_boundaries.json 是离线行政区划边界的裁剪结果：
//
//   - 北京、天津、上海、重庆、香港、澳门到区县级；
//   - 其他省 / 自治区到地级市（省直辖县级行政区划也按数据中的层级保留）。
//
// 数据由 DataV GeoAtlas 的 areas_v3/bound/*_full.json 预处理而来，仅做本机
// 查询，不发送坐标。台湾暂无对应的同源边界数据，不在这里。许可状态见该目录
// 的 README.md：在确认可再分发之前，这份数据不能随开源仓库发布。

// RegionInfo 是一个离线行政区划命中的结果。
type RegionInfo struct {
	Province string
	Name     string
	Level    string
	Adcode   int
}

// Label 返回界面用的粗地名，例如「北京 · 海淀区」「陕西 · 西安市」。
func (r RegionInfo) Label() string {
	if r.Province == "" {
		return r.Name
	}
	if r.Name == "" {
		return r.Province
	}
	return r.Province + " · " + r.Name
}

type regionFeature struct {
	Name     string           `json:"name"`
	Province string           `json:"province"`
	Level    string           `json:"level"`
	Adcode   int              `json:"adcode"`
	BBox     [4]float64       `json:"bbox"` // minLng, minLat, maxLng, maxLat
	Polygons [][][][2]float64 `json:"polygons"`
	Center   [2]float64       `json:"center"` // lng, lat：地图区划标签的位置
}

type regionIndex struct {
	once     sync.Once
	features []regionFeature
	ok       bool
}

var regions regionIndex

func loadRegions() []regionFeature {
	regions.once.Do(func() {
		var raw struct {
			Features []regionFeature `json:"features"`
		}
		if err := json.Unmarshal(datavageoatlas.RegionBoundariesJSON, &raw); err != nil {
			return
		}
		regions.features = raw.Features
		regions.ok = len(raw.Features) > 0
	})
	return regions.features
}

// LookupRegion 按经纬度查找离线行政区划；命中不到时返回 false。
// 只用普通多边形判断，不依赖 SQLite 的 geo 能力，也不发网络请求。
func LookupRegion(lat, lng float64) (RegionInfo, bool) {
	if lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return RegionInfo{}, false
	}
	features := loadRegions()
	var best RegionInfo
	bestArea := 0.0
	for i := range features {
		f := &features[i]
		if lng < f.BBox[0] || lng > f.BBox[2] || lat < f.BBox[1] || lat > f.BBox[3] {
			continue
		}
		if !regionContains(f, lng, lat) {
			continue
		}
		area := (f.BBox[2] - f.BBox[0]) * (f.BBox[3] - f.BBox[1])
		if bestArea == 0 || area < bestArea {
			bestArea = area
			best = RegionInfo{Province: f.Province, Name: f.Name, Level: f.Level, Adcode: f.Adcode}
		}
	}
	return best, bestArea > 0
}

func regionContains(f *regionFeature, lng, lat float64) bool {
	for _, polygon := range f.Polygons {
		if len(polygon) == 0 || !ringContains(polygon[0], lng, lat) {
			continue
		}
		inHole := false
		for _, hole := range polygon[1:] {
			if ringContains(hole, lng, lat) {
				inHole = true
				break
			}
		}
		if !inHole {
			return true
		}
	}
	return false
}

// ringContains 是常用的奇偶射线法：从点向右画水平射线，穿过边界的次数为奇数
// 则在多边形内；为偶数则在外部。ring 的点是经度、纬度。
func ringContains(ring [][2]float64, lng, lat float64) bool {
	inside := false
	j := len(ring) - 1
	for i := 0; i < len(ring); i++ {
		xi, yi := ring[i][0], ring[i][1]
		xj, yj := ring[j][0], ring[j][1]
		if (yi > lat) != (yj > lat) && lng < (xj-xi)*(lat-yi)/(yj-yi)+xi {
			inside = !inside
		}
		j = i
	}
	return inside
}

// isRegionLabel 判断一个 PlaceName 是否像我们离线算出的粗地名。
func isRegionLabel(name string) bool {
	return strings.Contains(name, " · ") && !strings.Contains(name, "/")
}
