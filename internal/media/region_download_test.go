package media

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hellolyx1618/ark/internal/media/regionstest"
)

const datavTestRoot = `{"features":[
 {"properties":{"adcode":110000,"name":"北京市","level":"province"},"geometry":null},
 {"properties":{"adcode":610000,"name":"陕西省","level":"province"},"geometry":null},
 {"properties":{"adcode":"100000_JD","name":"","level":"province"},"geometry":null},
 {"properties":{"adcode":710000,"name":"台湾省","level":"province"},"geometry":null}
]}`

// 测试里的区划边界都是自己编的小矩形，不依赖真实的第三方数据。
var datavTestResponses = map[string]string{
	"/110000_full.json": `{"features":[{
	 "properties":{"adcode":110101,"name":"东城区","level":"district","childrenNum":0,"center":[116.42,39.92]},
	 "geometry":{"type":"Polygon","coordinates":[[[116.400004,39.90],[116.45,39.90],[116.45,39.95],[116.40,39.95],[116.400004,39.90]]]}
	}]}`,
	"/610000_full.json": `{"features":[
	 {"properties":{"adcode":610100,"name":"西安市","level":"city","childrenNum":2,"center":[108.95,34.26]},
	  "geometry":{"type":"Polygon","coordinates":[[[108.80,34.10],[109.20,34.10],[109.20,34.40],[108.80,34.40],[108.80,34.10]]]}},
	 {"properties":{"adcode":610199,"name":"测试市","level":"city","childrenNum":0,"center":[107.5,33.5]},
	  "geometry":{"type":"Polygon","coordinates":[[[107.0,33.0],[108.0,33.0],[108.0,34.0],[107.0,34.0],[107.0,33.0]]]}}
	]}`,
	"/610100_full.json": `{"features":[
	 {"properties":{"adcode":610102,"name":"新城区","level":"district","childrenNum":0,"center":[108.95,34.26]},
	  "geometry":{"type":"MultiPolygon","coordinates":[[[[108.90,34.20],[109.00,34.20],[109.00,34.35],[108.90,34.35],[108.90,34.20]]]]}},
	 {"properties":{"adcode":610103,"name":"碑林区","level":"district","childrenNum":0,"centroid":[109.02,34.20]},
	  "geometry":{"type":"Polygon","coordinates":[[[108.95,34.15],[109.05,34.15],[109.05,34.25],[108.95,34.25],[108.95,34.15]]]}}
	]}`,
}

func startRegionTestServer(t *testing.T) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/100000_full.json":
			ioWrite(w, datavTestRoot)
		default:
			if body, ok := datavTestResponses[r.URL.Path]; ok {
				ioWrite(w, body)
				return
			}
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	old := regionSourceBase
	regionSourceBase = server.URL + "/"
	t.Cleanup(func() { regionSourceBase = old })
}

