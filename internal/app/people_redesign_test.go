package app

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func TestPeoplePageTabsSearchAndKeyboard(t *testing.T) {
	st, _ := seedPeopleStore(t)
	defer st.Close()
	if _, err := st.Photos.AddPhoto(context.Background(),
		model.Photo{OriginPath: "/photos/c.jpg", People: []string{"人物 A"}}, sidecartest.Vector(3)); err != nil {
		t.Fatal(err)
	}
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, a, tt)

	if !tt.HasText("3 位人物 · 1 位待命名") {
		t.Fatalf("页头统计应为 3 位人物 · 1 位待命名")
	}
	if err := tt.Click("人物筛选：待命名"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.People.Tab.Peek() != "pending" || !tt.HasText("查看人物 A的1张照片") || tt.HasText("查看妈妈的1张照片") {
		t.Fatalf("待命名 tab 只应显示占位名：%v", a.People.Tab.Peek())
	}
	if err := tt.Click("人物筛选：全部"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
	if !tt.Focused("搜索人物") {
		t.Fatal("⌘K 应聚焦人物搜索框")
	}
	tt.Type("妈妈")
	tt.Frame()
	if a.People.Query.Peek() != "妈妈" || !tt.HasText("查看妈妈的1张照片") || tt.HasText("查看爸爸的1张照片") {
		t.Fatalf("搜索应只留妈妈：%q", a.People.Query.Peek())
	}
	if err := tt.Click("清除搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.People.Query.Peek() != "" || !tt.HasText("查看爸爸的1张照片") {
		t.Fatal("清除搜索应回到全部人物")
	}
	if err := tt.Click("人物筛选：我"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("还没有设置“我”") {
		t.Fatal("没有设为我时，我 tab 应给引导")
	}
	uitest.CheckClean(t, tt)
}

func TestPeoplePageInlineRenameFromCard(t *testing.T) {
	st, momID := seedPeopleStore(t)
	defer st.Close()
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, a, tt)

	if err := tt.Click("给妈妈改名"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.People.Editing.Peek() != momID {
		t.Fatalf("点铅笔应进入妈妈的行内改名，editing=%d", a.People.Editing.Peek())
	}
	if !tt.Focused("新名字") {
		t.Fatal("进入行内改名后应聚焦输入框")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.People.Editing.Peek() != 0 {
		t.Fatal("Esc 应取消行内改名")
	}
	if err := tt.Click("给妈妈改名"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.People.Draft.Set("母亲")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	uitest.WaitUntil(t, tt, func() bool {
		for _, p := range a.People.Items.Peek() {
			if p.ID == momID && p.Name == "母亲" {
				return true
			}
		}
		return false
	})
	if !tt.HasText("给母亲改名") || a.People.Editing.Peek() != 0 {
		t.Fatal("保存后应退出改名态并显示新名字")
	}
	uitest.CheckClean(t, tt)
}

func TestPeoplePageMergePicksKeeperAndConfirms(t *testing.T) {
	st, _ := seedPeopleStore(t)
	defer st.Close()
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, a, tt)

	var momID, dadID int64
	for _, p := range a.People.Items.Peek() {
		switch p.Name {
		case "妈妈":
			momID = p.ID
		case "爸爸":
			dadID = p.ID
		}
	}
	if err := tt.Click("合并人物"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.People.Merging.Peek() {
		t.Fatal("点合并人物应进入选择态")
	}
	if err := tt.Click("选择人物：妈妈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("选择人物：爸爸"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	selected := a.People.Selected.Peek()
	if len(selected) != 2 || !containsIDForTest(selected, momID) || !containsIDForTest(selected, dadID) {
		t.Fatalf("应选中妈妈和爸爸：%v", selected)
	}
	if err := tt.Click("合并人物"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.People.MergeOpen.Peek() {
		t.Fatal("应打开合并确认")
	}
	if !tt.HasText("合并人物标题") || !tt.HasText("合并为「妈妈」，共 2 张照片。") {
		t.Fatalf("合并确认应带上目标名字和总数")
	}
	if err := tt.Click("合并到：爸爸"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.People.MergeKeep.Peek() != dadID || !tt.HasText("合并为「爸爸」") {
		t.Fatal("选择保留爸爸后，确认按钮应跟着变")
	}
	if err := tt.Click("合并为「爸爸」"); err != nil {
		t.Fatal(err)
	}
	// 等待撤销提示出现。不要先等列表刷新：在 -race 下那会跨过足够多的
	// Tester 帧，让 8 秒的 toast 提前过期（真实窗口的时间则只过了几毫秒）。
	for i := 0; i < 200 && !tt.HasText("撤销"); i++ {
		tt.Frame()
	}
	if !tt.HasText("撤销") {
		t.Fatal("合并成功应出现带撤销的提示")
	}
	if a.People.Merging.Peek() || len(a.People.Selected.Peek()) != 0 || a.People.MergeOpen.Peek() {
		t.Fatal("合并完成应退出选择态并关闭确认框")
	}
	people, err := st.Photos.ListPeople(context.Background())
	if err != nil || len(people) != 1 || people[0].Count != 2 {
		t.Fatalf("合并结果应写入存储：%+v, %v", people, err)
	}
	if err := tt.Click("撤销"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return len(a.People.Items.Peek()) == 2 && a.People.Notice.Peek() == "已撤销合并"
	})
	tt.Frame()
	again, err := st.Photos.ListPeople(context.Background())
	if err != nil || len(again) != 2 {
		t.Fatalf("撤销合并后应回到两位人物：%+v, %v", again, err)
	}
	for _, p := range a.People.Items.Peek() {
		if p.Count != 1 {
			t.Fatalf("撤销后照片数应回到合并前：%+v", a.People.Items.Peek())
		}
	}
	if !tt.HasText("已撤销合并") {
		t.Fatal("撤销后应说明已撤销")
	}
	uitest.CheckClean(t, tt)
}

func containsIDForTest(ids []int64, want int64) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func TestPeoplePageIgnoresAndRestoresFromTab(t *testing.T) {
	st, momID := seedPeopleStore(t)
	defer st.Close()
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, a, tt)

	if err := tt.Click("更多操作：妈妈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("忽略人物：妈妈"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.People.Ignored.Peek()) == 1 })
	tt.Frame()
	if tt.HasText("查看妈妈的1张照片") || !tt.HasText("共1位人物") && !tt.HasText("1 位人物") {
		t.Fatalf("忽略后妈妈应从可见列表消失")
	}
	if err := tt.Click("人物筛选：已忽略"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("恢复人物：妈妈") || a.People.Ignored.Peek()[0].ID != momID {
		t.Fatal("已忽略 tab 应能恢复妈妈")
	}
	if err := tt.Click("恢复人物：妈妈"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.People.Items.Peek()) == 2 && len(a.People.Ignored.Peek()) == 0 })
	tt.Frame()
	if !tt.HasText("没有被忽略的人物") {
		t.Fatal("恢复后已忽略 tab 应为空")
	}
	if err := tt.Click("人物筛选：全部"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("查看妈妈的1张照片") {
		t.Fatal("恢复后妈妈应回到全部人物")
	}
	uitest.CheckClean(t, tt)
}

func TestPeoplePageOwnerTabAndClear(t *testing.T) {
	st, momID := seedPeopleStore(t)
	defer st.Close()
	ps := newTestPersonal(t)
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), ps)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, a, tt)

	if err := tt.Click("更多操作：妈妈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("设为我：妈妈"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return a.People.MeID.Peek() == momID })
	tt.Frame()
	if !tt.HasText("我") {
		t.Fatal("设为我后应出现我标记")
	}
	if err := tt.Click("人物筛选：我"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("查看妈妈的1张照片") || tt.HasText("查看爸爸的1张照片") {
		t.Fatal("我 tab 应只显示妈妈")
	}
	if err := tt.Click("更多操作：妈妈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("取消我：妈妈"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return a.People.MeID.Peek() == 0 })
	tt.Frame()
	if !tt.HasText("还没有设置“我”") {
		t.Fatal("取消我后当前 tab 应回到空状态")
	}
	if _, ok := ps.OwnerPersonID(); ok {
		t.Fatal("取消我应清掉 USER.md 的本人绑定")
	}
	uitest.CheckClean(t, tt)
}

func TestPeoplePageIgnoreToastUndo(t *testing.T) {
	st, _ := seedPeopleStore(t)
	defer st.Close()
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, a, tt)

	if err := tt.Click("更多操作：妈妈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("忽略人物：妈妈"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200 && !tt.HasText("撤销"); i++ {
		tt.Frame()
	}
	if !tt.HasText("撤销") {
		t.Fatal("忽略成功应出现带撤销的提示")
	}
	people, err := st.Photos.ListIgnoredPeople(context.Background())
	if err != nil || len(people) != 1 {
		t.Fatalf("忽略结果应写入存储：%+v, %v", people, err)
	}
	if err := tt.Click("撤销"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.People.Items.Peek()) == 2 && len(a.People.Ignored.Peek()) == 0 })
	tt.Frame()
	if !tt.HasText("查看妈妈的1张照片") {
		t.Fatal("撤销忽略后妈妈应回到列表")
	}
	uitest.CheckClean(t, tt)
}

func TestPeoplePageMergeEscapeKeepsSelection(t *testing.T) {
	st, _ := seedPeopleStore(t)
	defer st.Close()
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, a, tt)

	if err := tt.Click("合并人物"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("选择人物：妈妈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("选择人物：爸爸"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("合并人物"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.People.MergeOpen.Peek() || !a.People.Merging.Peek() || len(a.People.Selected.Peek()) != 2 {
		t.Fatal("Esc 应只关掉合并确认框，回到选择态")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.People.Merging.Peek() || len(a.People.Selected.Peek()) != 0 {
		t.Fatal("选择态再按 Esc 应取消合并")
	}
	uitest.CheckClean(t, tt)
}

func TestPeoplePageCardMenuStartsMergeWithPerson(t *testing.T) {
	st, momID := seedPeopleStore(t)
	defer st.Close()
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, a, tt)

	if err := tt.Click("更多操作：妈妈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("与其他人合并：妈妈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.People.Merging.Peek() || len(a.People.Selected.Peek()) != 1 || a.People.Selected.Peek()[0] != momID {
		t.Fatal("卡片菜单的合并入口应预选妈妈")
	}
	if err := tt.Click("取消合并"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.People.Merging.Peek() {
		t.Fatal("取消合并应退出选择态")
	}
	uitest.CheckClean(t, tt)
}

func TestPeoplePageSelfCannotBeSelectedForMerge(t *testing.T) {
	st, momID := seedPeopleStore(t)
	defer st.Close()
	ps := newTestPersonal(t)
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), ps)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, a, tt)
	if err := tt.Click("更多操作：妈妈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("设为我：妈妈"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return a.People.MeID.Peek() == momID })

	if err := tt.Click("合并人物"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("选择人物：妈妈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.People.Selected.Peek()) != 0 || !tt.HasText("“我”不参与合并") {
		t.Fatal("设为我的人物不应参与合并选择")
	}
	if err := tt.Click("更多操作：妈妈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("与其他人合并：妈妈") {
		t.Fatal("我的人物卡片菜单不应有合并入口")
	}
	uitest.CheckClean(t, tt)
}
