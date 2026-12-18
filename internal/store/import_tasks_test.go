package store

import (
	"context"
	"testing"

	"ark/internal/testutil"

	"ark/internal/model"
)

func TestImportTaskCRUD(t *testing.T) {
	st, err := InitAt(testutil.DBPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	task, err := st.ImportTasks.CreateImportTask(ctx, model.ImportTask{
		ID:         "t1",
		Title:      "相册 2023",
		SourceKind: "manual",
		Paths:      []string{"/photos/a.jpg", "/photos/b.jpg"},
	}, []model.ImportTaskItem{{Path: "/photos/a.jpg"}, {Path: "/photos/b.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	if task.Total != 2 || task.Status != model.ImportTaskQueued || len(task.Paths) != 2 {
		t.Fatalf("新建任务初值不对：%+v", task)
	}
	items, err := st.ImportTasks.ListImportTaskItems(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID == 0 || items[1].ID == items[0].ID || items[0].State != model.ImportItemPending {
		t.Fatalf("明应该是两条 pending：%+v", items)
	}

	items[0].State, items[0].Stage = model.ImportItemSucceeded, "store"
	items[1].State, items[1].Error = model.ImportItemFailed, "格式不支持"
	if err := st.ImportTasks.SaveImportTaskItem(ctx, items[0]); err != nil {
		t.Fatal(err)
	}
	if err := st.ImportTasks.SaveImportTaskItem(ctx, items[1]); err != nil {
		t.Fatal(err)
	}
	task.Done, task.Success, task.Failed, task.Status = 2, 1, 1, model.ImportTaskPartial
	if err := st.ImportTasks.SaveImportTask(ctx, task); err != nil {
		t.Fatal(err)
	}

	got, err := st.ImportTasks.GetImportTask(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Done != 2 || got.Success != 1 || got.Failed != 1 || got.Status != model.ImportTaskPartial {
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
	if items[1].State != model.ImportItemPending || items[1].RetryCount != 1 || items[1].Error != "" {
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
	st, err := InitAt(testutil.DBPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	task, err := st.ImportTasks.CreateImportTask(ctx, model.ImportTask{ID: "t1", Title: "相册", Paths: []string{"/a.jpg"}},
		[]model.ImportTaskItem{{Path: "/a.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	task.Status = model.ImportTaskRunning
	task.CurrentPath = "/a.jpg"
	if err := st.ImportTasks.SaveImportTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	items, err := st.ImportTasks.ListImportTaskItems(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	items[0].State = model.ImportItemRunning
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
	if got.Status != model.ImportTaskQueued || got.CurrentPath != "" || items[0].State != model.ImportItemPending {
		t.Fatalf("中断任务应恢复为排队：%+v, %+v", got, items[0])
	}
}