func ioWrite(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

func TestDownloadRegionDataBuildsDistrictDataset(t *testing.T) {
	startRegionTestServer(t)
	oldPath := RegionDataPath()
	t.Cleanup(func() { SetRegionDataFile(oldPath) })

	dest := filepath.Join(t.TempDir(), "regions", "region_boundaries.json")
	var lastDone, lastTotal atomic.Int64
	err := DownloadRegionData(context.Background(), dest, func(done, total int) {
		for {
			old := lastDone.Load()
			if int64(done) <= old || lastDone.CompareAndSwap(old, int64(done)) {
				break
			}
		}
		for {
			old := lastTotal.Load()
			if int64(total) <= old || lastTotal.CompareAndSwap(old, int64(total)) {
				break
			}
		}
	})
	if err != nil {
		t.Fatalf("下载失败：%v", err)
	}
	if lastDone.Load() != 4 || lastTotal.Load() != 4 {
		t.Fatalf("进度应完成 4 / 4（全国 + 2 省 + 1 个地级市），实际 %d / %d", lastDone.Load(), lastTotal.Load())
	}
	SetRegionDataFile(dest)
	features := loadRegions()
	if len(features) != 5 {
		t.Fatalf("应保存 5 个城市 / 区县要素，实际 %d：%+v", len(features), features)
	}
	byName := map[string]regionFeature{}
	for _, f := range features {
		byName[f.Name] = f
	}
	if got := byName["新城区"]; got.Province != "陕西" || got.Level != "district" {
		t.Fatalf("区县应记录所属省：%+v", got)
	}
	if got, ok := byName["西安市"]; !ok || got.Level != "city" || got.Province != "陕西" {
		t.Fatalf("有下辖区县的地级市也应保留市级边界：%+v", got)
	}
	if got := byName["测试市"]; got.Level != "city" {
		t.Fatalf("不设区的地级市应保留原边界：%+v", got)
	}
	if got := byName["东城区"]; got.Province != "北京" || got.BBox[0] != 116.40000 {
		t.Fatalf("坐标应四舍五入到 5 位且省名去掉行政后缀：%+v", got)
	}
	// 直辖市从省级接口直接得到区县；其他省按「省 → 地级市 → 区县」两级展开。
	if info, ok := LookupRegion(39.92, 116.42); !ok || info.Label() != "北京 · 东城区" {
		t.Fatalf("北京区县查询不对：%+v %v", info, ok)
	}
	if info, ok := LookupRegion(34.26, 108.95); !ok || info.Label() != "陕西 · 新城区" {
		t.Fatalf("西安区县查询不对：%+v %v", info, ok)
	}
	areas, err := ResolvePlaceAreas("西安市")
	if err != nil || len(areas) != 1 || areas[0].Label() != "陕西 · 西安市" {
		t.Fatalf("按地级市「西安市」应解析到市级地区：%+v %v", areas, err)
	}
	// 上游没有台湾子级数据，应被跳过而不是让整次下载失败。
	for _, f := range features {
		if f.Adcode == 710000 {
			t.Fatal("台湾不应出现在没有下级数据的结果里")
		}
	}
}

func TestDownloadRegionDataReportsHTTPFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer server.Close()
	old := regionSourceBase
	regionSourceBase = server.URL + "/"
	t.Cleanup(func() { regionSourceBase = old })

	dest := filepath.Join(t.TempDir(), "region_boundaries.json")
	err := DownloadRegionData(context.Background(), dest, nil)
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("HTTP 500 应返回带状态码的错误，实际 %v", err)
	}
	if _, statErr := os.Stat(dest); statErr == nil {
		t.Fatal("下载失败不应留下数据文件")
	}
}

func TestRegionDataMissingDegrades(t *testing.T) {
	oldPath := RegionDataPath()
	t.Cleanup(func() { SetRegionDataFile(oldPath) })
	SetRegionDataFile(filepath.Join(t.TempDir(), "missing.json"))

	if RegionDataFileExists() {
		t.Fatal("不存在的文件不应报告为可用")
	}
	if _, ok := LookupRegion(39.98, 116.37); ok {
		t.Fatal("没有区划数据时不应命中任何地区")
	}
	if _, err := ResolvePlaceAreas("北京"); !errors.Is(err, ErrRegionDataMissing) {
		t.Fatalf("没有区划数据时应返回 ErrRegionDataMissing，实际 %v", err)
	}
	items := []Item{{ID: 1, Latitude: floatPtr(39.9816), Longitude: floatPtr(116.3781)}}
	AnnotateRegionLabels(items)
	if items[0].PlaceName != "" {
		t.Fatalf("没有区划数据时不应编造地名：%q", items[0].PlaceName)
	}
}

func TestImportRegionDataValidatesAndReplaces(t *testing.T) {
	oldPath := RegionDataPath()
	t.Cleanup(func() { SetRegionDataFile(oldPath) })
	dest := filepath.Join(t.TempDir(), "regions", "region_boundaries.json")

	src := regionstest.Write(t.TempDir())
	count, err := ImportRegionData(src, dest)
	if err != nil || count != regionstest.FeatureCount() {
		t.Fatalf("导入合法文件失败：count=%d err=%v", count, err)
	}
	SetRegionDataFile(dest)
	if info, ok := LookupRegion(39.9816, 116.3781); !ok || info.Label() != "北京 · 海淀区" {
		t.Fatalf("导入后应能查询到合成的海淀区：%+v %v", info, ok)
	}

	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`{"features":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportRegionData(bad, dest); err == nil {
		t.Fatal("空要素文件应被拒绝")
	}
	if err := ReloadRegionData(); err != nil {
		t.Fatalf("失败的导入不应覆盖已有数据：%v", err)
	}
	if _, ok := LookupRegion(39.9816, 116.3781); !ok {
		t.Fatal("失败导入后原有数据应仍然可用")
	}
}
