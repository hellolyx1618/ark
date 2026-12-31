package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/hellolyx1618/ark/internal/domain"
)

// TestImportTaskTimesAreUTCMillis 时间列都是整数毫秒：NULL 读回零值；
// 带时区的开始/结束时间回读为同一绝对时刻（UTC）。
func TestImportTaskTimesAreUTCMillis(t *testing.T) {
	st, err := InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	task, err := st.ImportTasks.CreateImportTask(ctx,
		domain.ImportTask{ID: "t-time", Title: "时间", Paths: []string{"/a.jpg"}},
		[]domain.ImportTaskItem{{Path: "/a.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	if task.CreatedAt.IsZero() || task.CreatedAt.Location() != time.UTC {
		t.Fatalf("CreatedAt 应为 UTC 时间，实际 %v", task.CreatedAt)
	}

	got, err := st.ImportTasks.GetImportTask(ctx, "t-time")
	if err != nil {
		t.Fatal(err)
	}
	if !got.CreatedAt.Equal(task.CreatedAt) || !got.UpdatedAt.Equal(task.UpdatedAt) {
		t.Fatalf("创建时间回读不一致：%+v / %+v", got, task)
	}
	if !got.StartedAt.IsZero() || !got.FinishedAt.IsZero() {
		t.Fatalf("未开始/未结束的任务时间应为零值，实际 %+v %+v", got.StartedAt, got.FinishedAt)
	}
	var createdType string
	if err := st.db.QueryRow(`SELECT typeof(created_at) FROM import_tasks WHERE id=?`, "t-time").Scan(&createdType); err != nil {
		t.Fatal(err)
	}
	if createdType != "integer" {
		t.Fatalf("created_at 应存为 INTEGER，实际 %q", createdType)
	}

	zone := time.FixedZone("UTC+8", 8*3600)
	started := time.Date(2026, 12, 19, 21, 30, 0, 123000000, zone)
	finished := started.Add(2 * time.Second)
	got.StartedAt, got.FinishedAt = started, finished
	if err := st.ImportTasks.SaveImportTask(ctx, got); err != nil {
		t.Fatal(err)
	}
	after, err := st.ImportTasks.GetImportTask(ctx, "t-time")
	if err != nil {
		t.Fatal(err)
	}
	if !after.StartedAt.Equal(started) || !after.FinishedAt.Equal(finished) {
		t.Fatalf("开始/结束时间回读应等于写入的绝对时刻，实际 %+v %+v", after.StartedAt, after.FinishedAt)
	}
	if after.StartedAt.Location() != time.UTC || after.FinishedAt.Location() != time.UTC {
		t.Fatalf("开始/结束时间回读应为 UTC，实际 %v %v", after.StartedAt.Location(), after.FinishedAt.Location())
	}
}

func TestImportTaskCRUD(t *testing.T) {
	st, err := InitAt(filepath.Join(t.TempDir(), "ark.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	task, err := st.ImportTasks.CreateImportTask(ctx, domain.ImportTask{
		ID:         "t1",
		Title:      "相册 2023",
		SourceKind: "manual",
		Paths:      []string{"/photos/a.jpg", "/photos/b.jpg"},
	}, []domain.ImportTaskItem{{Path: "/photos/a.jpg"}, {Path: "/photos/b.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	if task.Total != 2 || task.Status != domain.ImportTaskQueued || len(task.Paths) != 2 {
		t.Fatalf("新建任务初值不对：%+v", task)
	}
	items, err := st.ImportTasks.ListImportTaskItems(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID == 0 || items[1].ID == items[0].ID || items[0].State != domain.ImportItemPending {
		t.Fatalf("明应该是两条 pending：%+v", items)
	}

	items[0].State, items[0].Stage = domain.ImportItemSucceeded, "store"
	items[1].State, items[1].Error = domain.ImportItemFailed, "格式不支持"
	if err := st.ImportTasks.SaveImportTaskItem(ctx, items[0]); err != nil {
		t.Fatal(err)
	}
	if err := st.ImportTasks.SaveImportTaskItem(ctx, items[1]); err != nil {
		t.Fatal(err)
	}
	task.Done, task.Success, task.Failed, task.Status = 2, 1, 1, domain.ImportTaskPartial
	if err := st.ImportTasks.SaveImportTask(ctx, task); err != nil {
		t.Fatal(err)
	}

	got, err := st.ImportTasks.GetImportTask(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Done != 2 || got.Success != 1 || got.Failed != 1 || got.Status != domain.ImportTaskPartial {
		t.Fatalf("进度没有落库：%+v", got)
	}
	if got.Percent() != 1 {
		t.Errorf("done=total 时进度应为 1，实际 %v", got.Percent())
	}

	retried, err := st.ImportTasks.ResetFailedImportItems(ctx, "t1")
	if err != nil || retried != 1 {
		t.Fatalf("重置失败项应为 1 条，实际 %d, %v", retried, err)
	}
	items, err = st.ImportTasks.ListImportTaskItems(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if items[1].State != domain.ImportItemPending || items[1].RetryCount != 1 || items[1].Error != "" {
		t.Fatalf("重试项应回到 pending 并清空错误：%+v", items[1])
	}

	if err := st.ImportTasks.HideImportTask(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	tasks, err := st.ImportTasks.ListImportTasks(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("隐藏后的任务不应出现在列表里：%+v", tasks)
	}
}

func TestRecoverRunningImportTasks(t *testing.T) {
	st, err := InitAt(filepath.Join(t.TempDir(), "ark.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	task, err := st.ImportTasks.CreateImportTask(ctx, domain.ImportTask{ID: "t1", Title: "相册", Paths: []string{"/a.jpg"}},
		[]domain.ImportTaskItem{{Path: "/a.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	task.Status = domain.ImportTaskRunning
	task.CurrentPath = "/a.jpg"
	if err := st.ImportTasks.SaveImportTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	items, err := st.ImportTasks.ListImportTaskItems(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	items[0].State = domain.ImportItemRunning
	if err := st.ImportTasks.SaveImportTaskItem(ctx, items[0]); err != nil {
		t.Fatal(err)
	}

	if err := st.ImportTasks.RecoverRunningImportTasks(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := st.ImportTasks.GetImportTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	items, err = st.ImportTasks.ListImportTaskItems(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.ImportTaskQueued || got.CurrentPath != "" || items[0].State != domain.ImportItemPending {
		t.Fatalf("中断任务应恢复为排队：%+v, %+v", got, items[0])
	}
}
