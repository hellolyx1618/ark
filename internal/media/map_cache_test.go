package media

import "testing"

func TestMapRegionDrawDataReusesPathsForSameViewport(t *testing.T) {
	base := mapViewport{minLng: 100, maxLng: 110, minLat: 30, maxLat: 40}
	first := mapRegionDrawData(base)
	if len(first.features) == 0 {
		t.Fatal("合成区划数据应生成绘制路径")
	}
	second := mapRegionDrawData(base)
	if &first.features[0] != &second.features[0] {
		t.Fatal("同一区划版本和基础视野应复用已缓存的路径")
	}

	other := mapRegionDrawData(mapViewport{minLng: 100, maxLng: 120, minLat: 25, maxLat: 45})
	if &other.features[0] == &first.features[0] {
		t.Fatal("基础视野变化后应重建路径")
	}
}
