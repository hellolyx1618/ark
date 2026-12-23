package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
)

// 离线行政区划数据的下载与预处理。
//
// 数据来自阿里云 DataV.GeoAtlas 的 areas_v3/bound/*_full.json，上游数据来自高德
// 开放平台。官方文档说明这些数据仅供学习交流，不得商用；应用只在用户首次使用时
// 从官方地址下载到本机，不随仓库分发，也不上传任何本机内容。需要商用或其他授权
// 时，请以高德开放平台条款为准，或把手工业准备的同格式数据导入本机。
const (
	regionSourceBaseDefault = "https://geo.datav.aliyun.com/areas_v3/bound/"
	regionSourceHelpURL     = "https://datav.aliyun.com/portal/school/atlas/area_selector"
	regionDownloadNotice    = "数据来自阿里云 DataV.GeoAtlas（源数据来自高德开放平台），仅供学习交流，不得商用。来源：" + regionSourceHelpURL
	regionDownloadMaxBody   = 64 << 20
	regionImportMaxSize     = 256 << 20
)

// regionSourceBase 在测试里替换成 httptest 地址。
var regionSourceBase = regionSourceBaseDefault

// regionHTTPClient 供下载使用；超时由单次请求控制，整体取消由 ctx 控制。
var regionHTTPClient = &http.Client{Timeout: 90 * time.Second}

var errRegionDataGone = errors.New("上游没有该地区的下级数据")

type datavProperties struct {
	Adcode      json.RawMessage `json:"adcode"`
	Name        string          `json:"name"`
	Level       string          `json:"level"`
	ChildrenNum int             `json:"childrenNum"`
	Center      []float64       `json:"center"`
	Centroid    []float64       `json:"centroid"`
}

type datavFeature struct {
	Properties datavProperties `json:"properties"`
	Geometry   *datavGeometry  `json:"geometry"`
}

type datavGeometry struct {
	Type        string          `json:"type"`
	Coordinates json.RawMessage `json:"coordinates"`
}

func decodeDatav(data []byte) ([]datavFeature, error) {
	var collection struct {
		Features []datavFeature `json:"features"`
	}
	if err := json.Unmarshal(data, &collection); err != nil {
		return nil, fmt.Errorf("上游行政区划数据格式变化：%w", err)
	}
	if len(collection.Features) == 0 {
		return nil, fmt.Errorf("上游行政区划数据没有地区要素")
	}
	return collection.Features, nil
}

func datavAdcode(raw json.RawMessage) (int, bool) {
	var number int
	if err := json.Unmarshal(raw, &number); err == nil {
		return number, true
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		if number, err := strconv.Atoi(text); err == nil {
			return number, true
		}
	}
	return 0, false
}

func fetchDatav(ctx context.Context, name string) ([]byte, error) {
	url := regionSourceBase + name
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 400 * time.Millisecond):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		resp, err := regionHTTPClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			return nil, fmt.Errorf("%w：%s", errRegionDataGone, name)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = fmt.Errorf("下载 %s 失败：HTTP %s", name, resp.Status)
			continue
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, regionDownloadMaxBody+1))
		resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		if len(data) > regionDownloadMaxBody {
			return nil, fmt.Errorf("下载 %s 失败：响应超过 %d MB", name, regionDownloadMaxBody>>20)
		}
		return data, nil
	}
	if lastErr == nil {
		lastErr = errors.New("未知下载错误")
	}
	return nil, fmt.Errorf("下载 %s 失败：%w", name, lastErr)
}

func roundRegionCoord(v float64) float64 {
	return math.Round(v*1e5) / 1e5
}

func datavPolygons(geometry *datavGeometry) ([][][][2]float64, bool) {
	if geometry == nil {
		return nil, false
	}
	var polygons [][][][2]float64
	switch geometry.Type {
	case "Polygon":
		var rings [][][2]float64
		if err := json.Unmarshal(geometry.Coordinates, &rings); err != nil {
			return nil, false
		}
		polygons = [][][][2]float64{rings}
	case "MultiPolygon":
		if err := json.Unmarshal(geometry.Coordinates, &polygons); err != nil {
			return nil, false
		}
	default:
		return nil, false
	}
	for pi := range polygons {
		for ri := range polygons[pi] {
			for qi := range polygons[pi][ri] {
				point := &polygons[pi][ri][qi]
				point[0] = roundRegionCoord(point[0])
				point[1] = roundRegionCoord(point[1])
			}
		}
	}
	if !hasRegionPolygon(polygons) {
		return nil, false
	}
	return polygons, true
}

