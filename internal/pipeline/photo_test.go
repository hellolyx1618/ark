package pipeline_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/hellolyx1618/ark/internal/pipeline"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
)

func newStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestProcessPhotoStoresOneMemory(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	fake := &sidecartest.Fake{Caption: "青岛栈桥上和妈妈的合影", OCRText: "栈桥"}
	added, err := pipeline.ProcessPhoto(ctx, st.Photos, fake.Start(t), pipeline.Photo{Path: "/photos/a.jpg"})
	if err != nil {
		t.Fatalf("ProcessPhoto: %v", err)
	}
	if added.ID == 0 || added.Caption != "青岛栈桥上和妈妈的合影" {
		t.Errorf("应返回入库的条目（带 ID 与描述），实际 %+v", added)
	}

	// 用写入时的向量去检索，应取回同一张照片，各字段与本地服务返回的一致。
	got, err := st.Photos.SearchPhotos(ctx, sidecartest.Vector(3), 5)
	if err != nil || len(got) != 1 {
		t.Fatalf("检索应返回 1 条，实际 %+v, %v", got, err)
	}
	item := got[0]
	switch {
	case item.ID != added.ID:
		t.Errorf("条目 ID = %d，期望 %d", item.ID, added.ID)
	case item.OriginPath != "/photos/a.jpg":
		t.Errorf("来源不符：%+v", item)
	case item.Caption != "青岛栈桥上和妈妈的合影" || item.OCRText != "栈桥":
		t.Errorf("描述或照片内文字不符：%+v", item)
	case item.CaptionModel != "Qwen3-VL-4B-Instruct-4bit":
		t.Errorf("生成描述的模型 = %q", item.CaptionModel)
	}

	// 描述连同照片里的文字一起向量化，并且按建库优先级（不带查询指令）。
	calls := fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("应向量化一次，实际 %d 次", len(calls))
	}
	if call := calls[0]; call.Priority != sidecar.PriorityIndex || len(call.Texts) != 1 ||
		call.Texts[0] != "青岛栈桥上和妈妈的合影\n栈桥" {
		t.Errorf("向量化请求 = %+v", call)
	}
}

func TestProcessPhotoStoresFaceEmbeddings(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	face := sidecar.Face{Box: [4]int{1, 2, 3, 4}, Embedding: sidecartest.FaceVector(1)}
	fake := &sidecartest.Fake{Caption: "合影", Faces: []sidecar.Face{face}}
	added, err := pipeline.ProcessPhoto(ctx, st.Photos, fake.Start(t), pipeline.Photo{Path: "/photos/faces.jpg"})
	if err != nil {
		t.Fatalf("ProcessPhoto: %v", err)
	}
	faces, err := st.Photos.ListFaceEmbeddings(ctx)
	if err != nil || len(faces) != 1 || faces[0].PhotoID != added.ID {
		t.Fatalf("应保存 1 张人脸并关联新记忆：%+v, %v", faces, err)
	}
	if len(faces[0].Embedding) != sidecar.FaceEmbeddingDim || faces[0].Embedding[1] != 1 {
		t.Fatalf("人脸向量不符：%+v", faces[0])
	}
}

func TestProcessPhotoKeepsShootingInfo(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	takenAt := time.Date(2023, 7, 14, 18, 30, 0, 0, time.FixedZone("CST", 8*3600))
	lat, lng := 36.06, 120.32
	added, err := pipeline.ProcessPhoto(ctx, st.Photos, (&sidecartest.Fake{Caption: "青岛栈桥上和妈妈的合影"}).Start(t), pipeline.Photo{
		Path: "/photos/a.jpg", TakenAt: &takenAt, Latitude: &lat, Longitude: &lng, PlaceName: "青岛栈桥",
	})
	if err != nil {
		t.Fatalf("ProcessPhoto: %v", err)
	}
	got, err := st.Photos.SearchPhotos(ctx, sidecartest.Vector(3), 5)
	if err != nil || len(got) != 1 || got[0].ID != added.ID {
		t.Fatalf("检索应返回条目 %d，实际 %+v, %v", added.ID, got, err)
	}
	switch item := got[0]; {
	case item.TsStart == nil || !item.TsStart.Equal(takenAt):
		t.Errorf("拍摄时间不符：%v", item.TsStart)
	case item.Latitude == nil || *item.Latitude != lat || item.Longitude == nil || *item.Longitude != lng:
		t.Errorf("经纬度不符：%v %v", item.Latitude, item.Longitude)
	case item.PlaceName != "青岛栈桥":
		t.Errorf("地点 = %q", item.PlaceName)
	}
}

