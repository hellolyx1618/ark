package store

import (
	"context"
	"database/sql"
	"testing"

	"ark/internal/testutil"
)

func TestImportTaskCRUD(t *testing.T) {
	st, err := Open(testutil.DBPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	task, err := st.CreateImportTask(ctx, ImportTask{
		ID:         "t1",
		Title:      "相册 2023",
		SourceKind: "manual",
		Paths:      []string{"/photos/a.jpg", "/photos/b.jpg"},
	}, []ImportTaskItem{{Path: "/photos/a.jpg"}, {Path: "/photos/b.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	if task.Total != 2 || task.Status != ImportTaskQueued || len(task.Paths) != 2 {
		t.Fatalf("新建任务初值不对：%+v", task)
	}
	items, err := st.ListImportTaskItems(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID == 0 || items[1].ID == items[0].ID || items[0].State != ImportItemPending {
		t.Fatalf("明应该是两条 pending：%+v", items)
	}

	items[0].State, items[0].Stage = ImportItemSucceeded, "store"
	items[1].State, items[1].Error = ImportItemFailed, "格式不支持"
	if err := st.SaveImportTaskItem(ctx, items[0]); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveImportTaskItem(ctx, items[1]); err != nil {
		t.Fatal(err)
	}
	task.Done, task.Success, task.Failed, task.Status = 2, 1, 1, ImportTaskPartial
	if err := st.SaveImportTask(ctx, task); err != nil {
		t.Fatal(err)
	}

	got, err := st.GetImportTask(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Done != 2 || got.Success != 1 || got.Failed != 1 || got.Status != ImportTaskPartial {
		t.Fatalf("进度没有落库：%+v", got)
	}
	if got.Percent() != 1 {
		t.Errorf("done=total 时进度应为 1，实际 %v", got.Percent())
	}

	retried, err := st.ResetFailedImportItems(ctx, "t1")
	if err != nil || retried != 1 {
		t.Fatalf("重置失败项应为 1 条，实际 %d, %v", retried, err)
	}
	items, err = st.ListImportTaskItems(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if items[1].State != ImportItemPending || items[1].RetryCount != 1 || items[1].Error != "" {
		t.Fatalf("重试项应回到 pending 并清空错误：%+v", items[1])
	}

	if err := st.HideImportTask(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	tasks, err := st.ListImportTasks(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("隐藏后的任务不应出现在列表里：%+v", tasks)
	}
}

func TestOpenMigratesImportSourceColumns(t *testing.T) {
	path := testutil.DBPath(t)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟旧库：已有 memory_items，但没有任务来源字段。
	if _, err := db.Exec(`CREATE TABLE memory_items (
		id INTEGER PRIMARY KEY, source_type TEXT NOT NULL, origin_path TEXT,
		ts_start TIMESTAMP, ts_end TIMESTAMP, latitude REAL, longitude REAL,
		place_name TEXT, caption TEXT, transcript TEXT, text_content TEXT,
		ocr_text TEXT, tags TEXT, caption_model TEXT,
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, col := range []string{"import_task_id", "import_item_id"} {
		var count int
		if err := st.db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('memory_items') WHERE name=?", col).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Errorf("旧库应补上列 %s，实际数量 %d", col, count)
		}
	}
}

func TestRecoverRunningImportTasks(t *testing.T) {
	st, err := Open(testutil.DBPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	task, err := st.CreateImportTask(ctx, ImportTask{ID: "t1", Title: "相册", Paths: []string{"/a.jpg"}},
		[]ImportTaskItem{{Path: "/a.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	task.Status = ImportTaskRunning
	task.CurrentPath = "/a.jpg"
	if err := st.SaveImportTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	items, err := st.ListImportTaskItems(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	items[0].State = ImportItemRunning
	if err := st.SaveImportTaskItem(ctx, items[0]); err != nil {
		t.Fatal(err)
	}

	if err := st.RecoverRunningImportTasks(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetImportTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	items, err = st.ListImportTaskItems(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != ImportTaskQueued || got.CurrentPath != "" || items[0].State != ImportItemPending {
		t.Fatalf("中断任务应恢复为排队：%+v, %+v", got, items[0])
	}
}
