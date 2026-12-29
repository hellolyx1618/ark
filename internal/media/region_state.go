package media

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/regions"
)

const (
	regionStatusMissing     = "missing"
	regionStatusDownloading = "downloading"
	regionStatusReady       = "ready"
	regionStatusFailed      = "failed"
)

// RegionDataState 是离线行政区划数据此刻的界面状态。Done / Total 是已经完成的
// 下载请求数（全国 + 各省 + 各地级市），Total 在解析出全部地级市后更新。
type RegionDataState struct {
	Status string
	Done   int
	Total  int
	Error  string
}

// pickRegionFile 弹出系统文件选择框，选择一份与下载结果同格式的行政区划 JSON。
func pickRegionFile() (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "导入离线行政区划数据",
		Message:     "选择 region_boundaries.json（与下载结果同格式的 JSON）",
		ButtonLabel: "导入",
		Filters: []mygo.FileFilter{{
			Name:       "行政区划数据",
			Extensions: []string{"json"},
		}},
	})
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", nil
	}
	return paths[0], nil
}

// EnsureRegionData 在应用首次打开窗口时调用：本机还没有行政区划数据时自动开始
// 下载一次。下载失败或用户取消后不会自动重试，由地图页的横幅提供重试与导入。
func (m *Model) EnsureRegionData(c *ui.Context) {
	if m.regionAutoStarted {
		return
	}
	m.regionAutoStarted = true
	if m.RegionData.Get().Status == regionStatusMissing {
		m.DownloadRegions(c)
	}
}

// DownloadRegions 下载全国省 / 市 / 区县边界并替换本机数据。界面在后台执行，
// 进度通过 RegionData 信号报告；成功后立刻重算当前照片的区划地名与地图簇。
func (m *Model) DownloadRegions(c *ui.Context) {
	if c == nil || m.regionDownloading {
		return
	}
	path := regions.RegionDataPath()
	if path == "" {
		m.RegionData.Set(RegionDataState{Status: regionStatusFailed, Error: "未配置离线行政区划数据文件"})
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.regionDownloading = true
	m.regionCancel = cancel
	m.RegionData.Set(RegionDataState{Status: regionStatusDownloading})
	go func() {
		err := regions.DownloadRegionData(ctx, path, func(done, total int) {
			c.Post(func() {
				state := m.RegionData.Peek()
				if state.Status != regionStatusDownloading {
					return
				}
				// 回调用多个下载协程并发报告，界面只接受单调前进的进度。
				if done > state.Done {
					state.Done = done
				}
				if total > state.Total {
					state.Total = total
				}
				m.RegionData.Set(state)
			})
		})
		c.Post(func() {
			cancel()
			m.regionDownloading = false
			m.regionCancel = nil
			if err != nil {
				if errors.Is(err, context.Canceled) {
					m.RegionData.Set(RegionDataState{Status: regionStatusMissing})
					return
				}
				m.RegionData.Set(RegionDataState{Status: regionStatusFailed, Error: err.Error()})
				return
			}
			if err := regions.ReloadRegionData(); err != nil {
				m.RegionData.Set(RegionDataState{Status: regionStatusFailed, Error: err.Error()})
				return
			}
			m.RegionData.Set(RegionDataState{Status: regionStatusReady})
			m.refreshRegionLabels()
		})
	}()
}

// CancelRegionDownload 取消正在进行的下载；界面仍在显示下载中，直到下载协程返回。
func (m *Model) CancelRegionDownload() {
	if m.regionCancel != nil {
		m.regionCancel()
	}
}

// ImportRegionFile 让用户选择一份本地行政区划 JSON，校验通过后替换本机数据。
func (m *Model) ImportRegionFile(c *ui.Context) {
	if c == nil || m.regionPicking || m.regionDownloading {
		return
	}
	pick := m.PickRegionFile
	if pick == nil {
		return
	}
	path := regions.RegionDataPath()
	if path == "" {
		m.RegionData.Set(RegionDataState{Status: regionStatusFailed, Error: "未配置离线行政区划数据文件"})
		return
	}
	m.regionPicking = true
	go func() {
		src, err := pick()
		if err != nil {
			c.Post(func() {
				m.regionPicking = false
				m.RegionData.Set(RegionDataState{Status: regionStatusFailed, Error: "没能打开文件选择框：" + err.Error()})
			})
			return
		}
		if strings.TrimSpace(src) == "" {
			c.Post(func() { m.regionPicking = false })
			return
		}
		_, impErr := regions.ImportRegionData(src, path)
		var reloadErr error
		if impErr == nil {
			reloadErr = regions.ReloadRegionData()
		}
		c.Post(func() {
			m.regionPicking = false
			if impErr != nil {
				m.RegionData.Set(RegionDataState{Status: regionStatusFailed, Error: "导入失败：" + impErr.Error()})
				return
			}
			if reloadErr != nil {
				m.RegionData.Set(RegionDataState{Status: regionStatusFailed, Error: reloadErr.Error()})
				return
			}
			m.RegionData.Set(RegionDataState{Status: regionStatusReady})
			m.refreshRegionLabels()
		})
	}()
}

// refreshRegionLabels 在区划数据变成可用后重算当前照片的离线粗地名和地图簇，
// 不用重新读库。
func (m *Model) refreshRegionLabels() {
	items := append([]Item(nil), m.Items.Peek()...)
	AnnotateRegionLabels(items)
	m.Items.Set(items)
	m.MapPlaces.Set(buildMapPlaces(items))
	m.resetMapView()
}
