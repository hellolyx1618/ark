// Package regionstest 提供与下载结果同格式的合成行政区划数据，只用于测试。
//
// 这些矩形边界是手工编造的最小数据集，不来自任何第三方行政区划数据，
// 因此可以随仓库分发；它覆盖测试用到的直辖市、市辖区、地级市与歧义地名。
package regionstest

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type feature struct {
	Name     string           `json:"name"`
	Province string           `json:"province"`
	Level    string           `json:"level"`
	Adcode   int              `json:"adcode"`
	BBox     [4]float64       `json:"bbox"`
	Polygons [][][][2]float64 `json:"polygons"`
	Center   [2]float64       `json:"center"`
}

type box struct {
	name, province, level          string
	adcode                         int
	minLng, minLat, maxLng, maxLat float64
}

func rects() []box {
	return []box{
		// 北京 16 个区，分别覆盖测试里用到的海淀、昌平坐标。
		{"东城区", "北京", "district", 110101, 116.40, 39.93, 116.45, 39.96},
		{"西城区", "北京", "district", 110102, 116.35, 39.93, 116.40, 39.96},
		{"朝阳区", "北京", "district", 110105, 116.45, 39.90, 116.60, 40.00},
		{"丰台区", "北京", "district", 110106, 116.25, 39.80, 116.40, 39.88},
		{"石景山区", "北京", "district", 110107, 116.15, 39.90, 116.20, 39.95},
		{"海淀区", "北京", "district", 110108, 116.20, 39.88, 116.45, 40.02},
		{"门头沟区", "北京", "district", 110109, 115.90, 39.90, 116.15, 40.00},
		{"房山区", "北京", "district", 110111, 115.70, 39.60, 115.90, 39.80},
		{"通州区", "北京", "district", 110112, 116.60, 39.80, 116.80, 39.95},
		{"顺义区", "北京", "district", 110113, 116.60, 40.00, 116.80, 40.20},
		{"昌平区", "北京", "district", 110114, 116.20, 40.02, 116.45, 40.15},
		{"大兴区", "北京", "district", 110115, 116.30, 39.60, 116.50, 39.80},
		{"怀柔区", "北京", "district", 110116, 116.50, 40.20, 116.70, 40.50},
		{"平谷区", "北京", "district", 110117, 116.90, 40.10, 117.10, 40.30},
		{"密云区", "北京", "district", 110118, 116.80, 40.30, 117.10, 40.60},
		{"延庆区", "北京", "district", 110119, 115.80, 40.20, 116.20, 40.50},
		// 陕西保留西安市和两个区县；「西安市」可按市查询，「西安」和吉林的西安区重名。
		{"西安市", "陕西", "city", 610100, 108.80, 34.10, 109.20, 34.40},
		{"新城区", "陕西", "district", 610102, 108.90, 34.20, 109.00, 34.35},
		{"碑林区", "陕西", "district", 610103, 108.95, 34.15, 109.05, 34.25},
		{"西安区", "吉林", "district", 220403, 125.00, 42.80, 125.20, 43.00},
		// 不设区的市 / 省直辖县级单位按上游层级保留为市级要素。
		{"杭州市", "浙江", "city", 330100, 120.00, 30.00, 120.60, 30.50},
		{"海口市", "海南", "city", 460100, 110.00, 19.50, 110.80, 20.30},
		{"乌鲁木齐市", "新疆", "city", 650100, 87.00, 43.00, 88.00, 44.00},
		{"南宁市", "广西", "city", 450100, 108.00, 22.00, 109.00, 23.00},
		// 与北京朝阳区组成「朝阳」的歧义。
		{"朝阳市", "辽宁", "city", 211300, 120.30, 41.20, 120.90, 41.80},
	}
}

func rectFeature(b box) feature {
	ring := [][2]float64{
		{b.minLng, b.minLat},
		{b.maxLng, b.minLat},
		{b.maxLng, b.maxLat},
		{b.minLng, b.maxLat},
		{b.minLng, b.minLat},
	}
	return feature{
		Name:     b.name,
		Province: b.province,
		Level:    b.level,
		Adcode:   b.adcode,
		BBox:     [4]float64{b.minLng, b.minLat, b.maxLng, b.maxLat},
		Polygons: [][][][2]float64{{ring}},
		Center:   [2]float64{(b.minLng + b.maxLng) / 2, (b.minLat + b.maxLat) / 2},
	}
}

// FeatureCount 返回合成数据包含的地区数量。
func FeatureCount() int { return len(rects()) }

// JSON 返回合成行政区划数据的 JSON 字节，格式与产品下载生成的文件一致。
func JSON() []byte {
	boxes := rects()
	features := make([]feature, 0, len(boxes))
	for _, b := range boxes {
		features = append(features, rectFeature(b))
	}
	data, err := json.Marshal(struct {
		Source   string    `json:"source"`
		Features []feature `json:"features"`
	}{Source: "regionstest 合成测试数据，不来自任何第三方数据", Features: features})
	if err != nil {
		panic(err)
	}
	return data
}

// Write 把合成数据写到 dir/region_boundaries.json 并返回路径。
func Write(dir string) string {
	path := filepath.Join(dir, "region_boundaries.json")
	if err := os.WriteFile(path, JSON(), 0o644); err != nil {
		panic(err)
	}
	return path
}
