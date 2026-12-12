package sidecar

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// newTestClient 起一个假的本地服务，并返回指向它的客户端和收到的请求路径。
func newTestClient(t *testing.T, handler http.HandlerFunc) (*Client, *[]string) {
	t.Helper()
	paths := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*paths = append(*paths, r.Method+" "+r.URL.Path)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return &Client{baseURL: srv.URL, httpClient: srv.Client()}, paths
}

func writeJSON(t *testing.T, w http.ResponseWriter, status int, body any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		t.Fatal(err)
	}
}

func TestHealth(t *testing.T) {
	client, paths := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"status": "ok", "role": "all", "embedding_loaded": true})
	})
	h, err := client.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if h != (Health{Status: "ok", Role: "all", EmbeddingLoaded: true}) {
		t.Errorf("Health = %+v", h)
	}
	if !slices.Equal(*paths, []string{"GET /health"}) {
		t.Errorf("请求路径 = %v", *paths)
	}
}

func TestPID(t *testing.T) {
	client, paths := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"pid": 4321})
	})
	pid, err := client.PID(context.Background())
	if err != nil || pid != 4321 {
		t.Fatalf("PID = %d, %v", pid, err)
	}
	if !slices.Equal(*paths, []string{"GET /pid"}) {
		t.Errorf("请求路径 = %v", *paths)
	}
}

func TestMemoryStats(t *testing.T) {
	client, paths := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"rss_bytes": 1024, "peak_bytes": 2048, "cpu_seconds": 3.5})
	})
	stats, err := client.MemoryStats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats != (MemoryStats{RSSBytes: 1024, PeakBytes: 2048, CPUSeconds: 3.5}) {
		t.Errorf("MemoryStats = %+v", stats)
	}
	if !slices.Equal(*paths, []string{"GET /stats"}) {
		t.Errorf("请求路径 = %v", *paths)
	}
}

func TestEmbedSendsPriorityAndReturnsVectors(t *testing.T) {
	var got embedRequest
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		writeJSON(t, w, http.StatusOK, embedResponse{Vectors: [][]float32{{0.5, -0.25}, {0.1}}})
	})
	vectors, err := client.Embed(context.Background(), []string{"海边", "日落"}, PriorityIndex)
	if err != nil {
		t.Fatal(err)
	}
	if got.Priority != PriorityIndex || len(got.Texts) != 2 {
		t.Errorf("请求体 = %+v", got)
	}
	if len(vectors) != 2 || vectors[0][1] != -0.25 {
		t.Errorf("Embed = %v", vectors)
	}
}

func TestEmbedErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   any
		want   error // errors.Is 的目标；nil 表示只要求出错
	}{
		{"模型未就绪", http.StatusServiceUnavailable, map[string]string{"detail": "嵌入模型尚未就绪"}, ErrUnavailable},
		{"尚未实现", http.StatusNotImplemented, map[string]string{"detail": "照片加工 尚未实现"}, ErrNotImplemented},
		{"其他错误", http.StatusBadRequest, map[string]string{"detail": "未知的模型"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(t, w, c.status, c.body)
			})
			_, err := client.Embed(context.Background(), []string{"a"}, PriorityQuery)
			if err == nil {
				t.Fatal("应返回错误")
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Errorf("错误应为 %v，实际 %v", c.want, err)
			}
		})
	}

	t.Run("服务不可达", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		url := srv.URL
		srv.Close() // 立刻关掉，模拟 sidecar 尚未启动
		client := &Client{baseURL: url, httpClient: srv.Client()}
		if _, err := client.Health(context.Background()); !errors.Is(err, ErrUnavailable) {
			t.Errorf("不可达时应为 ErrUnavailable，实际 %v", err)
		}
	})

	t.Run("向量数量不符", func(t *testing.T) {
		client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(t, w, http.StatusOK, embedResponse{Vectors: [][]float32{{0.5}}})
		})
		if _, err := client.Embed(context.Background(), []string{"a", "b"}, PriorityQuery); err == nil {
			t.Error("请求两条文本只返回一个向量时应出错")
		}
	})
}

func TestClusterFaces(t *testing.T) {
	vector := func() []float32 {
		v := make([]float32, FaceEmbeddingDim)
		v[0] = 1
		return v
	}
	var got ClusterFacesRequest
	client, paths := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		writeJSON(t, w, http.StatusOK, ClusterFacesResponse{Clusters: []int{0, 1}})
	})
	clusters, err := client.ClusterFaces(context.Background(), [][]float32{vector(), vector()})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(clusters, []int{0, 1}) || len(got.Embeddings) != 2 {
		t.Errorf("ClusterFaces = %v, 请求 = %+v", clusters, got)
	}
	if !slices.Equal(*paths, []string{"POST /cluster/faces"}) {
		t.Errorf("请求路径 = %v", *paths)
	}
	if _, err := client.ClusterFaces(context.Background(), [][]float32{{1, 2}}); err == nil {
		t.Error("向量维度不符时应出错")
	}
}

