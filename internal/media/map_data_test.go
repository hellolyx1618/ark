package media

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/hellolyx1618/ark/internal/regions"
)

func floatPtr(v float64) *float64 { return &v }

func TestBuildMapPlacesClustersByDistance(t *testing.T) {
	items := []Item{
		{ID: 3, Latitude: floatPtr(40.055107116666662), Longitude: floatPtr(116.37603759749999)},
		{ID: 4, Latitude: floatPtr(39.981594444444447), Longitude: floatPtr(116.37812777777778)},
		{ID: 5, Latitude: floatPtr(39.981669444444449), Longitude: floatPtr(116.37811944444444)},
		{ID: 6, Latitude: floatPtr(39.981625), Longitude: floatPtr(116.37818888888889)},
		{ID: 7, Latitude: floatPtr(39.912933333333335), Longitude: floatPtr(116.28015)},
	}
	places := buildMapPlaces(items)
	if len(places) != 3 {
		t.Fatalf("5 个坐标应聚成 3 个地点簇，得到 %d：%+v", len(places), places)
	}
	var sizes []int
	for _, p := range places {
		sizes = append(sizes, len(p.PhotoIDs))
	}
	slices.Sort(sizes)
	if !slices.Equal(sizes, []int{1, 1, 3}) {
		t.Fatalf("簇大小应为 1,1,3：%v", sizes)
	}
	for _, p := range places {
		if p.Region == "" {
			t.Fatalf("簇 %+v 应能命中离线区县", p)
		}
		if len(p.PhotoIDs) == 3 && (p.Region != "北京 · 海淀区" || p.RegionLevel != "district") {
			t.Fatalf("三张照片的簇应落在北京 · 海淀区：%+v", p)
		}
	}
	// 有名字的区县下面有两个簇，用地点 1/2 区分。
	titles := map[string]bool{}
	for _, p := range places {
		titles[p.Title] = true
	}
	for _, want := range []string{"北京 · 海淀区 · 地点 1", "北京 · 海淀区 · 地点 2", "北京 · 昌平区 · 地点 1"} {
		if !titles[want] {
			t.Errorf("缺少地点标题 %q：%v", want, titles)
		}
	}
}

func TestAnnotateRegionLabels(t *testing.T) {
	items := []Item{
		{ID: 1, Latitude: floatPtr(39.9816), Longitude: floatPtr(116.3781)},
		{ID: 2, Latitude: floatPtr(34.26316), Longitude: floatPtr(108.94802)},
		{ID: 3, Latitude: floatPtr(0), Longitude: floatPtr(0)},
		{ID: 4, PlaceName: "青岛"},
		{ID: 5},
	}
	AnnotateRegionLabels(items)
	if items[0].PlaceName != "北京 · 海淀区" || items[1].PlaceName != "陕西 · 新城区" {
		t.Fatalf("离线粗地名不对：%q, %q", items[0].PlaceName, items[1].PlaceName)
	}
	if items[2].PlaceName != "" || items[3].PlaceName != "青岛" || items[4].PlaceName != "" {
		t.Fatalf("找不到 / 已有 / 无坐标记录不应被覆盖：%q %q %q", items[2].PlaceName, items[3].PlaceName, items[4].PlaceName)
	}
}

func TestAnnotateRegionLabelsWithoutRegionData(t *testing.T) {
	oldPath := regions.RegionDataPath()
	t.Cleanup(func() { regions.SetRegionDataFile(oldPath) })
	regions.SetRegionDataFile(filepath.Join(t.TempDir(), "missing.json"))

	items := []Item{{ID: 1, Latitude: floatPtr(39.9816), Longitude: floatPtr(116.3781)}}
	AnnotateRegionLabels(items)
	if items[0].PlaceName != "" {
		t.Fatalf("没有区划数据时不应编造地名：%q", items[0].PlaceName)
	}
}

func TestBuildMapPlacesNoCoords(t *testing.T) {
	if got := buildMapPlaces([]Item{{ID: 1}}); len(got) != 0 {
		t.Fatalf("没有坐标时不应生成簇：%+v", got)
	}
}