func convertDatavFeature(f datavFeature, province string) (regionFeature, bool) {
	properties := f.Properties
	name := strings.TrimSpace(properties.Name)
	if name == "" {
		return regionFeature{}, false
	}
	adcode, ok := datavAdcode(properties.Adcode)
	if !ok {
		return regionFeature{}, false
	}
	polygons, ok := datavPolygons(f.Geometry)
	if !ok {
		return regionFeature{}, false
	}
	bbox := regionPolygonsBBox(polygons)
	center := properties.Center
	if len(center) < 2 || (center[0] == 0 && center[1] == 0) {
		center = properties.Centroid
	}
	if len(center) < 2 || (center[0] == 0 && center[1] == 0) {
		center = []float64{(bbox[0] + bbox[2]) / 2, (bbox[1] + bbox[3]) / 2}
	}
	return regionFeature{
		Name:     name,
		Province: province,
		Level:    properties.Level,
		Adcode:   adcode,
		BBox:     bbox,
		Polygons: polygons,
		Center:   [2]float64{center[0], center[1]},
	}, true
}

type regionProvince struct {
	shortName string
	adcode    int
}

type regionCity struct {
	province string
	name     string
	adcode   int
}

// parseProvinceFeatures 解析一个省的 *_full.json：地级市和区县都会保存边界，
// 有下辖区县的地级市再记下来展开区县；没有下辖区县的地级市 / 县级市保留原边界；
// 直辖市、香港、澳门返回的区县直接保存。
func parseProvinceFeatures(data []byte, province string) ([]regionFeature, []regionCity, error) {
	features, err := decodeDatav(data)
	if err != nil {
		return nil, nil, err
	}
	var out []regionFeature
	var cities []regionCity
	for _, feature := range features {
		properties := feature.Properties
		if strings.TrimSpace(properties.Name) == "" {
			continue
		}
		switch properties.Level {
		case "district":
			if converted, ok := convertDatavFeature(feature, province); ok {
				out = append(out, converted)
			}
		case "city":
			if converted, ok := convertDatavFeature(feature, province); ok {
				out = append(out, converted)
			}
			if properties.ChildrenNum > 0 {
				adcode, ok := datavAdcode(properties.Adcode)
				if !ok {
					continue
				}
				cities = append(cities, regionCity{province: province, name: strings.TrimSpace(properties.Name), adcode: adcode})
			}
		}
	}
	if len(out) == 0 && len(cities) == 0 {
		return nil, nil, fmt.Errorf("上游省份「%s」没有可用的下级边界", province)
	}
	return out, cities, nil
}

