package service_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
)

func TestImportPathsCopiesEphemeralOriginals(t *testing.T) {
	svc, _ := newService(t, &sidecartest.Fake{Caption: "海边日落"})
	dstDir := filepath.Join(t.TempDir(), "originals")
	svc.PhotoService.SetOriginalsDir(dstDir)
	src := filepath.Join(t.TempDir(), "IMG_0001.jpeg")
	if err := os.WriteFile(src, []byte("source bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportPaths(context.Background(), []string{src}, nil); err != nil {
		t.Fatalf("ImportPaths: %v", err)
	}
	photos, err := svc.ListPhotos(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(photos) != 1 {
		t.Fatalf("应导入 1 张照片，实际 %d", len(photos))
	}
	stored := photos[0].OriginPath
	if !strings.HasPrefix(stored, dstDir+string(os.PathSeparator)) {
		t.Fatalf("临时来源应写入原件目录：%q", stored)
	}
	data, err := os.ReadFile(stored)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "source bytes" {
		t.Fatalf("复制内容不对：%q", data)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("不应移动或删除原件：%v", err)
	}
}

func TestImportPathsRejectsEphemeralWithoutOriginalsDir(t *testing.T) {
	svc, _ := newService(t, &sidecartest.Fake{Caption: "海边日落"})
	svc.PhotoService.SetOriginalsDir("")
	src := filepath.Join(t.TempDir(), "IMG_0001.jpeg")
	if err := os.WriteFile(src, []byte("source bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	var got []service.ImportProgressPayload
	if err := svc.ImportPaths(context.Background(), []string{src}, func(p service.ImportProgressPayload) {
		got = append(got, p)
	}); err != nil {
		t.Fatalf("ImportPaths: %v", err)
	}
	if len(got) != 1 || got[0].State != service.ImportFailed || !strings.Contains(got[0].Error, service.ErrOriginalsDirMissing.Error()) {
		t.Fatalf("未配置原件目录时临时来源应失败：%+v", got)
	}
	if n := svc.PhotoCount(); n != 0 {
		t.Fatalf("失败时不应写入照片：%d", n)
	}
}

func TestImportTaskCopiesEphemeralOriginals(t *testing.T) {
	svc, _ := newTaskService(t, &sidecartest.Fake{Caption: "海边日落"})
	dstDir := filepath.Join(t.TempDir(), "originals")
	svc.PhotoService.SetOriginalsDir(dstDir)
	src := taskPhotos(t, 1)[0]
	ctx := context.Background()
	events, unsubscribe, err := svc.SubscribeImportTask(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	task, err := svc.CreateImportTask(ctx, []string{src}, service.ImportSource{Kind: "manual"}, service.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitTaskStatus(t, events, task.ID, domain.ImportTaskSucceeded)
	_, items, err := svc.GetImportTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || !strings.HasPrefix(items[0].Path, dstDir+string(os.PathSeparator)) {
		t.Fatalf("任务明细应改为持久原件路径：%+v", items)
	}
	if _, err := os.Stat(items[0].Path); err != nil {
		t.Fatalf("复制后的原件应存在：%v", err)
	}
	photos, err := svc.ListPhotos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(photos) != 1 || photos[0].OriginPath != items[0].Path {
		t.Fatalf("入库照片应引用复制后的原件：%+v / %+v", photos, items)
	}
}
