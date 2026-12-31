// Package sidecartest 提供本地模型服务的替身，供上层包的测试使用。
//
// 替身实现 /health、/process/photo、/process/thumb、/embed 与 /cluster/faces，不依赖 Python、MLX 或模型文件：
// 它为任何照片返回同一段描述，为任何文本返回同一个向量。
package sidecartest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/sidecar"
)

// Fake 是替身的配置与记录。
//
//	PhotoStatus / EmbedStatus 为 0 表示成功；设为其他状态码时，对应的接口返回该状态码。
//	Started 不为 nil 时，每开始加工一张照片就往里发送它的路径。
//	Release 不为 nil 时，加工会停下来等它放行，用来观察"正在处理"的中间状态。
type Fake struct {
	Caption        string     // 加工成功时返回的画面描述
	OCRText        string     // 加工成功时返回的照片内文字
	TakenAt        *time.Time // 加工成功时返回的拍摄时间
	Latitude       *float64   // 加工成功时返回的 GPS 纬度
	Longitude      *float64   // 加工成功时返回的 GPS 经度
	PhotoStatus    int
	EmbedStatus    int
	EmbedVector    []float32                      // /embed 返回的向量；nil 时使用 Vector(3)
	Faces          []sidecar.Face                 // /process/photo 返回的人脸；nil 表示没有检测到人
	ClusterStatus  int                            // /cluster/faces 的状态码；0 表示成功
	Clusters       []int                          // /cluster/faces 返回的簇编号；nil 时所有脸归到第 0 簇
	HealthStatus   int                            // 0 表示服务正常；其他状态码表示服务不可用
	Models         []sidecar.ModelInfo            // /models 返回的模型清单
	ModelStatus    int                            // 0 表示 /models 正常；其他状态码返回该错误
	MemoryStats    sidecar.MemoryStats            // /stats 返回的内存快照；零值表示返回零值
	LoadedModels   []string                       // /models/load 收到过的模型 ID
	UnloadedModels []string                       // /models/unload 收到过的模型 ID
	LoadRelease    <-chan struct{}                // 不为 nil 时，/models/load 等到它关闭才返回，便于观察“启动中”
	UnloadRelease  <-chan struct{}                // 不为 nil 时，/models/unload 等到它关闭才返回，便于观察“停止中”
	DownloadJobs   map[string]sidecar.DownloadJob // /models/download/{job_id} 的任务表
	Started        chan<- string                  // 每开始加工一张照片时发送它的路径
	Checked        chan<- struct{}                // 每次被探测是否在运行（/health）时发送一个空值
	ThumbChecked   chan<- struct{}                // 每次生成缩略图（/process/thumb）成功时发送一个空值
	Release        <-chan struct{}                // 加工会停下来等它放行，用来观察"正在处理"的中间状态

	mu           sync.Mutex
	embedded     []Call
	clusterCalls [][][]float32
	jobSeq       int
	done         chan struct{} // Start 的清理阶段关闭，解除 handler 的阻塞等待
}

// Call 是替身收到的一次向量化请求。
type Call struct {
	Texts    []string              `json:"texts"`
	Priority sidecar.EmbedPriority `json:"priority"`
}

// Vector 返回第 i 维为 1、其余为 0 的向量；替身为所有文本返回 Vector(3)。
func Vector(i int) []float32 {
	v := make([]float32, domain.EmbeddingDim)
	v[i] = 1
	return v
}

// FaceVector 返回第 i 维为 1、其余为 0 的人脸向量。
func FaceVector(i int) []float32 {
	v := make([]float32, sidecar.FaceEmbeddingDim)
	v[i] = 1
	return v
}

// ClusterCalls 返回到目前为止收到的聚类请求。
func (f *Fake) ClusterCalls() [][][]float32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][][]float32(nil), f.clusterCalls...)
}

// Loads 返回到目前为止收到过加载请求的模型 ID。
func (f *Fake) Loads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.LoadedModels...)
}

