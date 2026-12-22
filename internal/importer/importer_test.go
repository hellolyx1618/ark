package importer

import (
	"testing"
	"time"

	"github.com/hellolyx1618/ark/internal/service"
)

func TestFriendlyImportError(t *testing.T) {
	path := "/Users/example/Downloads/IMG_20230311_110425.jpg"
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "连接被拒绝",
			in:   `ark/pipeline: 加工照片 ` + path + `：ark/sidecar: 本地服务暂不可用：Post "http://127.0.0.1:8970/process/photo": dial tcp 127.0.0.1:8970: connect: connection refused`,
			want: "本地服务未启动，请在“设置 → 本地模型”启动后重试。",
		},
		{
			name: "模型未下载",
			in:   `ark/pipeline: 加工照片 ` + path + `：ark/sidecar: 本地服务暂不可用：看图模型尚未下载：权重缺失`,
			want: "本地服务缺少所需模型，请在“设置 → 本地模型”下载后重试。",
		},
		{
			name: "模型未就绪",
			in:   `ark/pipeline: 加工照片 ` + path + `：ark/sidecar: 本地服务暂不可用：嵌入模型尚未就绪`,
			want: "本地服务还在准备模型，请稍后重试。",
		},
		{
			name: "请求被拒绝",
			in:   `ark/pipeline: 加工照片 ` + path + `：ark/sidecar: 本地服务拒绝了请求：照片不存在`,
			want: "照片不存在",
		},
		{
			name: "其他错误",
			in:   `ark/pipeline: 加工照片 ` + path + `：本地服务没有返回画面描述`,
			want: "本地服务没有返回画面描述",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := friendly(tc.in, path); got != tc.want {
				t.Errorf("friendly() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStageLocalization(t *testing.T) {
	cases := []struct {
		state, stage, want string
	}{
		{service.StoreItemRunning, "scan", "读取画面描述"},
		{service.StoreItemSucceeded, "store", "写入媒体库"},
		{service.StoreItemSkipped, "store", "照片已在媒体库中，已跳过"},
		{service.StoreItemCanceled, "", "已取消，不会继续处理"},
		{service.StoreItemPending, "", "等待处理"},
		{service.StoreItemRunning, "", "处理中"},
	}
	for _, tc := range cases {
		got := itemDetailLabel(service.ImportTaskItem{State: tc.state, Stage: tc.stage})
		if got != tc.want {
			t.Errorf("itemDetailLabel(%s, %s) = %q，想要 %q", tc.state, tc.stage, got, tc.want)
		}
	}
}

func TestGroupImportTasksByDate(t *testing.T) {
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 22, 18, 0, 0, time.Local)
	yesterday := today.AddDate(0, 0, -1)
	tasks := []service.ImportTask{
		{ID: "a", Title: "a", CreatedAt: today, Total: 2, Status: service.StoreTaskSucceeded},
		{ID: "b", Title: "b", CreatedAt: today.Add(time.Minute), Total: 1, Status: service.StoreTaskSucceeded},
		{ID: "c", Title: "c", CreatedAt: yesterday, Total: 1, Status: service.StoreTaskSucceeded},
	}
	groups := groupImportTasks(tasks)
	if len(groups) != 2 || len(groups[0].Tasks) != 2 || len(groups[1].Tasks) != 1 {
		t.Fatalf("按日期分组不对：%+v", groups)
	}
	if groups[0].Label != today.Format("1月2日") || groups[1].Label != yesterday.Format("1月2日") {
		t.Fatalf("日期分组标签不对：%q / %q", groups[0].Label, groups[1].Label)
	}
	if got, want := taskListTitle(tasks[0]), today.Format("15:04")+" 导入 · 2 张照片"; got != want {
		t.Errorf("分组后的任务卡标题应为时间 + 张数：%q，想要 %q", got, want)
	}
}
