package media

import "testing"

func TestLookupRegionOffline(t *testing.T) {
	cases := []struct {
		name             string
		lat, lng         float64
		province, region string
	}{
		{"海淀", 39.98163, 116.37815, "北京", "海淀区"},
		{"海淀南", 39.91293, 116.28015, "北京", "海淀区"},
		{"昌平", 40.05511, 116.37604, "北京", "昌平区"},
		{"西安", 34.26316, 108.94802, "陕西", "西安市"},
		{"杭州", 30.27408, 120.15507, "浙江", "杭州市"},
	}
	for _, tc := range cases {
		info, ok := LookupRegion(tc.lat, tc.lng)
		if !ok || info.Province != tc.province || info.Name != tc.region {
			t.Errorf("%s：lookup=%+v ok=%v，期望 %s · %s", tc.name, info, ok, tc.province, tc.region)
		}
	}
	if _, ok := LookupRegion(0, 0); ok {
		t.Error("大洋中间不应该命中任何行政区")
	}
}

func TestLookupRegionLoading(t *testing.T) {
	features := loadRegions()
	if len(features) < 400 {
		t.Fatalf("离线行政区划应覆盖全国主要市区，实际只有 %d 条", len(features))
	}
	districts := 0
	for _, f := range features {
		if f.Level == "district" {
			districts++
		}
	}
	if districts < 100 {
		t.Fatalf("应有北京等市辖区的区县边界，实际 %d", districts)
	}
}