// Unloads 返回到目前为止收到过卸载请求的模型 ID。
func (f *Fake) Unloads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.UnloadedModels...)
}

// Start 启动替身，并返回指向它的客户端。测试结束时替身自动关闭，
// 仍在等待 Release 或发送记录的请求会被解除阻塞，避免服务器关闭时挂起。
func (f *Fake) Start(t *testing.T) *sidecar.Client {
	t.Helper()
	done := make(chan struct{})
	f.done = done
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(func() {
		close(done)
		srv.Close()
	})
	return sidecar.NewClientWithURL(srv.URL, srv.Client())
}

// sendSignal 在向测试记录通道发送时同时监听测试结束，避免测试失败未读取时 handler 卡死。
func sendSignal[T any](ctx context.Context, done <-chan struct{}, ch chan<- T, value T) bool {
	select {
	case ch <- value:
		return true
	case <-ctx.Done():
		return false
	case <-done:
		return false
	}
}

// waitSignal 等待放行信号，同时监听测试结束，避免测试失败未关闭 Release 时 handler 卡死。
func waitSignal(ctx context.Context, done <-chan struct{}, ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		return false
	case <-done:
		return false
	}
}

// Calls 返回到目前为止收到的向量化请求。
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.embedded...)
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/health":
		if f.Checked != nil && !sendSignal(r.Context(), f.done, f.Checked, struct{}{}) {
			return
		}
		if f.HealthStatus != 0 {
			http.Error(w, `{"detail":"说明"}`, f.HealthStatus)
			return
		}
		_ = json.NewEncoder(w).Encode(sidecar.Health{Status: "ok", Role: "all", EmbeddingLoaded: true})
	case "/stats":
		f.mu.Lock()
		stats := f.MemoryStats
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(stats)
	case "/process/photo":
		var req sidecar.ProcessPhotoRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path == "" {
			http.Error(w, `{"detail":"请求体应为 {path, item_id}"}`, http.StatusBadRequest)
			return
		}
		if f.PhotoStatus != 0 {
			http.Error(w, `{"detail":"说明"}`, f.PhotoStatus)
			return
		}
		if f.Started != nil && !sendSignal(r.Context(), f.done, f.Started, req.Path) {
			return
		}
		if f.Release != nil && !waitSignal(r.Context(), f.done, f.Release) {
			return
		}
		_ = json.NewEncoder(w).Encode(sidecar.ProcessPhotoResult{
			Caption: f.Caption, OCRText: f.OCRText, CaptionModel: "Qwen3-VL-4B-Instruct-4bit",
			TakenAt: f.TakenAt, Latitude: f.Latitude, Longitude: f.Longitude, Faces: f.Faces,
		})
	case "/process/thumb":
		var req sidecar.ThumbRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path == "" {
			http.Error(w, `{"detail":"请求体应为 {path, max_side}"}`, http.StatusBadRequest)
			return
		}
		if f.PhotoStatus != 0 {
			http.Error(w, `{"detail":"说明"}`, f.PhotoStatus)
			return
		}
		side := req.MaxSide
		if side <= 0 || side > 2048 {
			side = 320
		}
		img := image.NewRGBA(image.Rect(0, 0, side, side))
		for y := 0; y < side; y++ {
			for x := 0; x < side; x++ {
				img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
			}
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, nil); err != nil {
			http.Error(w, `{"detail":"生成缩略图失败"}`, http.StatusInternalServerError)
			return
		}
		if f.ThumbChecked != nil && !sendSignal(r.Context(), f.done, f.ThumbChecked, struct{}{}) {
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(buf.Bytes())
	case "/cluster/faces":
		var req sidecar.ClusterFacesRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"detail":"请求体应为 {embeddings}"}`, http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.clusterCalls = append(f.clusterCalls, req.Embeddings)
		f.mu.Unlock()
		if f.ClusterStatus != 0 {
			http.Error(w, `{"detail":"说明"}`, f.ClusterStatus)
			return
		}
		clusters := f.Clusters
		if clusters == nil {
			clusters = make([]int, len(req.Embeddings))
		}
		_ = json.NewEncoder(w).Encode(sidecar.ClusterFacesResponse{Clusters: clusters})
	case "/embed":
		var call Call
		if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
			http.Error(w, `{"detail":"请求体应为 {texts, priority}"}`, http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.embedded = append(f.embedded, call)
		f.mu.Unlock()
		if f.EmbedStatus != 0 {
			http.Error(w, `{"detail":"说明"}`, f.EmbedStatus)
			return
		}
		vector := f.EmbedVector
		if vector == nil {
			vector = Vector(3)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"vectors": [][]float32{vector}})
	case "/models":
		if f.ModelStatus != 0 {
			http.Error(w, `{"detail":"模型清单不可用"}`, f.ModelStatus)
			return
		}
		f.mu.Lock()
		models := append([]sidecar.ModelInfo(nil), f.Models...)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(models)
	case "/models/download":
		var req struct {
			ModelID string `json:"model_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ModelID == "" {
			http.Error(w, `{"detail":"请求体应为 {model_id}"}`, http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.jobSeq++
		jobID := fmt.Sprintf("job-%d", f.jobSeq)
		if f.DownloadJobs == nil {
			f.DownloadJobs = make(map[string]sidecar.DownloadJob)
		}
		f.DownloadJobs[jobID] = sidecar.DownloadJob{JobID: jobID, ModelID: req.ModelID, Status: "downloading"}
		for i := range f.Models {
			if f.Models[i].ID == req.ModelID {
				f.Models[i].DownloadStatus = "downloading"
			}
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(sidecar.DownloadJobAccepted{JobID: jobID, ModelID: req.ModelID, Status: "downloading"})
	case "/models/load", "/models/unload":
		var req struct {
			ModelID string `json:"model_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ModelID == "" {
			http.Error(w, `{"detail":"请求体应为 {model_id}"}`, http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/models/load" && f.LoadRelease != nil && !waitSignal(r.Context(), f.done, f.LoadRelease) {
			return
		}
		if r.URL.Path == "/models/unload" && f.UnloadRelease != nil && !waitSignal(r.Context(), f.done, f.UnloadRelease) {
			return
		}
		f.mu.Lock()
		if r.URL.Path == "/models/load" {
			f.LoadedModels = append(f.LoadedModels, req.ModelID)
			for i := range f.Models {
				if f.Models[i].ID == req.ModelID {
					f.Models[i].Loaded = true
					if f.Models[i].RuntimeStatus == "unloaded" {
						f.Models[i].RuntimeStatus = "loaded"
					}
				}
			}
		} else {
			f.UnloadedModels = append(f.UnloadedModels, req.ModelID)
			for i := range f.Models {
				if f.Models[i].ID == req.ModelID {
					f.Models[i].Loaded = false
					if f.Models[i].RuntimeStatus != "unsupported" {
						f.Models[i].RuntimeStatus = "unloaded"
					}
				}
			}
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	default:
		if strings.HasPrefix(r.URL.Path, "/models/download/") && strings.HasSuffix(r.URL.Path, "/cancel") && r.Method == http.MethodPost {
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/models/download/"), "/cancel")
			f.mu.Lock()
			job, ok := f.DownloadJobs[id]
			if ok && job.Status == "downloading" {
				job.Status = "download_cancelled"
				job.Error = "下载已取消"
				f.DownloadJobs[id] = job
				for i := range f.Models {
					if f.Models[i].ID == job.ModelID {
						f.Models[i].DownloadStatus = "download_cancelled"
					}
				}
			}
			f.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(job)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/models/download/") {
			id := strings.TrimPrefix(r.URL.Path, "/models/download/")
			f.mu.Lock()
			job, ok := f.DownloadJobs[id]
			f.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(job)
			return
		}
		http.NotFound(w, r)
	}
}