func TestProcessPhotoUsesSidecarShootingInfo(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	takenAt := time.Date(2023, 7, 14, 10, 30, 0, 0, time.UTC)
	lat, lng := 36.1, 120.32
	fake := &sidecartest.Fake{
		Caption: "青岛栈桥上和妈妈的合影", TakenAt: &takenAt, Latitude: &lat, Longitude: &lng,
	}
	added, err := pipeline.ProcessPhoto(ctx, st.Photos, fake.Start(t), pipeline.Photo{Path: "/photos/exif.jpg"})
	if err != nil {
		t.Fatalf("ProcessPhoto: %v", err)
	}
	got, err := st.Photos.SearchPhotos(ctx, sidecartest.Vector(3), 5)
	if err != nil || len(got) != 1 || got[0].ID != added.ID {
		t.Fatalf("检索应返回条目 %d，实际 %+v, %v", added.ID, got, err)
	}
	switch item := got[0]; {
	case item.TsStart == nil || !item.TsStart.Equal(takenAt):
		t.Errorf("EXIF 拍摄时间未回填：%v", item.TsStart)
	case item.Latitude == nil || *item.Latitude != lat || item.Longitude == nil || *item.Longitude != lng:
		t.Errorf("EXIF GPS 未回填：%v %v", item.Latitude, item.Longitude)
	}
}

func TestProcessPhotoWithoutShootingInfo(t *testing.T) {
	// 拍摄时间与位置可以为空：记忆照常入库，只是没有时间和地点。
	st := newStore(t)
	client := (&sidecartest.Fake{Caption: "海边日落"}).Start(t)

	added, err := pipeline.ProcessPhoto(context.Background(), st.Photos, client, pipeline.Photo{Path: "/photos/b.jpg"})
	if err != nil {
		t.Fatalf("ProcessPhoto: %v", err)
	}
	got, err := st.Photos.SearchPhotos(context.Background(), sidecartest.Vector(3), 5)
	if err != nil || len(got) != 1 || got[0].ID != added.ID {
		t.Fatalf("检索应返回新条目 %d，实际 %+v, %v", added.ID, got, err)
	}
	if got[0].TsStart != nil || got[0].Latitude != nil {
		t.Errorf("没有传入拍摄信息时，时间与位置应为空：%+v", got[0])
	}
}

func TestProcessPhotoFailuresLeaveNothingStored(t *testing.T) {
	cases := []struct {
		name string
		fake *sidecartest.Fake
		want error // errors.Is 的目标
	}{
		{"照片不存在", &sidecartest.Fake{PhotoStatus: http.StatusNotFound}, sidecar.ErrRejected},
		{"照片无法读取", &sidecartest.Fake{PhotoStatus: http.StatusUnprocessableEntity}, sidecar.ErrRejected},
		{"看图模型尚未下载", &sidecartest.Fake{PhotoStatus: http.StatusServiceUnavailable}, sidecar.ErrUnavailable},
		{"没有返回描述", &sidecartest.Fake{Caption: "  "}, nil},
		{"嵌入模型未就绪", &sidecartest.Fake{Caption: "海边日落", EmbedStatus: http.StatusServiceUnavailable}, sidecar.ErrUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := newStore(t)
			_, err := pipeline.ProcessPhoto(context.Background(), st.Photos, c.fake.Start(t), pipeline.Photo{Path: "/photos/a.jpg"})
			if err == nil {
				t.Fatal("应返回错误")
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Errorf("错误应为 %v，实际 %v", c.want, err)
			}
			if stored, err := st.Photos.SearchPhotos(context.Background(), sidecartest.Vector(3), 10); err != nil || len(stored) != 0 {
				t.Errorf("出错时不应写入任何记忆，实际 %+v, %v", stored, err)
			}
		})
	}
}

func TestProcessPhotoRejectsEmptyPath(t *testing.T) {
	st := newStore(t)
	// 不启动替身：路径为空时不应发出任何请求。
	if _, err := pipeline.ProcessPhoto(context.Background(), st.Photos, sidecar.NewClient(1), pipeline.Photo{}); !errors.Is(err, sidecar.ErrRejected) {
		t.Errorf("路径为空时应为 ErrRejected，实际 %v", err)
	}
}
