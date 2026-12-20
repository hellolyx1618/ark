package media

import (
	"errors"
	"testing"
)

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

func TestResolvePlaceAreasByOfflineName(t *testing.T) {
	for _, query := range []string{"西安", "西安市"} {
		areas, err := ResolvePlaceAreas(query)
		if err != nil || len(areas) != 1 {
			t.Fatalf("ResolvePlaceAreas(%q) = %+v, %v", query, areas, err)
		}
		if areas[0].Label() != "陕西 · 西安市" {
			t.Fatalf("ResolvePlaceAreas(%q) 地区不对：%+v", query, areas[0])
		}
		if !areas[0].Contains(34.26316, 108.94802) || areas[0].Contains(39.9816, 116.3781) {
			t.Errorf("ResolvePlaceAreas(%q) 的点包含判断不对", query)
		}
	}
	// 省级地名解析为多个下级地区，但同样可以判断点。
	areas, err := ResolvePlaceAreas("北京")
	if err != nil || len(areas) != 16 {
		t.Fatalf("ResolvePlaceAreas(北京) = %d 个, %v", len(areas), err)
	}
	hit := 0
	for _, a := range areas {
		if a.Contains(39.9816, 116.3781) {
			hit++
			if a.Name != "海淀区" || a.Level != "district" {
				t.Errorf("海淀点命中的区不对：%+v", a)
			}
		}
	}
	if hit != 1 {
		t.Errorf("海淀点应只命中一个区，实际 %d", hit)
	}
	// 去掉后缀的区县名和省级全称也可以。
	haidian, err := ResolvePlaceAreas("海淀")
	if err != nil || len(haidian) != 1 || haidian[0].Label() != "北京 · 海淀区" {
		t.Fatalf("ResolvePlaceAreas(海淀) = %+v, %v", haidian, err)
	}
	for _, query := range []string{"新疆维吾尔自治区", "广西壮族自治区"} {
		if got, err := ResolvePlaceAreas(query); err != nil || len(got) == 0 {
			t.Errorf("省级全称 %q 应能查到下级地区，实际 %d, %v", query, len(got), err)
		}
	}
	// 同名地区不替用户猜。
	if _, err := ResolvePlaceAreas("朝阳"); !errors.Is(err, ErrPlaceAmbiguous) {
		t.Errorf("朝阳应提示歧义，实际 %v", err)
	}
	if _, err := ResolvePlaceAreas("不存在的地名"); !errors.Is(err, ErrPlaceNotFound) {
		t.Errorf("未知地名应报错，实际 %v", err)
	}
}
