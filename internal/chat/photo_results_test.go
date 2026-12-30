package chat

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"

	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func addPhotoResultActivity(t *testing.T, turn *Turn, id string, hits []agenttools.PhotoHit) *ActivityState {
	t.Helper()
	rt := newTurnRuntime(turn)
	step := groupStep(turn, rt, StepTools, "tools-"+id, "执行过程")
	act := NewActivity(id, agenttools.ToolQueryPhotosByContent)
	act.Name = toolDisplayName(agenttools.ToolQueryPhotosByContent)
	encoded, err := json.Marshal(hits)
	if err != nil {
		t.Fatal(err)
	}
	act.Result.Set(`{"result":` + string(encoded) + `}`)
	act.Photos.Set(hits)
	act.Status.Set(ActivityCompleted)
	appendActivity(rt, step, act)
	return act
}

func photoSidebarIsOpen(m *Model) bool {
	return m.sidebarOpen.Peek() && m.sidebarActiveTab() == sidebarTabPhotos
}

func TestPhotoResultsSectionWidthFitsShownCards(t *testing.T) {
	if got, want := photoResultsSectionMaxWidth(3), float32(446); got != want {
		t.Fatalf("三张卡片时照片区域宽度 = %v，期望 %v", got, want)
	}
	if got, want := photoResultsSectionMaxWidth(4), float32(591); got != want {
		t.Fatalf("四张卡片时照片区域宽度 = %v，期望 %v", got, want)
	}
	if got, want := photoResultsSectionMaxWidth(1), float32(156); got != want {
		t.Fatalf("一张卡片时照片区域宽度 = %v，期望 %v", got, want)
	}
}

func TestPhotoResultVisibleCountFitsWidth(t *testing.T) {
	cases := []struct {
		available float32
		total     int
		want      int
	}{
		{0, 8, 1},
		{320, 8, 2},
		{591, 8, 4},
		{1036, 8, 7},
		{800, 3, 3},
		{800, 0, 0},
	}
	for _, tc := range cases {
		if got := photoResultVisibleCount(tc.available, tc.total); got != tc.want {
			t.Errorf("photoResultVisibleCount(%v, %d) = %d，期望 %d", tc.available, tc.total, got, tc.want)
		}
	}
}

func TestToolResultStoresPhotoHits(t *testing.T) {
	turn := NewTurn("t1", "找海边照片")
	rt := newTurnRuntime(turn)
	applyTurnEvent(turn, rt, events.NewToolCallStartEvent("call-1", agenttools.ToolQueryPhotosByContent))
	applyTurnEvent(turn, rt, events.NewToolCallResultEvent("tool-msg-1", "call-1", `{"result":[`+
		`{"id":7,"caption":"海边日落","placeName":"青岛","tsStart":"2026-12-10 01:40","people":["人物甲"],"originPath":"/photos/7.jpg"},`+
		`{"id":9,"caption":"栈桥","tsStart":"2026-12-10 02:10","originPath":"/photos/9.jpg"}]}`))

	steps := turn.Steps.Peek()
	if len(steps) != 1 || len(steps[0].Activities.Peek()) != 1 {
		t.Fatalf("工具事件应生成一个步骤和活动：%+v", steps)
	}
	act := steps[0].Activities.Peek()[0]
	hits := act.Photos.Peek()
	if len(hits) != 2 || hits[0].ID != 7 || hits[0].Caption != "海边日落" ||
		hits[0].PlaceName != "青岛" || hits[0].TsStart != "2026-12-10 01:40" ||
		len(hits[0].People) != 1 || hits[0].People[0] != "人物甲" || hits[0].OriginPath != "/photos/7.jpg" {
		t.Fatalf("照片命中未完整进入活动模型：%+v", hits)
	}
	if got := presentToolRow(act.Action, act.Args.Peek(), act.Result.Peek()).Outcome; got != "找到 2 张照片" {
		t.Fatalf("工具行摘要 = %q，期望 %q", got, "找到 2 张照片")
	}
}

