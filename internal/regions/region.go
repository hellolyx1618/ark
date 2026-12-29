package regions

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
)

// 离线行政区划数据来自 DataV GeoAtlas 的 areas_v3/bound/*_full.json，由应用在
// 首次使用时下载并预处理到数据根目录的 regions/region_boundaries.json；仓库里
// 不再内嵌这份数据。下载生成的结果包含全国省 / 地级市 / 区县：
//
//   - 省和地级市的边界用于按省 / 市查询，也用于地图底图；
//   - 区县边界用于更细的地名识别和地名查询，省直辖县级行政区划按上游层级保留。
//
// 查询只读本机文件，不发送坐标。数据来源与许可提示见 region_download.go。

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

type Feature struct {
	Name     string           `json:"name"`
	Province string           `json:"province"`
	Level    string           `json:"level"`
	Adcode   int              `json:"adcode"`
	BBox     [4]float64       `json:"bbox"` // minLng, minLat, maxLng, maxLat
	Polygons [][][][2]float64 `json:"polygons"`
	Center   [2]float64       `json:"center"` // lng, lat：地图区划标签的位置
}

// regionDataset 是 region_boundaries.json 的结构；Source 只用于展示数据来源。
type regionDataset struct {
	Source   string    `json:"source,omitempty"`
	Features []Feature `json:"features"`
}

// regionStorage 持有当前行政区划数据文件及其内存中的解析结果。
// 文件不在仓库里，路径由 main 在启动时注入；数据缺失时所有查询正常降级为空。
type regionStorage struct {
	mu       sync.RWMutex
	path     string
	loaded   bool
	features []Feature
	version  uint64 // 数据变化时递增，供地图路径缓存失效
}

var regionStore regionStorage

// SetRegionDataFile 指定离线行政区划数据文件，并清空已加载的内存索引。
func SetRegionDataFile(path string) {
	regionStore.mu.Lock()
	defer regionStore.mu.Unlock()
	regionStore.path = strings.TrimSpace(path)
	regionStore.loaded = false
	regionStore.features = nil
	regionStore.version++
}

// RegionDataPath 返回当前配置的离线行政区划数据文件路径。
func RegionDataPath() string {
	regionStore.mu.RLock()
	defer regionStore.mu.RUnlock()
	return regionStore.path
}

// RegionDataFileExists 报告配置的数据文件是否存在且非空。它只看文件元信息，
// 不解析内容；用于界面在启动时决定是否显示下载入口。
func RegionDataFileExists() bool {
	path := RegionDataPath()
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}

// ReloadRegionData 重新读取并解析数据文件；失败时清空内存索引并返回错误。
func ReloadRegionData() error {
	regionStore.mu.Lock()
	defer regionStore.mu.Unlock()
	regionStore.loaded = true
	regionStore.features = nil
	regionStore.version++
	path := regionStore.path
	if path == "" {
		return errors.New("未配置离线行政区划数据文件")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取离线行政区划数据：%w", err)
	}
	features, err := parseRegionFeatures(data)
	if err != nil {
		return err
	}
	regionStore.features = features
	return nil
}

// DataVersion 返回当前行政区划数据的版本号，供地图绘制缓存判断是否需要重建。
func DataVersion() uint64 {
	regionStore.mu.RLock()
	defer regionStore.mu.RUnlock()
	return regionStore.version
}

func (s *regionStorage) loadLocked() {
	s.loaded = true
	s.features = nil
	if s.path == "" {
		return
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	features, err := parseRegionFeatures(data)
	if err != nil {
		return
	}
	s.features = features
	s.version++
}

// Features 返回当前已加载的行政区划要素，首次调用时按需读取本机数据文件。
// 调用方只读，不修改返回的切片。
func Features() []Feature {
	regionStore.mu.RLock()
	if regionStore.loaded {
		features := regionStore.features
		regionStore.mu.RUnlock()
		return features
	}
	regionStore.mu.RUnlock()
	regionStore.mu.Lock()
	defer regionStore.mu.Unlock()
	if !regionStore.loaded {
		regionStore.loadLocked()
	}
	return regionStore.features
}

// parseRegionFeatures 校验并解析数据文件。手工导入的文件也走同一套校验，
// 避免把结构不完整的 JSON 保存下来替换掉可用数据。
func parseRegionFeatures(data []byte) ([]Feature, error) {
	var raw regionDataset
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("离线行政区划数据不是有效的 JSON：%w", err)
	}
	if len(raw.Features) == 0 {
		return nil, errors.New("离线行政区划数据里没有地区要素")
	}
	for i := range raw.Features {
		f := &raw.Features[i]
		if strings.TrimSpace(f.Name) == "" {
			return nil, fmt.Errorf("离线行政区划数据第 %d 个要素缺少名称", i+1)
		}
		if !hasRegionPolygon(f.Polygons) {
			return nil, fmt.Errorf("离线行政区划数据「%s」缺少边界", f.Name)
		}
		if f.BBox[0] >= f.BBox[2] || f.BBox[1] >= f.BBox[3] {
			f.BBox = regionPolygonsBBox(f.Polygons)
		}
		if f.Center[0] == 0 && f.Center[1] == 0 {
			f.Center = [2]float64{(f.BBox[0] + f.BBox[2]) / 2, (f.BBox[1] + f.BBox[3]) / 2}
		}
	}
	return raw.Features, nil
}

func hasRegionPolygon(polygons [][][][2]float64) bool {
	for _, polygon := range polygons {
		if len(polygon) > 0 && len(polygon[0]) >= 3 {
			return true
		}
	}
	return false
}

func regionPolygonsBBox(polygons [][][][2]float64) [4]float64 {
	var box [4]float64
	first := true
	for _, polygon := range polygons {
		for _, ring := range polygon {
			for _, point := range ring {
				if first {
					box = [4]float64{point[0], point[1], point[0], point[1]}
					first = false
					continue
				}
				if point[0] < box[0] {
					box[0] = point[0]
				}
				if point[1] < box[1] {
					box[1] = point[1]
				}
				if point[0] > box[2] {
					box[2] = point[0]
				}
				if point[1] > box[3] {
					box[3] = point[1]
				}
			}
		}
	}
	return box
}

// LookupRegion 按经纬度查找离线行政区划；命中不到时返回 false。
// 只用普通多边形判断，不依赖 SQLite 的 geo 能力，也不发网络请求。
func LookupRegion(lat, lng float64) (RegionInfo, bool) {
	if lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return RegionInfo{}, false
	}
	features := Features()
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

func regionContains(f *Feature, lng, lat float64) bool {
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
