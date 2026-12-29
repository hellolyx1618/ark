package media

import (
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/hellolyx1618/ark/internal/regions"
)

// mapClusterMeters 是地图上把照片坐标合为同一个地点簇的距离阈值。
// 约 1 公里，既能合并同一次出行的相邻位置，也不会把城市里的不同去处全糊在一起。
const mapClusterMeters = 1000.0

// MapPlace 是地图上的一个地点簇。它只由坐标派生，不落库，不依赖 place_name。
type MapPlace struct {
	Key         string
	Title       string // 例：北京 · 海淀区 · 地点 1
	Region      string // 例：北京 · 海淀区（找不到区划时为空）
	RegionLevel string // district / city，用于说明地名精度
	CenterLat   float64
	CenterLng   float64
	PhotoIDs    []int64
}

// AnnotateRegionLabels 给有经纬度且还没有地名的照片补上离线粗地名。
// 只修改展示用的内存快照，不写回数据库；已有 PlaceName 的记录原样保留。
func AnnotateRegionLabels(items []Item) {
	labels := map[string]string{}
	for i := range items {
		if items[i].PlaceName != "" || items[i].Latitude == nil || items[i].Longitude == nil {
			continue
		}
		key := fmt.Sprintf("%.4f,%.4f", *items[i].Latitude, *items[i].Longitude)
		label, ok := labels[key]
		if !ok {
			if info, found := regions.LookupRegion(*items[i].Latitude, *items[i].Longitude); found {
				label = info.Label()
			}
			labels[key] = label
		}
		if label != "" {
			items[i].PlaceName = label
		}
	}
}

type mapPoint struct {
	id       int64
	lat, lng float64
}

// buildMapPlaces 把全库有经纬度的照片按约 1km 聚成地点簇。聚类结果只依赖坐标，
// 不依赖当前筛选，所以切换筛选时同一个地点不会被拆开或改名。
func buildMapPlaces(items []Item) []MapPlace {
	points := make([]mapPoint, 0, len(items))
	for _, item := range items {
		if item.Latitude == nil || item.Longitude == nil {
			continue
		}
		points = append(points, mapPoint{id: item.ID, lat: *item.Latitude, lng: *item.Longitude})
	}
	if len(points) == 0 {
		return nil
	}
	sort.Slice(points, func(i, j int) bool { return points[i].id < points[j].id })

	parent := make([]int, len(points))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra == rb {
			return
		}
		if ra < rb {
			parent[rb] = ra
		} else {
			parent[ra] = rb
		}
	}

	var meanLat float64
	for _, p := range points {
		meanLat += p.lat
	}
	meanLat /= float64(len(points))
	latStep := 0.01 // 约 1.1km
	lngStep := latStep / math.Max(math.Cos(meanLat*math.Pi/180), 0.15)
	type cell struct{ x, y int }
	cells := map[cell][]int{}
	cellOf := func(lat, lng float64) cell {
		return cell{x: int(math.Floor(lng / lngStep)), y: int(math.Floor(lat / latStep))}
	}
	for i, p := range points {
		c := cellOf(p.lat, p.lng)
		cells[c] = append(cells[c], i)
	}
	for i, p := range points {
		c := cellOf(p.lat, p.lng)
		for dx := -1; dx <= 1; dx++ {
			for dy := -1; dy <= 1; dy++ {
				for _, j := range cells[cell{x: c.x + dx, y: c.y + dy}] {
					if j <= i {
						continue
					}
					if haversineMeters(p.lat, p.lng, points[j].lat, points[j].lng) <= mapClusterMeters {
						union(i, j)
					}
				}
			}
		}
	}

	groups := map[int][]int{}
	for i := range points {
		root := find(i)
		groups[root] = append(groups[root], i)
	}
	leaders := make([]int, 0, len(groups))
	for root := range groups {
		leaders = append(leaders, root)
	}
	sort.Slice(leaders, func(i, j int) bool { return leaders[i] < leaders[j] })

	places := make([]MapPlace, 0, len(leaders))
	for _, root := range leaders {
		idx := groups[root]
		var latSum, lngSum float64
		ids := make([]int64, 0, len(idx))
		for _, i := range idx {
			latSum += points[i].lat
			lngSum += points[i].lng
			ids = append(ids, points[i].id)
		}
		centerLat := latSum / float64(len(idx))
		centerLng := lngSum / float64(len(idx))
		info, ok := regions.LookupRegion(centerLat, centerLng)
		place := MapPlace{
			Key:       "place-" + strconv.FormatInt(ids[0], 10),
			CenterLat: centerLat, CenterLng: centerLng, PhotoIDs: ids,
		}
		if ok {
			place.Region, place.RegionLevel = info.Label(), info.Level
		}
		if place.Region == "" {
			// 直接取第一个成员的位置兜底：簇中心可能恰在边界外的海里或境外。
			for _, i := range idx {
				if member, found := regions.LookupRegion(points[i].lat, points[i].lng); found {
					place.Region, place.RegionLevel = member.Label(), member.Level
					break
				}
			}
		}
		places = append(places, place)
	}

	perRegion := map[string]int{}
	for i := range places {
		prefix := places[i].Region
		if prefix == "" {
			prefix = "未命名地点"
			perRegion[prefix]++
			places[i].Title = fmt.Sprintf("%s %d", prefix, perRegion[prefix])
			continue
		}
		perRegion[prefix]++
		places[i].Title = fmt.Sprintf("%s · 地点 %d", prefix, perRegion[prefix])
	}
	return places
}

func haversineMeters(lat1, lng1, lat2, lng2 float64) float64 {
	const earthRadius = 6371000.0
	rad := math.Pi / 180
	dLat := (lat2 - lat1) * rad
	dLng := (lng2 - lng1) * rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * earthRadius * math.Asin(math.Sqrt(a))
}

func sameMapPlaces(a, b []MapPlace) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Key != b[i].Key || a[i].Title != b[i].Title || a[i].Region != b[i].Region ||
			a[i].RegionLevel != b[i].RegionLevel || a[i].CenterLat != b[i].CenterLat || a[i].CenterLng != b[i].CenterLng ||
			len(a[i].PhotoIDs) != len(b[i].PhotoIDs) {
			return false
		}
		for j := range a[i].PhotoIDs {
			if a[i].PhotoIDs[j] != b[i].PhotoIDs[j] {
				return false
			}
		}
	}
	return true
}
