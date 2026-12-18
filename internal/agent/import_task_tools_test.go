package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"ark/internal/model"
	"ark/internal/service"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
)

func importToolFixture(t *testing.T, fake *sidecartest.Fake) (*Tools, *testServices) {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc := newTestService(t, st, fake.Start(t))
	t.Cleanup(svc.Close)
	return NewTools(svc.PhotoService, svc.ImportService, svc.FileService, nil), svc
}

func importToolDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for i := 0; i < 2; i++ {
		path := filepath.Join(dir, "photo-"+string(rune('a'+i))+".jpg")
		if err := os.WriteFile(path, []byte("fake jpeg"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func waitServiceTask(t *testing.T, svc *testServices, id, status string) service.ImportTask {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < 1000; i++ {
		task, _, err := svc.GetImportTask(ctx, id)
		if err == nil && task.Status == status {
			return task
		}
		runtime.Gosched()
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("等待任务 %s 进入 %s 超时", id, status)
	return service.ImportTask{}
}

func TestImportTaskToolsCreateGetList(t *testing.T) {
	tools, svc := importToolFixture(t, &sidecartest.Fake{Caption: "海边日落"})
	ctx := context.Background()
	dir := importToolDir(t)
	raw, _ := json.Marshal(createImportTaskArgs{Paths: []string{dir}, Title: "相册"})

	created, err := tools.CreateImportTask(ctx, "session-1", "call-1", raw)
	if err != nil {
		t.Fatal(err)
	}
	if created.TaskID == "" || created.Message == "" {
		t.Fatalf("创建任务应返回 task_id 和说明：%+v", created)
	}
	done := waitServiceTask(t, svc, created.TaskID, model.ImportTaskSucceeded)

	getRaw, _ := json.Marshal(getImportTaskArgs{TaskID: created.TaskID})
	detail, err := tools.GetImportTask(ctx, getRaw)
	if err != nil {
		t.Fatal(err)
	}
	if detail.SourceKind != "agent" || detail.SourceRef != "session-1:call-1" || detail.Success != 2 {
		t.Fatalf("查询应带 Agent 来源和统计：%+v", detail)
	}
	if detail.Status != model.ImportTaskSucceeded || done.ID != created.TaskID {
		t.Fatalf("查询状态与等待结果不一致：%+v / %+v", detail, done)
	}

	listRaw, _ := json.Marshal(listImportTasksArgs{Limit: 10})
	listed, err := tools.ListImportTasks(ctx, listRaw)
	if err != nil || len(listed) != 1 || listed[0].TaskID != created.TaskID {
		t.Fatalf("列表应返回刚创建的任务：%+v, %v", listed, err)
	}
}

func TestImportTaskToolsCreateSinglePhoto(t *testing.T) {
	tools, svc := importToolFixture(t, &sidecartest.Fake{Caption: "海边日落"})
	ctx := context.Background()
	photo := filepath.Join(importToolDir(t), "photo-a.jpg")
	raw, _ := json.Marshal(createImportTaskArgs{Paths: []string{photo}})

	created, err := tools.CreateImportTask(ctx, "session-single", "call-single", raw)
	if err != nil {
		t.Fatal(err)
	}
	done := waitServiceTask(t, svc, created.TaskID, model.ImportTaskSucceeded)
	if done.Total != 1 || done.Done != 1 || done.Success != 1 || done.Failed != 0 {
		t.Fatalf("单张照片应创建只含 1 个文件的成功任务：%+v", done)
	}
	if done.Title != done.ID || done.SourceKind != "agent" || done.SourceRef != "session-single:call-single" {
		t.Fatalf("单张照片任务的标题与 Agent 来源不正确：%+v", done)
	}
}

func TestImportTaskToolsCancelAndRetry(t *testing.T) {
	started, release := make(chan string, 4), make(chan struct{})
	tools, svc := importToolFixture(t, &sidecartest.Fake{
		Caption: "海边日落", Started: started, Release: release,
	})
	ctx := context.Background()
	dir := importToolDir(t)
	raw, _ := json.Marshal(createImportTaskArgs{Paths: []string{dir}})

	first, err := tools.CreateImportTask(ctx, "session-2", "call-2", raw)
	if err != nil {
		t.Fatal(err)
	}
	second, err := tools.CreateImportTask(ctx, "session-2", "call-3", raw)
	if err != nil {
		t.Fatal(err)
	}
	<-started // 第一个任务占用 worker，第二个任务在排队

	cancelRaw, _ := json.Marshal(cancelImportTaskArgs{TaskID: second.TaskID})
	canceled, err := tools.CancelImportTask(ctx, cancelRaw)
	if err != nil || !canceled.OK || canceled.Status != model.ImportTaskCanceled {
		t.Fatalf("取消排队任务应成功：%+v, %v", canceled, err)
	}
	close(release)
	waitServiceTask(t, svc, first.TaskID, model.ImportTaskSucceeded)

	// 另一个 Service 用失败替身，验证 retry 工具只重跑失败项。
	failingTools, failingSvc := importToolFixture(t, &sidecartest.Fake{PhotoStatus: 422})
	failRaw, _ := json.Marshal(createImportTaskArgs{Paths: []string{dir}})
	failedTask, err := failingTools.CreateImportTask(ctx, "session-3", "call-4", failRaw)
	if err != nil {
		t.Fatal(err)
	}
	failed := waitServiceTask(t, failingSvc, failedTask.TaskID, model.ImportTaskFailed)
	if failed.Failed != 2 {
		t.Fatalf("应有两项失败：%+v", failed)
	}
	retryRaw, _ := json.Marshal(retryImportTaskArgs{TaskID: failedTask.TaskID})
	if _, err := failingTools.RetryImportTask(ctx, retryRaw); err != nil {
		t.Fatal(err)
	}
	_, items, err := failingSvc.GetImportTask(ctx, failedTask.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.RetryCount != 1 || item.State != model.ImportItemFailed && item.State != model.ImportItemPending && item.State != model.ImportItemRunning {
			t.Fatalf("重试应更新同一条失败明细：%+v", items)
		}
	}
}

func TestImportTaskToolsRejectBadArgs(t *testing.T) {
	tools, _ := importToolFixture(t, &sidecartest.Fake{Caption: "海边日落"})
	ctx := context.Background()
	if _, err := tools.CreateImportTask(ctx, "", "", json.RawMessage(`{"paths":[]}`)); err == nil {
		t.Error("空路径应返回 ErrInvalidArgs")
	}
	if _, err := tools.GetImportTask(ctx, json.RawMessage(`{}`)); err == nil {
		t.Error("缺少 task_id 应返回 ErrInvalidArgs")
	}
	if _, err := tools.RetryImportTask(ctx, json.RawMessage(`{"task_id":""}`)); err == nil {
		t.Error("重试缺少 task_id 应返回 ErrInvalidArgs")
	}
}
