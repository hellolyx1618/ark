package sidecar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// ErrNotImplemented 表示该能力在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark/sidecar: 尚未实现（当前为框架骨架）")

// ErrUnavailable 表示本地服务当前不可用（尚未就绪，或正处于重启窗口）。
// 调用方应向用户给出明确的等待提示，而不是静默超时。
var ErrUnavailable = errors.New("ark/sidecar: 本地服务暂不可用")

// FaceEmbeddingDim 是 insightface buffalo_l 的脸部向量维度。
const FaceEmbeddingDim = 512

// ErrRejected 表示本地服务拒绝了请求本身（如照片不存在、无法读取）。
// 这类错误重试也不会变好，调用方应把任务标记为失败，而不是排队重试。
var ErrRejected = errors.New("ark/sidecar: 本地服务拒绝了请求")

// Client 是本地服务的 HTTP 客户端。接口契约见 docs/design.md §9。
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// NewClient 创建指向 127.0.0.1:port 的客户端。
func NewClient(port int) *Client {
	return NewClientWithURL("http://127.0.0.1:"+strconv.Itoa(port), nil)
}

// NewClientWithURL 创建指向给定地址的客户端，主要供测试接到替身上。
// httpClient 为 nil 时使用一个只连回环地址、不走系统代理的客户端。
func NewClientWithURL(baseURL string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{
			// 本地回环地址不走系统代理；只连回环地址，不重试。
			Transport: &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext},
			// 建库写入可能一次提交很多文本，超时放宽到两分钟。
			Timeout: 2 * time.Minute,
		}
	}
	return &Client{baseURL: baseURL, httpClient: httpClient}
}

// Health 描述本地服务的存活与就绪状态，对应 GET /health。
type Health struct {
	Status          string `json:"status"` // ok | starting
	Role            string `json:"role"`
	EmbeddingLoaded bool   `json:"embedding_loaded"` // 嵌入模型是否已加载；为 false 时不能对话
}

// Health 探测本地服务。进程不可达或正在重启时返回包装了 ErrUnavailable 的错误。
func (c *Client) Health(ctx context.Context) (Health, error) {
	var h Health
	err := c.call(ctx, http.MethodGet, "/health", nil, &h)
	return h, err
}

// PID 返回 sidecar 进程号；Go 侧接管外部进程后据此在关闭时结束它。
func (c *Client) PID(ctx context.Context) (int, error) {
	var payload struct {
		PID int `json:"pid"`
	}
	err := c.call(ctx, http.MethodGet, "/pid", nil, &payload)
	return payload.PID, err
}

// MemoryStats 是 sidecar 进程的实时内存与累计 CPU 时间快照。
type MemoryStats struct {
	RSSBytes   int64   `json:"rss_bytes"`
	PeakBytes  int64   `json:"peak_bytes"`
	CPUSeconds float64 `json:"cpu_seconds"`
}

// MemoryStats 返回 sidecar 当前占用的内存、进程峰值和累计 CPU 秒数。
func (c *Client) MemoryStats(ctx context.Context) (MemoryStats, error) {
	var stats MemoryStats
	err := c.call(ctx, http.MethodGet, "/stats", nil, &stats)
	return stats, err
}

// embedRequest 与 embedResponse 对应 POST /embed 的请求体和响应体。
type embedRequest struct {
	Texts    []string      `json:"texts"`
	Priority EmbedPriority `json:"priority"`
}

type embedResponse struct {
	Vectors [][]float32 `json:"vectors"`
}

// Embed 把文本批量转向量（在线队列，毫秒级返回）。
// 查询用 PriorityQuery，建库写入用 PriorityIndex。返回的向量与 texts 一一对应。
// 嵌入模型尚未加载时返回包装了 ErrUnavailable 的错误。
func (c *Client) Embed(ctx context.Context, texts []string, priority EmbedPriority) ([][]float32, error) {
	if priority != PriorityQuery && priority != PriorityIndex {
		return nil, fmt.Errorf("ark/sidecar: 未知的优先级 %q", priority)
	}
	var resp embedResponse
	err := c.call(ctx, http.MethodPost, "/embed", embedRequest{Texts: texts, Priority: priority}, &resp)
	if err != nil {
		return nil, err
	}
	if len(resp.Vectors) != len(texts) {
		return nil, fmt.Errorf("ark/sidecar: 请求 %d 条文本，返回 %d 个向量", len(texts), len(resp.Vectors))
	}
	for i, v := range resp.Vectors {
		if len(v) == 0 {
			return nil, fmt.Errorf("ark/sidecar: 第 %d 个向量为空", i)
		}
	}
	return resp.Vectors, nil
}