func parseCityFeatures(data []byte, province, city string) ([]regionFeature, error) {
	features, err := decodeDatav(data)
	if err != nil {
		return nil, err
	}
	out := make([]regionFeature, 0, len(features))
	for _, feature := range features {
		if converted, ok := convertDatavFeature(feature, province); ok {
			out = append(out, converted)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("上游城市「%s」没有可用的区县边界", city)
	}
	return out, nil
}

// DownloadRegionData 从 DataV GeoAtlas 下载全国省 / 市 / 区县边界，转换成 Ark
// 使用的精简格式并原子地写入 dest。progress 的 done / total 分两步更新：先只算
// 全国和省，解析出需要展开的地级市后再把 total 加上这些市。
func DownloadRegionData(ctx context.Context, dest string, progress func(done, total int)) error {
	if progress == nil {
		progress = func(int, int) {}
	}
	if strings.TrimSpace(dest) == "" {
		return errors.New("未配置离线行政区划数据文件路径")
	}

	rootData, err := fetchDatav(ctx, "100000_full.json")
	if err != nil {
		return err
	}
	rootFeatures, err := decodeDatav(rootData)
	if err != nil {
		return err
	}
	var provinces []regionProvince
	for _, feature := range rootFeatures {
		properties := feature.Properties
		if properties.Level != "province" || strings.TrimSpace(properties.Name) == "" {
			continue
		}
		adcode, ok := datavAdcode(properties.Adcode)
		if !ok {
			continue
		}
		// 上游没有台湾省级子级边界（710000_full.json 返回 404）；与原有数据范围一致。
		if adcode == 710000 {
			continue
		}
		provinces = append(provinces, regionProvince{shortName: trimAdminSuffix(properties.Name), adcode: adcode})
	}
	if len(provinces) == 0 {
		return errors.New("上游数据里没有省份")
	}

	var done atomic.Int64
	done.Store(1)
	baseTotal := 1 + len(provinces)
	progress(int(done.Load()), baseTotal)

	provinceFeatures := make([][]regionFeature, len(provinces))
	provinceCities := make([][]regionCity, len(provinces))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	for i := range provinces {
		i := i
		g.Go(func() error {
			name := strconv.Itoa(provinces[i].adcode) + "_full.json"
			data, err := fetchDatav(gctx, name)
			if err != nil {
				return fmt.Errorf("下载「%s」：%w", provinces[i].shortName, err)
			}
			features, cities, err := parseProvinceFeatures(data, provinces[i].shortName)
			if err != nil {
				return err
			}
			provinceFeatures[i] = features
			provinceCities[i] = cities
			progress(int(done.Add(1)), baseTotal)
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}

	var all []regionFeature
	var cities []regionCity
	for i := range provinces {
		all = append(all, provinceFeatures[i]...)
		cities = append(cities, provinceCities[i]...)
	}
	total := baseTotal + len(cities)
	progress(int(done.Load()), total)

	cityFeatures := make([][]regionFeature, len(cities))
	cityGroup, cityCtx := errgroup.WithContext(ctx)
	cityGroup.SetLimit(4)
	for i := range cities {
		i := i
		cityGroup.Go(func() error {
			name := strconv.Itoa(cities[i].adcode) + "_full.json"
			data, err := fetchDatav(cityCtx, name)
			if err != nil {
				if errors.Is(err, errRegionDataGone) {
					progress(int(done.Add(1)), total)
					return nil
				}
				return fmt.Errorf("下载「%s」的区县：%w", cities[i].name, err)
			}
			features, err := parseCityFeatures(data, cities[i].province, cities[i].name)
			if err != nil {
				return err
			}
			cityFeatures[i] = features
			progress(int(done.Add(1)), total)
			return nil
		})
	}
	if err := cityGroup.Wait(); err != nil {
		return err
	}

	for i := range cities {
		all = append(all, cityFeatures[i]...)
	}
	if len(all) == 0 {
		return errors.New("没有生成任何行政区划数据")
	}
	data, err := json.Marshal(regionDataset{Source: regionDownloadNotice, Features: all})
	if err != nil {
		return fmt.Errorf("序列化行政区划数据：%w", err)
	}
	if _, err := parseRegionFeatures(data); err != nil {
		return err
	}
	return writeRegionFile(dest, data)
}

// writeRegionFile 先写同目录临时文件再重命名，避免中断时留下半个数据文件。
func writeRegionFile(dest string, data []byte) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建行政区划数据目录：%w", err)
	}
	file, err := os.CreateTemp(dir, ".region_boundaries-*.json")
	if err != nil {
		return fmt.Errorf("创建行政区划数据临时文件：%w", err)
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if _, err := file.Write(data); err != nil {
		file.Close()
		return fmt.Errorf("写入行政区划数据：%w", err)
	}
	if err := file.Chmod(0o644); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return fmt.Errorf("保存行政区划数据：%w", err)
	}
	return nil
}

// ImportRegionData 校验并导入一份与下载结果同格式的行政区划 JSON，返回要素数。
func ImportRegionData(src, dest string) (int, error) {
	if strings.TrimSpace(src) == "" {
		return 0, errors.New("没有选择要导入的文件")
	}
	if strings.TrimSpace(dest) == "" {
		return 0, errors.New("未配置离线行政区划数据文件路径")
	}
	info, err := os.Stat(src)
	if err != nil {
		return 0, fmt.Errorf("读取导入文件：%w", err)
	}
	if info.IsDir() {
		return 0, errors.New("导入的文件是一个目录")
	}
	if info.Size() > regionImportMaxSize {
		return 0, fmt.Errorf("导入文件超过 %d MB", regionImportMaxSize>>20)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return 0, fmt.Errorf("读取导入文件：%w", err)
	}
	features, err := parseRegionFeatures(data)
	if err != nil {
		return 0, err
	}
	if err := writeRegionFile(dest, data); err != nil {
		return 0, err
	}
	return len(features), nil
}
