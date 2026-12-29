package media

import (
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/regions"
)

// regionDrawFeature 是一个行政区划要素在基础视野（自动适配、未缩放平移）
// 下的画布路径。地图每次平移/缩放重画时复用这些路径，不再逐帧重建上百万个
// 顶点——全国区县数据一整幅每帧重建路径会分配几十 MB，拖动时内存会暴涨。
type regionDrawFeature struct {
	feature *regions.Feature
	path    ui.Path
}

type regionDrawData struct {
	version       uint64
	base          mapViewport
	features      []regionDrawFeature
	withDistricts map[int]bool
}

var regionDrawCache struct {
	mu   sync.Mutex
	data regionDrawData
}

// mapRegionDrawData 返回基础视野下的绘制路径，缓存随区划数据版本和基础视野
// 变化重建。基础视野只在筛选/搜索/数据变化时改变，拖动和缩放不会改变它。
func mapRegionDrawData(base mapViewport) regionDrawData {
	version := regions.DataVersion()
	features := regions.Features()
	if regions.DataVersion() != version {
		version = regions.DataVersion()
		features = regions.Features()
	}

	regionDrawCache.mu.Lock()
	defer regionDrawCache.mu.Unlock()
	cached := regionDrawCache.data
	if cached.version == version && cached.base == base && (len(cached.features) > 0 || len(features) == 0) {
		return cached
	}

	draws := make([]regionDrawFeature, 0, len(features))
	withDistricts := make(map[int]bool, len(features))
	for i := range features {
		feature := &features[i]
		if feature.Level == "district" {
			withDistricts[feature.Adcode/100] = true
		}
		var path ui.Path
		path.FillRule(ui.EvenOdd)
		for _, polygon := range feature.Polygons {
			for _, ring := range polygon {
				if len(ring) < 3 {
					continue
				}
				for j, point := range ring {
					x, y := mapProject(base, point[1], point[0])
					if j == 0 {
						path.MoveTo(x, y)
					} else {
						path.LineTo(x, y)
					}
				}
				path.Close()
			}
		}
		draws = append(draws, regionDrawFeature{feature: feature, path: path})
	}
	data := regionDrawData{version: version, base: base, features: draws, withDistricts: withDistricts}
	regionDrawCache.data = data
	return data
}
