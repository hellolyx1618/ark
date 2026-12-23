package media

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

var (
	// ErrPlaceNotFound 表示离线行政区划里没有这个地名。
	ErrPlaceNotFound = errors.New("media: 没有匹配的离线行政区划")
	// ErrPlaceAmbiguous 表示地名匹配到不止一个行政区，例如「朝阳」。
	ErrPlaceAmbiguous = errors.New("media: 地名匹配到多个离线行政区划")
	// ErrRegionDataMissing 表示离线行政区划数据还没有下载或导入。
	ErrRegionDataMissing = errors.New("media: 离线行政区划数据尚未下载")
)

// RegionArea 是按地名解析出的一个离线行政区，可以判断点是否落在它里面。
// 省级地名会解析成该省 / 直辖市下的多个 RegionArea。
type RegionArea struct {
	RegionInfo
	feature *regionFeature
}

// Contains 报告经纬度点是否在该行政区内（外接矩形粗筛后再做点在多边形内）。
func (a RegionArea) Contains(lat, lng float64) bool {
	if a.feature == nil || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return false
	}
	f := a.feature
	if lng < f.BBox[0] || lng > f.BBox[2] || lat < f.BBox[1] || lat > f.BBox[3] {
		return false
	}
	return regionContains(f, lng, lat)
}

func regionAreaFromFeature(f *regionFeature) RegionArea {
	return RegionArea{
		RegionInfo: RegionInfo{Province: f.Province, Name: f.Name, Level: f.Level, Adcode: f.Adcode},
		feature:    f,
	}
}

func regionAreas(features []regionFeature, indexes []int) []RegionArea {
	areas := make([]RegionArea, 0, len(indexes))
	for _, i := range indexes {
		areas = append(areas, regionAreaFromFeature(&features[i]))
	}
	sort.Slice(areas, func(i, j int) bool {
		if areas[i].Province != areas[j].Province {
			return areas[i].Province < areas[j].Province
		}
		return areas[i].Name < areas[j].Name
	})
	return areas
}

func regionCandidateNames(features []regionFeature, indexes []int) string {
	names := make([]string, 0, len(indexes))
	for _, i := range indexes {
		names = append(names, features[i].Province+" · "+features[i].Name)
	}
	sort.Strings(names)
	const max = 6
	if len(names) > max {
		names = append(names[:max], fmt.Sprintf("等 %d 个", len(names)))
	}
	return strings.Join(names, "、")
}

func trimAdminSuffix(value string) string {
	s := strings.ReplaceAll(strings.TrimSpace(value), " ", "")
	s = strings.ReplaceAll(s, "·", "")
	// 长后缀先判断，避免「广西壮族自治区」只去掉「自治区」。
	for _, suffix := range []string{
		"特别行政区", "维吾尔自治区", "壮族自治区", "回族自治区", "自治区",
		"自治州", "自治县", "地区", "省", "市", "区", "县", "盟",
	} {
		if strings.HasSuffix(s, suffix) && len([]rune(s)) > len([]rune(suffix)) {
			return strings.TrimSuffix(s, suffix)
		}
	}
	return s
}

func hasProvinceSuffix(value string) bool {
	return strings.HasSuffix(value, "省") || strings.HasSuffix(value, "自治区") || strings.HasSuffix(value, "特别行政区")
}

// ResolvePlaceAreas 用离线行政区划的地名找地区，不发起任何网络请求。
//
// 支持省 / 自治区 / 直辖市的省名（返回该省下全部市区）、地级市、区县，以及
// 去掉了行政后缀的常用说法：「西安」=「西安市」，「海淀」=「海淀区」。省级
// 地名返回多个行政区；同名地区（例如「朝阳」）返回 ErrPlaceAmbiguous，让调用
// 方追问用户，而不是随便选一个。
func ResolvePlaceAreas(query string) ([]RegionArea, error) {
	raw := strings.ReplaceAll(strings.TrimSpace(query), " ", "")
	if raw == "" {
		return nil, fmt.Errorf("%w：地名不能为空", ErrPlaceNotFound)
	}
	features := loadRegions()
	if len(features) == 0 {
		return nil, ErrRegionDataMissing
	}

	// 1. 带后缀的原名完全一致：朝阳区、西安市。
	var exact []int
	for i := range features {
		if features[i].Name == raw {
			exact = append(exact, i)
		}
	}
	if len(exact) == 1 {
		return regionAreas(features, exact), nil
	}
	if len(exact) > 1 {
		return nil, fmt.Errorf("%w：%s 可能指 %s，请用更完整的名称", ErrPlaceAmbiguous, query, regionCandidateNames(features, exact))
	}

	norm := trimAdminSuffix(raw)
	if norm == "" {
		return nil, fmt.Errorf("%w：%s", ErrPlaceNotFound, query)
	}

	// 2. 省级地名：北京、陕西、新疆维吾尔自治区等，返回该省下全部市区。
	var provinceMatches []int
	for i := range features {
		if trimAdminSuffix(features[i].Province) == norm {
			provinceMatches = append(provinceMatches, i)
		}
	}

	// 3. 去掉行政后缀后的市 / 区县名。
	var nameMatches []int
	for i := range features {
		if trimAdminSuffix(features[i].Name) == norm {
			nameMatches = append(nameMatches, i)
		}
	}

	if len(provinceMatches) > 0 && len(nameMatches) > 0 {
		if hasProvinceSuffix(raw) {
			return regionAreas(features, provinceMatches), nil
		}
		all := append(append([]int(nil), provinceMatches...), nameMatches...)
		return nil, fmt.Errorf("%w：%s 可能指省级地区或同名城市：%s，请用更完整的名称", ErrPlaceAmbiguous, query, regionCandidateNames(features, all))
	}
	if len(provinceMatches) > 0 {
		return regionAreas(features, provinceMatches), nil
	}
	if len(nameMatches) == 1 {
		return regionAreas(features, nameMatches), nil
	}
	if len(nameMatches) > 1 {
		return nil, fmt.Errorf("%w：%s 可能指 %s，请用更完整的名称", ErrPlaceAmbiguous, query, regionCandidateNames(features, nameMatches))
	}

	// 4. 少数民族自治州等常用简称：延边 → 延边朝鲜族自治州。
	var prefixMatches []int
	if len([]rune(norm)) >= 2 {
		for i := range features {
			if strings.HasPrefix(trimAdminSuffix(features[i].Name), norm) {
				prefixMatches = append(prefixMatches, i)
			}
		}
	}
	if len(prefixMatches) == 1 {
		return regionAreas(features, prefixMatches), nil
	}
	if len(prefixMatches) > 1 {
		return nil, fmt.Errorf("%w：%s 可能指 %s，请用更完整的名称", ErrPlaceAmbiguous, query, regionCandidateNames(features, prefixMatches))
	}
	return nil, fmt.Errorf("%w：%s", ErrPlaceNotFound, query)
}