func TestListModelsAndDownload(t *testing.T) {
	client, paths := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			writeJSON(t, w, http.StatusOK, []ModelInfo{{
				ID: "Qwen3-Embedding-0.6B-4bit-DWQ", Kind: "embedding", Pinned: true,
				DownloadStatus: "not_downloaded", RuntimeStatus: "unloaded",
			}})
		case "/models/download":
			var req modelIDRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ModelID != "Qwen3-Embedding-0.6B-4bit-DWQ" {
				t.Errorf("下载请求 = %+v, %v", req, err)
			}
			writeJSON(t, w, http.StatusOK, DownloadJobAccepted{JobID: "job-1", ModelID: req.ModelID, Status: "downloading"})
		case "/models/download/job-1/cancel":
			if r.Method != http.MethodPost {
				t.Errorf("取消下载方法 = %s", r.Method)
			}
			writeJSON(t, w, http.StatusOK, DownloadJob{JobID: "job-1", ModelID: "Qwen3-Embedding-0.6B-4bit-DWQ", Status: "download_cancelled", Error: "下载已取消"})
		case "/models/download/job-1":
			writeJSON(t, w, http.StatusOK, DownloadJob{JobID: "job-1", ModelID: "Qwen3-Embedding-0.6B-4bit-DWQ", Status: "downloaded"})
		case "/models/load", "/models/unload":
			var req modelIDRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ModelID == "" {
				t.Errorf("%s 请求 = %+v, %v", r.URL.Path, req, err)
			}
			writeJSON(t, w, http.StatusOK, map[string]bool{"ok": true})
		default:
			t.Errorf("意外的请求 %s", r.URL.Path)
		}
	})
	models, err := client.ListModels(context.Background())
	if err != nil || len(models) != 1 || !models[0].Pinned {
		t.Fatalf("ListModels = %+v, %v", models, err)
	}
	jobID, err := client.DownloadModel(context.Background(), "Qwen3-Embedding-0.6B-4bit-DWQ")
	if err != nil || jobID != "job-1" {
		t.Fatalf("DownloadModel = %q, %v", jobID, err)
	}
	job, err := client.DownloadJob(context.Background(), jobID)
	if err != nil || job.Status != "downloaded" {
		t.Fatalf("DownloadJob = %+v, %v", job, err)
	}
	cancelled, err := client.CancelDownload(context.Background(), jobID)
	if err != nil || cancelled.Status != "download_cancelled" || cancelled.Error != "下载已取消" {
		t.Fatalf("CancelDownload = %+v, %v", cancelled, err)
	}
	if err := client.LoadModel(context.Background(), "insightface"); err != nil {
		t.Fatalf("LoadModel: %v", err)
	}
	if err := client.UnloadModel(context.Background(), "insightface"); err != nil {
		t.Fatalf("UnloadModel: %v", err)
	}
	want := []string{
		"GET /models", "POST /models/download", "GET /models/download/job-1",
		"POST /models/download/job-1/cancel", "POST /models/load", "POST /models/unload",
	}
	if !slices.Equal(*paths, want) {
		t.Errorf("请求路径 = %v，期望 %v", *paths, want)
	}
}

func TestProcessPhoto(t *testing.T) {
	var got ProcessPhotoRequest
	client, paths := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		takenAt := time.Date(2023, 7, 14, 18, 30, 0, 0, time.FixedZone("CST", 8*3600))
		latitude, longitude := 36.1, 120.32
		writeJSON(t, w, http.StatusOK, ProcessPhotoResult{
			Caption: "海边日落", OCRText: "栈桥", CaptionModel: "Qwen3-VL-4B-Instruct-4bit",
			TakenAt: &takenAt, Latitude: &latitude, Longitude: &longitude,
		})
	})
	result, err := client.ProcessPhoto(context.Background(), ProcessPhotoRequest{Path: "/photos/a.jpg", ItemID: 7})
	if err != nil {
		t.Fatal(err)
	}
	if got != (ProcessPhotoRequest{Path: "/photos/a.jpg", ItemID: 7}) {
		t.Errorf("请求体 = %+v", got)
	}
	// Faces 是切片，不能直接比较；这里逐项核对。
	if result.Caption != "海边日落" || result.OCRText != "栈桥" ||
		result.CaptionModel != "Qwen3-VL-4B-Instruct-4bit" || len(result.Faces) != 0 ||
		result.TakenAt == nil || !result.TakenAt.Equal(time.Date(2023, 7, 14, 10, 30, 0, 0, time.UTC)) ||
		result.Latitude == nil || *result.Latitude != 36.1 ||
		result.Longitude == nil || *result.Longitude != 120.32 {
		t.Errorf("ProcessPhoto = %+v", result)
	}
	if !slices.Equal(*paths, []string{"POST /process/photo"}) {
		t.Errorf("请求路径 = %v", *paths)
	}
}

func TestThumb(t *testing.T) {
	var got ThumbRequest
	want := []byte{0xff, 0xd8, 0xff, 0xd9}
	client, paths := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(want)
	})
	data, err := client.Thumb(context.Background(), ThumbRequest{Path: "/photos/a.heic", MaxSide: 64})
	if err != nil {
		t.Fatal(err)
	}
	if got != (ThumbRequest{Path: "/photos/a.heic", MaxSide: 64}) {
		t.Errorf("请求体 = %+v", got)
	}
	if len(data) != len(want) {
		t.Fatalf("缩略图字节数 = %d，应为 %d", len(data), len(want))
	}
	for i := range want {
		if data[i] != want[i] {
			t.Fatalf("缩略图第 %d 字节 = %x，应为 %x", i, data[i], want[i])
		}
	}
	if !slices.Equal(*paths, []string{"POST /process/thumb"}) {
		t.Errorf("请求路径 = %v", *paths)
	}
}

func TestProcessPhotoErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		want   error
	}{
		{"照片不存在", http.StatusNotFound, ErrRejected},
		{"照片无法读取", http.StatusUnprocessableEntity, ErrRejected},
		{"看图模型尚未下载", http.StatusServiceUnavailable, ErrUnavailable},
		{"照片加工尚未实现", http.StatusNotImplemented, ErrNotImplemented},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(t, w, c.status, map[string]string{"detail": "说明"})
			})
			_, err := client.ProcessPhoto(context.Background(), ProcessPhotoRequest{Path: "/photos/a.jpg"})
			if !errors.Is(err, c.want) {
				t.Errorf("错误应为 %v，实际 %v", c.want, err)
			}
		})
	}
}
