package pipeline_test

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool/toolconfirmation"

	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/pipeline"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/testutil"
)

// TestImportPhotoWithRealSidecar 走通 M1 的最小链路：导入一张照片 → 生成一条记录
// （画面描述 + 向量）→ 用问句检索到它。
//
// 需要先安装依赖、下载模型并启动服务，再设置 ARK_E2E_SIDECAR=1 运行：
//
//	cd sidecar && ARK_MODELS_DIR=../models uv run ark-sidecar
//	ARK_E2E_SIDECAR=1 go test ./internal/pipeline -run TestImportPhotoWithRealSidecar
//
// 默认导入一张由程序生成的画（棕色小屋、红色太阳、绿色地面）。要换成自己的照片，
// 同时设置 ARK_E2E_PHOTO（照片路径）与 ARK_E2E_QUERY（用来找它的问句）。
func TestImportPhotoWithRealSidecar(t *testing.T) {
	if os.Getenv("ARK_E2E_SIDECAR") == "" {
		t.Skip("未设置 ARK_E2E_SIDECAR，跳过需要真实服务的测试")
	}
	photoPath, query := os.Getenv("ARK_E2E_PHOTO"), os.Getenv("ARK_E2E_QUERY")
	if photoPath == "" {
		photoPath = filepath.Join(t.TempDir(), "drawing.png")
		if err := writeDrawing(photoPath); err != nil {
			t.Fatal(err)
		}
		query = "一张画着棕色小屋、红色太阳和绿色地面的图"
	} else if query == "" {
		t.Fatal("设置了 ARK_E2E_PHOTO 时必须同时设置 ARK_E2E_QUERY（用来找这张照片的问句）")
	}

	ctx := context.Background()
	client := sidecar.NewClient(sidecar.DefaultPort)
	health, err := client.Health(ctx)
	if err != nil {
		t.Fatalf("本地服务不可用（是否已启动？）：%v", err)
	}
	if !health.EmbeddingLoaded {
		t.Fatal("本地服务已启动，但嵌入模型没有加载（是否已下载？）")
	}

	st, err := store.InitAt(testutil.DBPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// 先放几条无关的记忆，照片要能从中被检索出来。
	distractors := []string{
		"海边日落，两人并肩坐在礁石上，远处有帆船",
		"青岛栈桥上和妈妈的合影，一共二十四张",
		"深夜在办公室加班改方案，桌上放着咖啡",
		"本季度的财务报告已经归档",
	}
	vectors, err := client.Embed(ctx, distractors, sidecar.PriorityIndex)
	if err != nil {
		t.Fatalf("记忆描述向量化失败：%v", err)
	}
	for i, caption := range distractors {
		if _, err := st.Photos.AddPhoto(ctx, model.Photo{Caption: caption}, vectors[i]); err != nil {
			t.Fatalf("写入第 %d 条照片：%v", i, err)
		}
	}

	photo, err := pipeline.ProcessPhoto(ctx, st.Photos, client, pipeline.Photo{Path: photoPath})
	if err != nil {
		t.Fatalf("导入照片 %s：%v", photoPath, err)
	}
	t.Logf("生成的记忆：%+v", mustFind(t, st, photo.ID))

	tools := agenttools.NewTools(agenttools.ToolDeps{Photos: service.NewPhotoService(st.Photos, client, nil)})
	got, err := tools.SearchPhotos(pipelineToolContext{base: ctx}, agenttools.SearchPhotosArgs{Query: query})
	if err != nil {
		t.Fatalf("检索 %q：%v", query, err)
	}
	if len(got) == 0 {
		t.Fatal("应检索到至少一条足够相关的记忆")
	}
	if got[0].ID != photo.ID {
		t.Errorf("检索 %q：最相近的是 %q，期望导入的照片（描述：%q）",
			query, got[0].Caption, mustFind(t, st, photo.ID).Caption)
	}
}

// pipelineToolContext 让测试直接用 context.Context 调用工具方法。
type pipelineToolContext struct {
	adkagent.Context
	base context.Context
}

func (c pipelineToolContext) Deadline() (time.Time, bool) { return c.base.Deadline() }
func (c pipelineToolContext) Done() <-chan struct{}       { return c.base.Done() }
func (c pipelineToolContext) Err() error                  { return c.base.Err() }
func (c pipelineToolContext) Value(key any) any           { return c.base.Value(key) }

func (pipelineToolContext) SessionID() string      { return "" }
func (pipelineToolContext) FunctionCallID() string { return "" }
func (pipelineToolContext) ToolConfirmation() *toolconfirmation.ToolConfirmation {
	return nil
}
func (pipelineToolContext) RequestConfirmation(string, any) error { return nil }

// mustFind 按 ID 取回条目，取不到时让测试失败。
func mustFind(t *testing.T, st *store.Store, id int64) model.Photo {
	t.Helper()
	rows, err := st.Photos.SearchPhotos(context.Background(), sidecartest.Vector(0), 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range rows {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("没有取回条目 %d", id)
	return model.Photo{}
}

// writeDrawing 生成一张简单的画：浅蓝天空、绿色地面、红色圆形、棕色方块和三角形屋顶。
func writeDrawing(path string) error {
	const w, h = 800, 600
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	paint := func(c color.RGBA, inside func(x, y int) bool) {
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				if inside(x, y) {
					img.SetRGBA(x, y, c)
				}
			}
		}
	}
	sky := color.RGBA{235, 240, 248, 255}
	green := color.RGBA{90, 150, 90, 255}
	red := color.RGBA{220, 40, 40, 255}
	brown := color.RGBA{120, 90, 60, 255}
	roof := color.RGBA{150, 60, 40, 255}
	draw.Draw(img, img.Bounds(), &image.Uniform{sky}, image.Point{}, draw.Src)
	paint(green, func(x, y int) bool { return y >= 420 })
	paint(red, func(x, y int) bool {
		dx, dy := float64(x-400)/100, float64(y-250)/100
		return dx*dx+dy*dy <= 1
	})
	paint(brown, func(x, y int) bool { return x >= 80 && x <= 260 && y >= 220 && y <= 420 })
	paint(roof, func(x, y int) bool { return inTriangle(x, y) })

	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// inTriangle 判断点是否在屋顶三角形内：三个顶点依次是 (170,140)、(60,240)、(280,240)。
func inTriangle(x, y int) bool {
	fx, fy := float64(x), float64(y)
	a, b, c := [2]float64{170, 140}, [2]float64{60, 240}, [2]float64{280, 240}
	cross := func(p, q [2]float64) float64 {
		return (q[0]-p[0])*(fy-p[1]) - (q[1]-p[1])*(fx-p[0])
	}
	s1, s2, s3 := cross(a, b), cross(b, c), cross(c, a)
	neg := math.Signbit(s1) || math.Signbit(s2) || math.Signbit(s3)
	pos := !math.Signbit(s1) || !math.Signbit(s2) || !math.Signbit(s3)
	return !(neg && pos)
}