func TestTurnPhotoHitsDeduplicateAcrossCalls(t *testing.T) {
	first := agenttools.PhotoHit{ID: 7, Caption: "海边日落"}
	second := agenttools.PhotoHit{ID: 9, Caption: "栈桥"}
	turn := NewTurn("t1", "找两张照片")
	addPhotoResultActivity(t, turn, "call-1", []agenttools.PhotoHit{first, second})
	addPhotoResultActivity(t, turn, "call-2", []agenttools.PhotoHit{first})

	hits := turnPhotoHits(turn)
	if len(hits) != 2 || hits[0].ID != 7 || hits[1].ID != 9 {
		t.Fatalf("重复命中的照片应按 ID 合并：%+v", hits)
	}
}

func TestTurnPhotoResultsOpenSidebarDetail(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s := m.Current()
	first := agenttools.PhotoHit{
		ID: 7, Caption: "海边日落", TsStart: "2026-12-10 01:40", PlaceName: "青岛",
		People: []string{"人物甲", "人物乙"},
	}
	second := agenttools.PhotoHit{ID: 9, Caption: "红墙金瓦", TsStart: "2026-12-10 02:10", PlaceName: "北京"}
	turn := NewTurn("t1", "我的结婚照")
	addPhotoResultActivity(t, turn, "call-1", []agenttools.PhotoHit{first, second})
	turn.Final.Set("找到了两张照片。")
	turn.Status.Set(TurnCompleted)
	s.Turns.Set([]*Turn{turn})
	m.Sessions.Set([]*Session{s})

	tt := ui.NewTesterWith(mountChat(m), 1100, 800, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	// 首帧量出正文列宽后照片数量才会自适应完成，再等一帧让布局稳定。
	tt.Frame()

	if m.sidebarOpen.Peek() {
		t.Fatal("照片结果侧栏默认应关闭")
	}
	for _, text := range []string{"找到的照片", "2 张", "海边日落", "红墙金瓦"} {
		if !tt.HasText(text) {
			t.Fatalf("主对话照片结果应显示 %q，当前文本：%v", text, tt.Texts())
		}
	}
	if _, ok := tt.Find("侧栏页签栏"); ok {
		t.Fatal("侧栏关闭时不应显示侧栏页签栏")
	}

	if err := tt.Click("主对话照片：海边日落"); err != nil {
		t.Fatalf("点击主对话缩略图：%v", err)
	}
	tt.Frame()
	if !photoSidebarIsOpen(m) || m.photoSelectedID.Peek() != 7 {
		t.Fatalf("点击缩略图应打开照片页签详情：open=%v tab=%v selected=%d",
			m.sidebarOpen.Peek(), m.sidebarTab.Peek(), m.photoSelectedID.Peek())
	}
	if _, ok := tt.Find("照片详情大图"); !ok {
		t.Fatal("侧栏详情应显示大图")
	}
	if !tt.HasText("人物甲、人物乙") || !tt.HasText("青岛") {
		t.Fatalf("侧栏详情应显示人物和地点：%v", tt.Texts())
	}

	if err := tt.Click("返回照片结果"); err != nil {
		t.Fatalf("返回照片列表：%v", err)
	}
	tt.Frame()
	if m.photoSelectedID.Peek() != 0 {
		t.Fatalf("返回后应回到结果列表，selected=%d", m.photoSelectedID.Peek())
	}
	if _, ok := tt.Find("侧栏照片：红墙金瓦"); !ok {
		t.Fatal("侧栏应显示这一轮的全部照片")
	}
	if err := tt.Click("侧栏照片：红墙金瓦"); err != nil {
		t.Fatalf("点击侧栏结果：%v", err)
	}
	tt.Frame()
	if m.photoSelectedID.Peek() != 9 {
		t.Fatalf("点击侧栏结果应切到对应详情，selected=%d", m.photoSelectedID.Peek())
	}

	if _, ok := tt.Find("侧栏页签栏"); !ok {
		t.Fatal("照片结果应与生成物共用侧栏页签栏")
	}
	if !tt.HasText("照片结果 · 2 张") {
		t.Fatalf("侧栏页签应显示照片结果与数量：%v", tt.Texts())
	}

	if err := tt.Click("收起侧栏"); err != nil {
		t.Fatalf("收起照片结果：%v", err)
	}
	tt.Frame()
	if m.sidebarOpen.Peek() {
		t.Fatal("收起后侧栏状态应为关闭")
	}
	if _, ok := tt.Find("侧栏页签栏"); ok {
		t.Fatal("收起后不应显示侧栏页签栏")
	}
	if err := tt.Click("打开侧栏"); err != nil {
		t.Fatalf("重新打开侧栏：%v", err)
	}
	tt.Frame()
	if !photoSidebarIsOpen(m) || m.photoSelectedID.Peek() != 9 {
		t.Fatalf("重新打开应保留照片页签与选中照片：open=%v tab=%v selected=%d",
			m.sidebarOpen.Peek(), m.sidebarTab.Peek(), m.photoSelectedID.Peek())
	}
	if _, ok := tt.Find("照片详情大图"); !ok {
		t.Fatal("重新打开后应继续显示选中的照片详情")
	}
	if err := tt.Click("返回照片结果"); err != nil {
		t.Fatalf("重新打开后返回列表：%v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("侧栏照片：海边日落"); !ok {
		t.Fatal("返回后应显示结果列表")
	}
	uitest.CheckClean(t, tt)
}

func TestPhotoResultsAppearAfterBodyAndBeforeFiles(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s := m.Current()
	turn := NewTurn("t1", "找照片并写文件")
	addPhotoResultActivity(t, turn, "call-1", []agenttools.PhotoHit{{ID: 7, Caption: "海边日落"}})
	file := fileSidebarTestFile("file-a", "note.md", "/tmp/note.md", "内容")
	s.Files.Set([]*GeneratedFile{file})
	turn.FileIDs.Set([]string{file.ID})
	turn.Final.Set("正文内容")
	s.Turns.Set([]*Turn{turn})
	m.Sessions.Set([]*Session{s})

	tt := ui.NewTesterWith(mountChat(m), 1100, 800, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	// 这一轮还在运行，即使正文已经出现，照片区和文件区也不能提前出现。
	if tt.HasText("找到的照片") {
		t.Fatal("生成中不应提前显示照片区")
	}
	if _, ok := tt.Find("照片分割线"); ok {
		t.Fatal("生成中不应显示照片分割线")
	}
	if _, ok := tt.Find("交付文件卡片：note.md"); ok {
		t.Fatal("生成中不应提前显示交付文件")
	}

	turn.Status.Set(TurnCompleted)
	tt.Frame()
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("正文内容") })

	body, ok := tt.Find("正文内容")
	if !ok {
		t.Fatal("找不到正文")
	}
	photo, ok := tt.Find("照片结果标题")
	if !ok {
		t.Fatal("这一轮结束后应显示照片区")
	}
	photoDivider, ok := tt.Find("照片分割线")
	if !ok {
		t.Fatal("正文和照片区之间应有分割线")
	}
	divider, ok := tt.Find("交付文件分割线")
	if !ok {
		t.Fatal("照片区下方应有交付文件分割线")
	}
	card, ok := tt.Find("交付文件卡片：note.md")
	if !ok {
		t.Fatal("交付文件应显示在分割线下方")
	}
	if body.Y+body.H > photo.Y {
		t.Errorf("照片区应在正文后面：正文 %v，照片区 %v", body, photo)
	}
	if photoDivider.Y < body.Y+body.H || photoDivider.Y+photoDivider.H > photo.Y {
		t.Errorf("照片分割线应在正文和照片区之间：正文 %v，分割线 %v，照片区 %v", body, photoDivider, photo)
	}
	if photo.Y+photo.H > divider.Y {
		t.Errorf("分割线应在照片区下面：照片区 %v，分割线 %v", photo, divider)
	}
	if divider.Y+divider.H > card.Y {
		t.Errorf("交付文件应在分割线下面：分割线 %v，文件 %v", divider, card)
	}
	uitest.CheckClean(t, tt)
}

func TestViewAllPhotosOpensSidebarGrid(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s := m.Current()
	turn := NewTurn("t1", "找照片")
	var hits []agenttools.PhotoHit
	for i := 1; i <= 8; i++ {
		hits = append(hits, agenttools.PhotoHit{ID: int64(i), Caption: "照片描述 " + strconv.Itoa(i)})
	}
	addPhotoResultActivity(t, turn, "call-1", hits)
	turn.Status.Set(TurnCompleted)
	s.Turns.Set([]*Turn{turn})
	m.Sessions.Set([]*Session{s})

	// 正文左留白加宽到 48 像素后，用 1136 像素窗口保持「放得下 7 张、放不下 8 张」的边界。
	tt := ui.NewTesterWith(mountChat(m), 1136, 800, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	card, ok := tt.Find("主对话照片：照片描述 1")
	if !ok {
		t.Fatal("主对话应显示第一张照片")
	}
	if card.W > 140 {
		t.Fatalf("主对话照片卡片宽 %v，应保持紧凑（最多 140）", card.W)
	}

	if _, ok := tt.Find("主对话照片：照片描述 7"); !ok {
		t.Fatal("宽窗口下主对话应显示到第七张照片")
	}
	if _, ok := tt.Find("主对话照片：照片描述 8"); ok {
		t.Fatal("宽窗口下主对话不应显示放不下的第八张照片")
	}
	if !tt.HasText("查看全部 8 张") {
		t.Fatalf("有照片放不下时应显示完整数量：%v", tt.Texts())
	}

	// 窗口变窄后，主对话展示的照片数量随可用宽度减少。
	tt.Resize(600, 800)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("主对话照片：照片描述 3"); !ok {
		t.Fatal("窄窗口下主对话仍应显示第三张照片")
	}
	if _, ok := tt.Find("主对话照片：照片描述 4"); ok {
		t.Fatal("窄窗口下放不下的第四张照片不应显示")
	}
	tt.Resize(1100, 800)
	tt.Frame()
	tt.Frame()
	if err := tt.Click("查看全部照片"); err != nil {
		t.Fatalf("查看全部照片：%v", err)
	}
	tt.Frame()
	if !photoSidebarIsOpen(m) || m.photoSelectedID.Peek() != 0 {
		t.Fatalf("查看全部应打开照片页签列表：open=%v tab=%v selected=%d",
			m.sidebarOpen.Peek(), m.sidebarTab.Peek(), m.photoSelectedID.Peek())
	}
	if _, ok := tt.Find("侧栏照片：照片描述 8"); !ok {
		t.Fatal("侧栏应显示全部照片")
	}
	uitest.CheckClean(t, tt)
}

func TestPhotoAndFileShareUnifiedSidebarTabs(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s := m.Current()
	turn := NewTurn("t1", "找照片")
	addPhotoResultActivity(t, turn, "call-1", []agenttools.PhotoHit{{ID: 7, Caption: "海边日落"}})
	turn.Status.Set(TurnCompleted)
	s.Turns.Set([]*Turn{turn})
	s.Files.Set([]*GeneratedFile{fileSidebarTestFile("file-a", "a.txt", "/tmp/a.txt", "生成物正文")})
	m.Sessions.Set([]*Session{s})

	tt := ui.NewTesterWith(mountChat(m), 1100, 800, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if _, ok := tt.Find("打开照片结果"); ok {
		t.Fatal("顶栏不应再有照片专用的侧栏入口")
	}
	if _, ok := tt.Find("打开生成物侧栏"); ok {
		t.Fatal("顶栏不应再有生成物专用的侧栏入口")
	}
	if _, ok := tt.Find("打开侧栏"); !ok {
		t.Fatal("文件和照片应共用顶栏的通用侧栏入口")
	}
	if err := tt.Click("主对话照片：海边日落"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !photoSidebarIsOpen(m) {
		t.Fatal("点击照片后应打开照片页签")
	}
	if _, ok := tt.Find("交付文件：a.txt"); !ok {
		t.Fatal("照片页签旁应保留同栏的生成物页签")
	}
	if _, ok := tt.Find("照片结果：1 张"); !ok {
		t.Fatal("侧栏应有照片结果页签")
	}
	if err := tt.Click("交付文件：a.txt"); err != nil {
		t.Fatalf("切到生成物页签：%v", err)
	}
	tt.Frame()
	if !m.sidebarOpen.Peek() || m.sidebarTab.Peek() != sidebarTabFiles {
		t.Fatalf("点击生成物页签应切换到文件：open=%v tab=%v",
			m.sidebarOpen.Peek(), m.sidebarTab.Peek())
	}
	if _, ok := tt.Find("照片详情大图"); ok {
		t.Fatal("生成物页签下不应继续显示照片详情")
	}
	if !tt.HasText("生成物正文") {
		t.Fatal("生成物侧栏应正常显示内容")
	}
	if err := tt.Click("照片结果：1 张"); err != nil {
		t.Fatalf("切回照片结果页签：%v", err)
	}
	tt.Frame()
	if !photoSidebarIsOpen(m) || m.photoSelectedID.Peek() != 7 {
		t.Fatalf("切回照片页签应恢复之前的照片选择：open=%v tab=%v selected=%d",
			m.sidebarOpen.Peek(), m.sidebarTab.Peek(), m.photoSelectedID.Peek())
	}
	if _, ok := tt.Find("照片详情大图"); !ok {
		t.Fatal("切回照片页签应显示之前选中的照片详情")
	}
	if tt.HasText("生成物正文") {
		t.Fatal("切回照片页签后不应继续显示生成物正文")
	}
	uitest.CheckClean(t, tt)
}

func TestOpenSessionClearsPhotoSidebar(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s1 := m.Current()
	s2 := NewSession("s2", "另一个会话")
	m.sessionsByID[s2.ID] = s2
	m.sessionRt[s2.ID] = newSessionRuntime(s2)
	m.Sessions.Set([]*Session{s1, s2})
	turn := NewTurn("t1", "找照片")
	addPhotoResultActivity(t, turn, "call-1", []agenttools.PhotoHit{{ID: 7, Caption: "海边日落"}})
	turn.Status.Set(TurnCompleted)
	s1.Turns.Set([]*Turn{turn})

	m.openPhotoDetail(turn.ID, 7)
	if !photoSidebarIsOpen(m) || m.photoSelectedID.Peek() != 7 {
		t.Fatal("测试前置：照片侧栏应已打开")
	}
	m.OpenThread(s2.ID)
	if m.sidebarOpen.Peek() || m.sidebarTab.Peek() != sidebarTabFiles ||
		m.photoTurnID.Peek() != "" || m.photoSelectedID.Peek() != 0 {
		t.Fatalf("切换会话后应清理照片侧栏：open=%v tab=%v turn=%q selected=%d",
			m.sidebarOpen.Peek(), m.sidebarTab.Peek(), m.photoTurnID.Peek(), m.photoSelectedID.Peek())
	}
}

func TestPhotoResultsHeaderStaysSingleLineWithOnePhoto(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s := m.Current()
	turn := NewTurn("t1", "找照片")
	addPhotoResultActivity(t, turn, "call-1", []agenttools.PhotoHit{{ID: 7, Caption: "职业肖像照"}})
	turn.Status.Set(TurnCompleted)
	s.Turns.Set([]*Turn{turn})
	m.Sessions.Set([]*Session{s})

	tt := ui.NewTesterWith(mountChat(m), 1100, 800, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	title, ok := tt.Find("照片结果标题")
	if !ok {
		t.Fatal("找不到照片结果标题")
	}
	count, ok := tt.Find("照片结果数量")
	if !ok {
		t.Fatal("找不到照片结果数量")
	}
	link, ok := tt.Find("查看全部照片")
	if !ok {
		t.Fatal("找不到查看全部按钮")
	}
	if title.H > 24 || title.W < 40 {
		t.Fatalf("照片结果标题被挤压竖排：%v", title)
	}
	if count.H > 24 || count.Y+count.H < title.Y || title.Y+title.H < count.Y {
		t.Fatalf("照片结果数量应与标题同行且单行：标题 %v，数量 %v", title, count)
	}
	if link.Y+link.H < title.Y || title.Y+title.H < link.Y {
		t.Fatalf("查看全部应与标题同行：标题 %v，按钮 %v", title, link)
	}
	uitest.CheckClean(t, tt)
}