// call 发出请求并把 2xx 响应解码到 out；其余状态码转成带说明的错误。
func (c *Client) call(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w：%v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return c.statusError(resp)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// statusError 把非 2xx 响应转成错误：503 视为服务不可用，501 视为尚未实现。
func (c *Client) statusError(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var payload struct {
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(data, &payload)
	detail := payload.Detail
	if detail == "" {
		detail = string(bytes.TrimSpace(data))
	}
	switch resp.StatusCode {
	case http.StatusServiceUnavailable:
		return fmt.Errorf("%w：%s", ErrUnavailable, detail)
	case http.StatusNotImplemented:
		return fmt.Errorf("%w：%s", ErrNotImplemented, detail)
	case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity:
		return fmt.Errorf("%w：%s", ErrRejected, detail)
	}
	return fmt.Errorf("ark/sidecar: %s %s 返回 %d：%s", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, detail)
}

// ProcessPhotoRequest 是 POST /process/photo 的请求体。
type ProcessPhotoRequest struct {
	Path   string `json:"path"`
	ItemID int64  `json:"item_id"`
}

// Face 是照片中识别出的一个人脸及其归属的人物簇。
type Face struct {
	ClusterID int64     `json:"cluster_id"`
	Box       [4]int    `json:"box"` // x, y, w, h
	Embedding []float32 `json:"embedding"`
}

// ProcessPhotoResult 是 POST /process/photo 的响应体。
type ProcessPhotoResult struct {
	Caption      string     `json:"caption"`
	Faces        []Face     `json:"faces"`
	OCRText      string     `json:"ocr_text"`
	CaptionModel string     `json:"caption_model"`
	TakenAt      *time.Time `json:"taken_at,omitempty"`
	Latitude     *float64   `json:"latitude,omitempty"`
	Longitude    *float64   `json:"longitude,omitempty"`
}

// ThumbRequest 是 POST /process/thumb 的请求体。
type ThumbRequest struct {
	Path    string `json:"path"`
	MaxSide int    `json:"max_side"`
}

// ProcessVideoRequest 是 POST /process/video 的请求体。
type ProcessVideoRequest struct {
	Path   string `json:"path"`
	ItemID int64  `json:"item_id"`
}

// FrameDesc 是一个关键帧的画面描述及其时间戳。
type FrameDesc struct {
	Ts      float64 `json:"ts"` // 秒
	Caption string  `json:"caption"`
}

// TranscriptSegment 是一段带时间戳的转写文本。
type TranscriptSegment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

// ProcessVideoResult 是 POST /process/video 的响应体。
type ProcessVideoResult struct {
	Frames     []FrameDesc         `json:"frames"`
	Transcript []TranscriptSegment `json:"transcript"`
}

// Thumb 让 sidecar 把本地照片解成 JPEG 缩略图。
// MyGo 的 ui.DecodeBitmap 只认 PNG/JPEG/GIF，HEIC 等格式要先经过这里转码。
func (c *Client) Thumb(ctx context.Context, req ThumbRequest) ([]byte, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/process/thumb", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w：%v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, c.statusError(resp)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

// ProcessPhoto 提交一张照片做全流程加工（离线队列），在加工完成后返回：
// 画面描述、识别出的人脸、照片内的文字，以及生成描述所用的模型名。
//
// 看图模型在第一次调用时才加载，所以首次调用会比之后慢几秒。
// 照片不存在或无法读取时返回包装了 ErrRejected 的错误；
// 看图模型尚未下载、或服务正在重启时返回包装了 ErrUnavailable 的错误。
func (c *Client) ProcessPhoto(ctx context.Context, req ProcessPhotoRequest) (ProcessPhotoResult, error) {
	var result ProcessPhotoResult
	err := c.call(ctx, http.MethodPost, "/process/photo", req, &result)
	return result, err
}

// ClusterFacesRequest 是 POST /cluster/faces 的请求体。
type ClusterFacesRequest struct {
	Embeddings [][]float32 `json:"embeddings"`
}

// ClusterFacesResponse 是 POST /cluster/faces 的响应体。
type ClusterFacesResponse struct {
	Clusters []int `json:"clusters"`
}

// ClusterFaces 把一组脸部向量交给本地服务聚类，返回每个向量对应的簇编号。
// 簇编号从 0 开始；空输入返回空结果，不会调用服务。
func (c *Client) ClusterFaces(ctx context.Context, embeddings [][]float32) ([]int, error) {
	if len(embeddings) == 0 {
		return nil, nil
	}
	for i, vector := range embeddings {
		if len(vector) != FaceEmbeddingDim {
			return nil, fmt.Errorf("ark/sidecar: 第 %d 个人脸向量应为 %d 维，实际 %d 维", i, FaceEmbeddingDim, len(vector))
		}
	}
	var resp ClusterFacesResponse
	if err := c.call(ctx, http.MethodPost, "/cluster/faces",
		ClusterFacesRequest{Embeddings: embeddings}, &resp); err != nil {
		return nil, err
	}
	if len(resp.Clusters) != len(embeddings) {
		return nil, fmt.Errorf("ark/sidecar: %d 张脸只返回 %d 个簇编号", len(embeddings), len(resp.Clusters))
	}
	return resp.Clusters, nil
}

// ProcessVideo 提交一段视频做全流程加工（离线队列）。
func (c *Client) ProcessVideo(ctx context.Context, req ProcessVideoRequest) (ProcessVideoResult, error) {
	return ProcessVideoResult{}, ErrNotImplemented
}

// ModelInfo 描述一个本地模型及其状态。
type ModelInfo struct {
	ID             string `json:"id"` // 如 Qwen3-VL-4B-Instruct-4bit
	Kind           string `json:"kind"`
	Label          string `json:"label"`
	Group          string `json:"group"`
	Default        bool   `json:"default"`
	Selectable     bool   `json:"selectable"`
	Enabled        bool   `json:"enabled"`
	Reason         string `json:"reason"`
	Loaded         bool   `json:"loaded"`
	Pinned         bool   `json:"pinned"`
	Downloaded     bool   `json:"downloaded"`
	DownloadStatus string `json:"download_status"`
	RuntimeStatus  string `json:"runtime_status"`
}

// DownloadJobAccepted 是 POST /models/download 的响应：任务已创建，尚未完成。
type DownloadJobAccepted struct {
	JobID   string `json:"job_id"`
	ModelID string `json:"model_id"`
	Status  string `json:"status"`
}

// DownloadJob 是一次下载任务的可轮询状态。
type DownloadJob struct {
	JobID           string `json:"job_id"`
	ModelID         string `json:"model_id"`
	Status          string `json:"status"` // downloading | downloaded | download_failed | download_cancelled
	Error           string `json:"error"`
	Progress        int    `json:"progress"`
	DownloadedBytes int64  `json:"downloaded_bytes"`
	TotalBytes      int64  `json:"total_bytes"`
}

// modelIDRequest 是 /models/download、/models/load、/models/unload 共用的请求体。
type modelIDRequest struct {
	ModelID string `json:"model_id"`
}

// ListModels 返回模型清单与状态。
func (c *Client) ListModels(ctx context.Context) ([]ModelInfo, error) {
	var models []ModelInfo
	if err := c.call(ctx, http.MethodGet, "/models", nil, &models); err != nil {
		return nil, err
	}
	return models, nil
}

// DownloadModel 创建下载任务，只返回 job_id；进度用 DownloadJob 轮询。
func (c *Client) DownloadModel(ctx context.Context, modelID string) (string, error) {
	var accepted DownloadJobAccepted
	if err := c.call(ctx, http.MethodPost, "/models/download", modelIDRequest{ModelID: modelID}, &accepted); err != nil {
		return "", err
	}
	return accepted.JobID, nil
}

// DownloadJob 返回一次下载任务的当前状态。
func (c *Client) DownloadJob(ctx context.Context, jobID string) (DownloadJob, error) {
	var job DownloadJob
	err := c.call(ctx, http.MethodGet, "/models/download/"+url.PathEscape(jobID), nil, &job)
	return job, err
}

// CancelDownload 取消一次下载；已完整下载的文件保留，可再次下载续传。
func (c *Client) CancelDownload(ctx context.Context, jobID string) (DownloadJob, error) {
	var job DownloadJob
	err := c.call(ctx, http.MethodPost, "/models/download/"+url.PathEscape(jobID)+"/cancel", nil, &job)
	return job, err
}

// LoadModel 按需加载一个模型。
func (c *Client) LoadModel(ctx context.Context, modelID string) error {
	return c.call(ctx, http.MethodPost, "/models/load", modelIDRequest{ModelID: modelID}, nil)
}

// UnloadModel 卸载一个按需模型并释放内存。
func (c *Client) UnloadModel(ctx context.Context, modelID string) error {
	return c.call(ctx, http.MethodPost, "/models/unload", modelIDRequest{ModelID: modelID}, nil)
}

// SwitchVLM 保留为旧接口；本方案固定 4B，不提供切换。
func (c *Client) SwitchVLM(ctx context.Context, modelID string) error { return ErrNotImplemented }
