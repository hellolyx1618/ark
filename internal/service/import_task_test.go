package service_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
)

func taskPhotos(t *testing.T, count int) []string {
	t.Helper()
	dir := t.TempDir()
	paths := make([]string, 0, count)
	for i := 0; i < count; i++ {
		path := filepath.Join(dir, fmt.Sprintf("photo-%d.jpg", i))
		if err := os.WriteFile(path, []byte("fake jpeg"), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	return paths
}

func waitTaskStatus(t *testing.T, events <-chan service.ImportTaskEvent, taskID, status string) service.ImportTask {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.TaskID == taskID && ev.Task != nil && ev.Task.Status == status {
				return *ev.Task
			}
		case <-deadline:
			t.Fatalf("等待任务 %s 进入 %s 超时", taskID, status)
		}
	}
}

func newTaskService(t *testing.T, fake *sidecartest.Fake) (*testServices, *store.Store) {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc := mustService(t, st, fake.Start(t))
	t.Cleanup(svc.Close)
	return svc, st
}

func TestImportTaskRunsToCompletion(t *testing.T) {
	svc, _ := newTaskService(t, &sidecartest.Fake{Caption: "海边日落"})
	ctx := context.Background()
	events, unsubscribe, err := svc.SubscribeImportTask(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()

	task, err := svc.CreateImportTask(ctx, taskPhotos(t, 2), service.ImportSource{Kind: "manual"}, service.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if task.Title != task.ID {
		t.Errorf("任务标题应为任务ID：标题 %q，ID %q", task.Title, task.ID)
	}
	if !strings.HasPrefix(task.ID, "t_") || len(task.ID) > 16 {
		t.Errorf("任务ID应短且保留 t_ 前缀：%q", task.ID)
	}
	done := waitTaskStatus(t, events, task.ID, domain.ImportTaskSucceeded)
	if done.Total != 2 || done.Done != 2 || done.Success != 2 || done.Failed != 0 {
		t.Fatalf("任务应全部成功：%+v", done)
	}
	if svc.PhotoCount() != 2 {
		t.Fatalf("应有两张照片，实际 %d", svc.PhotoCount())
	}
	items, err := svc.ListPhotos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.ImportTaskID != task.ID || it.ImportItemID == 0 {
			t.Fatalf("记忆应记录来源任务与明细：%+v", it)
		}
	}
}

func TestImportTaskPauseResumeAndCancel(t *testing.T) {
	t.Run("pause then resume", func(t *testing.T) {
		started, release := make(chan string, 1), make(chan struct{})
		svc, _ := newTaskService(t, &sidecartest.Fake{Caption: "海边日落", Started: started, Release: release})
		ctx := context.Background()
		events, unsubscribe, _ := svc.SubscribeImportTask(ctx, "")
		defer unsubscribe()
		task, err := svc.CreateImportTask(ctx, taskPhotos(t, 1), service.ImportSource{Kind: "manual"}, service.ImportOptions{})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("等待第一张照片开始加工超时")
		}
		if err := svc.PauseImportTask(ctx, task.ID); err != nil {
			t.Fatal(err)
		}
		close(release)
		waitTaskStatus(t, events, task.ID, domain.ImportTaskPaused)
		if err := svc.ResumeImportTask(ctx, task.ID); err != nil {
			t.Fatal(err)
		}
		waitTaskStatus(t, events, task.ID, domain.ImportTaskSucceeded)
	})

	t.Run("cancel", func(t *testing.T) {
		started, release := make(chan string, 1), make(chan struct{})
		svc, _ := newTaskService(t, &sidecartest.Fake{Caption: "海边日落", Started: started, Release: release})
		ctx := context.Background()
		events, unsubscribe, _ := svc.SubscribeImportTask(ctx, "")
		defer unsubscribe()
		task, err := svc.CreateImportTask(ctx, taskPhotos(t, 2), service.ImportSource{Kind: "manual"}, service.ImportOptions{})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("等待第一张照片开始加工超时")
		}
		if err := svc.CancelImportTask(ctx, task.ID); err != nil {
			t.Fatal(err)
		}
		close(release)
		canceled := waitTaskStatus(t, events, task.ID, domain.ImportTaskCanceled)
		if canceled.CurrentPath != "" {
			t.Errorf("取消后不应再显示当前文件：%q", canceled.CurrentPath)
		}
		_, items, err := svc.GetImportTask(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if it.State == domain.ImportItemPending || it.State == domain.ImportItemRunning {
				t.Fatalf("取消后不应留下待处理明细：%+v", items)
			}
		}
	})
}

func TestImportTaskRetriesFailedItems(t *testing.T) {
	fake := &sidecartest.Fake{Caption: "海边日落", PhotoStatus: http.StatusUnprocessableEntity}
	svc, _ := newTaskService(t, fake)
	ctx := context.Background()
	events, unsubscribe, _ := svc.SubscribeImportTask(ctx, "")
	defer unsubscribe()
	task, err := svc.CreateImportTask(ctx, taskPhotos(t, 1), service.ImportSource{Kind: "manual"}, service.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	failed := waitTaskStatus(t, events, task.ID, domain.ImportTaskFailed)
	if failed.Failed != 1 || svc.PhotoCount() != 0 {
		t.Fatalf("失败任务不应入库：%+v", failed)
	}

	fake.PhotoStatus = 0
	if err := svc.RetryImportTask(ctx, task.ID, nil); err != nil {
		t.Fatal(err)
	}
	done := waitTaskStatus(t, events, task.ID, domain.ImportTaskSucceeded)
	if done.Success != 1 || done.Failed != 0 || svc.PhotoCount() != 1 {
		t.Fatalf("重试后应只入库一次：%+v, 记忆 %d", done, svc.PhotoCount())
	}
	_, items, err := svc.GetImportTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].RetryCount != 1 {
		t.Fatalf("重试应更新同一条明细的 retry_count：%+v", items)
	}
}

func TestImportTaskAgentSourceAndQueue(t *testing.T) {
	started, release := make(chan string, 4), make(chan struct{})
	svc, _ := newTaskService(t, &sidecartest.Fake{Caption: "海边日落", Started: started, Release: release})
	ctx := context.Background()
	events, unsubscribe, _ := svc.SubscribeImportTask(ctx, "")
	defer unsubscribe()

	first, err := svc.CreateImportTask(ctx, taskPhotos(t, 1), service.ImportSource{
		Kind: "agent", SessionID: "session-1", ToolCallID: "call-1",
	}, service.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if first.SourceKind != "agent" || first.SourceRef != "session-1:call-1" {
		t.Fatalf("Agent 来源没有落库：%+v", first)
	}
	second, err := svc.CreateImportTask(ctx, taskPhotos(t, 1), service.ImportSource{Kind: "manual"}, service.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	queued, _, err := svc.GetImportTask(ctx, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if queued.Status != domain.ImportTaskQueued {
		t.Fatalf("第二个任务应该排队，实际 %s", queued.Status)
	}

	<-started
	close(release)
	waitTaskStatus(t, events, first.ID, domain.ImportTaskSucceeded)
	waitTaskStatus(t, events, second.ID, domain.ImportTaskSucceeded)
}
