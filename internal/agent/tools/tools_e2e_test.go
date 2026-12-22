package tools

import (
	"os"
	"testing"

	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/testutil"
)

// TestSearchPhotosWithRealSidecar 把 Go 侧与真实的 Python 服务连起来：
// 照片描述经 /embed 向量化后入库，用户的问句再经 /embed 变成查询向量做检索。
//
// 需要先安装依赖、下载模型并启动服务，再设置 ARK_E2E_SIDECAR=1 运行：
//
//	cd sidecar && ARK_MODELS_DIR=../models uv run ark-sidecar
//	ARK_E2E_SIDECAR=1 go test ./internal/agent -run TestSearchPhotosWithRealSidecar
func TestSearchPhotosWithRealSidecar(t *testing.T) {
	if os.Getenv("ARK_E2E_SIDECAR") == "" {
		t.Skip("未设置 ARK_E2E_SIDECAR，跳过需要真实服务的测试")
	}
	client := sidecar.NewClient(sidecar.DefaultPort)
	ctx := newTestToolContext("")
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

	captions := []string{
		"海边日落，两人并肩坐在礁石上，远处有帆船",
		"青岛栈桥上和妈妈的合影，一共二十四张",
		"深夜在办公室加班改方案，桌上放着咖啡",
		"本季度的财务报告已经归档",
	}
	vectors, err := client.Embed(ctx, captions, sidecar.PriorityIndex)
	if err != nil {
		t.Fatalf("记忆描述向量化失败：%v", err)
	}
	for i, caption := range captions {
		if _, err := st.Photos.AddPhoto(ctx, model.Photo{Caption: caption}, vectors[i]); err != nil {
			t.Fatalf("写入第 %d 条照片：%v", i, err)
		}
	}

	tools := NewTools(ToolDeps{Photos: service.NewPhotoService(st.Photos, client, nil)})
	for query, want := range map[string]string{
		"找找和妈妈的合照":   "青岛栈桥上和妈妈的合影，一共二十四张",
		"我在办公室熬夜的经历": "深夜在办公室加班改方案，桌上放着咖啡",
	} {
		got, err := tools.SearchPhotos(ctx, SearchPhotosArgs{Query: query})
		if err != nil {
			t.Fatalf("检索 %q：%v", query, err)
		}
		if len(got) == 0 {
			t.Fatalf("检索 %q 没有结果", query)
		}
		if got[0].Caption != want {
			t.Errorf("检索 %q：最相近的是 %q，期望 %q", query, got[0].Caption, want)
		}
	}

	got, err := tools.SearchPhotos(ctx, SearchPhotosArgs{Query: "hi"})
	if err != nil {
		t.Fatalf("检索弱相关问句：%v", err)
	}
	if len(got) != 0 {
		t.Errorf("问候语不应命中任何记忆，实际 %+v", got)
	}
}
