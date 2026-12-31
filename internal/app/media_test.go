package app

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

import (
	"github.com/egoist/mygo/ui"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/media"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func openMediaPage(t *testing.T, a *App, tt *ui.Tester) {
	t.Helper()
	if err := tt.Click("媒体库"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return !a.Media.Loading.Peek() })
}

func TestMediaTimelineGroupsByDay(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	moment := time.Date(2023, 7, 14, 10, 30, 0, 0, time.UTC)
	for i := 0; i < 10; i++ {
		item := domain.Photo{
			OriginPath: fmt.Sprintf("/photos/beach-%02d.jpg", i),
			Caption:    fmt.Sprintf("海边日落，两人并肩坐在礁石上，第 %d 张", i),
			TsStart:    &moment,
		}
		if i < 2 {
			item.PlaceName = "青岛"
			item.People = []string{"妈妈"}
		}
		if _, err := st.Photos.AddPhoto(ctx, item, sidecartest.Vector(3)); err != nil {
			t.Fatal(err)
		}
	}
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)

	for _, want := range []string{"2023 年", "7 月 14 日 · 周五", "青岛", "妈妈", "共 10 张", "10 张照片", "海边日落", "第 9 张", moment.Local().Format("15:04")} {
		if !tt.HasText(want) {
			t.Errorf("时间轴缺少 %q", want)
		}
	}
	uitest.CheckClean(t, tt)
}

func TestMediaFilterChipsAndPeopleMatch(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	add := func(day time.Time, caption, place string, vector int, people ...string) {
		t.Helper()
		item := domain.Photo{
			OriginPath: "/photos/" + caption + ".jpg",
			Caption:    caption,
			TsStart:    &day,
			PlaceName:  place,
			People:     people,
		}
		if _, err := st.Photos.AddPhoto(ctx, item, sidecartest.Vector(vector)); err != nil {
			t.Fatal(err)
		}
	}
	// 给「海边的合影」一个和查询向量相同的向量；其余两张与它正交，用来验证
	// 搜索确实是走语义检索、不是只对 caption 做包含匹配。
	add(time.Date(2023, 7, 14, 10, 30, 0, 0, time.Local), "海边的合影", "青岛", 3, "妈妈", "爸爸")
	add(time.Date(2023, 7, 13, 10, 30, 0, 0, time.Local), "湖边的散步", "杭州", 4, "妈妈")
	add(time.Date(2022, 1, 1, 10, 30, 0, 0, time.Local), "山上的日出", "青岛", 5, "爸爸")

	fake := &sidecartest.Fake{EmbedVector: sidecartest.Vector(3)}
	a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)
	if !tt.HasText("共 3 张") {
		t.Fatal("初始应显示共 3 张")
	}

	if err := tt.Click("筛选人物：妈妈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.Media.Filters.Peek().People; len(got) != 1 || got[0] != "妈妈" {
		t.Fatalf("点人物后筛选 = %v", got)
	}
	for _, want := range []string{"当前 2 张 / 共 3 张", "移除人物：妈妈"} {
		if !tt.HasText(want) {
			t.Errorf("人物筛选后缺少 %q", want)
		}
	}

	if err := tt.Click("添加筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("筛选面板人物：爸爸"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.Media.Filters.Peek().People; len(got) != 2 {
		t.Fatalf("多选人物应为 2 位，得到 %v", got)
	}
	// 任一人：妈妈或爸爸都算，3 张。
	if !tt.HasText("当前 3 张 / 共 3 张") {
		t.Error("任一人应显示 3 张")
	}
	if err := tt.Click("人物匹配：同框"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.Media.Filters.Peek().PeopleMatch != media.PeopleMatchAll {
		t.Fatal("同框模式没有生效")
	}
	if !tt.HasText("当前 1 张 / 共 3 张") {
		t.Error("同框应只剩同时出现两位人物的 1 张")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click("移除人物：爸爸"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	f := a.Media.Filters.Peek()
	if len(f.People) != 1 || f.PeopleMatch != media.PeopleMatchAny {
		t.Fatalf("移除到只剩一位人物后应回到任一人：%+v", f)
	}
	if !tt.HasText("当前 2 张 / 共 3 张") {
		t.Error("只剩妈妈后应显示 2 张")
	}

	if err := tt.Click("清空筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("共 3 张") || a.Media.Filters.Peek().Active() {
		t.Fatalf("清空筛选后应回到 3 张：%+v", a.Media.Filters.Peek())
	}

	if err := tt.Focus("搜索媒体库"); err != nil {
		t.Fatal(err)
	}
	tt.Type("海")
	tt.Frame()
	if !tt.HasText("正在搜索…") || a.Media.Search.Peek().Status != media.SearchLoading {
		t.Fatalf("输入后应先进入搜索中状态：%+v", a.Media.Search.Peek())
	}
	tt.Advance(100 * time.Millisecond)
	tt.Type("边")
	tt.Frame()
	tt.Advance(100 * time.Millisecond)
	if calls := fake.Calls(); len(calls) != 0 {
		t.Fatalf("防抖期间不应发请求，实际 %+v", calls)
	}
	tt.Advance(250 * time.Millisecond)
	uitest.WaitUntil(t, tt, func() bool { return a.Media.Search.Peek().Status == media.SearchReady })
	searchState := a.Media.Search.Peek()
	if len(searchState.IDs) != 1 {
		t.Fatalf("语义搜索应返回 1 张，得到 %+v", searchState)
	}
	calls := fake.Calls()
	if len(calls) != 1 || len(calls[0].Texts) != 1 || calls[0].Texts[0] != "海边" {
		t.Fatalf("只应以最终查询词调用一次向量化，实际 %+v", calls)
	}
	if !tt.HasText("当前 1 张 / 共 3 张") || !tt.HasText("清除搜索") {
		t.Fatalf("搜索词应成为可移除的 chip 并收窄结果：%q", a.Media.Query.Peek())
	}
	if tt.HasText("湖边的散步") {
		t.Fatal("搜索“海边”后不应再显示湖边那条")
	}
	if err := tt.Click("清除搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.Media.Query.Peek() != "" || !tt.HasText("共 3 张") || a.Media.Search.Peek().Status != media.SearchIdle {
		t.Fatalf("点搜索 chip 的 × 应清掉搜索词与搜索状态并恢复 3 张：%+v", a.Media.Search.Peek())
	}

	if err := tt.Click("添加筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("筛选年份：2023 年"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("当前 2 张 / 共 3 张") {
		t.Error("年份筛选后应显示 2 张")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click("移除年份：2023 年"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("共 3 张") {
		t.Error("移除年份后应回到 3 张")
	}

	if err := tt.Click("筛选地点：青岛"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("当前 2 张 / 共 3 张") || !tt.HasText("移除地点：青岛") {
		t.Error("点地点后应筛出青岛的 2 张")
	}
	if err := tt.Click("移除地点：青岛"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("共 3 张") {
		t.Error("移除地点后应回到 3 张")
	}
	uitest.CheckClean(t, tt)
}

func TestMediaCaptionExpand(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	moment := time.Date(2023, 7, 14, 10, 30, 0, 0, time.UTC)
	long := "海边的日落非常漂亮，两个人并肩坐在礁石上，一直等到天色慢慢暗下来，远处的灯塔也亮了起来。海风很大，浪一阵一阵拍过来。"
	id, err := st.Photos.AddPhoto(context.Background(), domain.Photo{
		OriginPath: "/photos/long-caption.jpg", Caption: long, TsStart: &moment,
	}, sidecartest.Vector(3))
	if err != nil {
		t.Fatal(err)
	}
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)

	expand := fmt.Sprintf("展开照片 %d 的描述", id)
	collapse := fmt.Sprintf("收起照片 %d 的描述", id)
	if !tt.HasText(expand) {
		t.Fatalf("长描述应有展开按钮，texts=%v", tt.Texts())
	}
	if err := tt.Click(expand); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.Media.Expanded.Peek()[id] || !tt.HasText(collapse) {
		t.Fatal("点展开后应记录展开态并显示收起")
	}
	if a.Media.DetailOpen.Peek() {
		t.Fatal("点「展开」不应被外层照片点击带走而打开详情")
	}
	if err := tt.Click(collapse); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.Media.Expanded.Peek()[id] {
		t.Fatal("点收起后应取消展开态")
	}
	uitest.CheckClean(t, tt)
}

func TestMediaTimelineEmptyState(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)
	if !tt.HasText("还没有符合条件的照片和视频") {
		t.Error("空库时应显示空状态")
	}
	uitest.CheckClean(t, tt)
}

func TestMediaTimelineLoadsRealThumbnail(t *testing.T) {
	photoPath := filepath.Join(t.TempDir(), "photo.jpg")
	file, err := os.Create(photoPath)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 16), G: uint8(y * 16), B: 128, A: 255})
		}
	}
	if err := jpeg.Encode(file, img, nil); err != nil {
		t.Fatal(err)
	}
	file.Close()

	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	moment := time.Date(2023, 7, 14, 10, 30, 0, 0, time.UTC)
	if _, err := st.Photos.AddPhoto(context.Background(), domain.Photo{
		OriginPath: photoPath, Caption: "真实照片", TsStart: &moment,
	}, sidecartest.Vector(3)); err != nil {
		t.Fatal(err)
	}
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)
	uitest.WaitUntil(t, tt, func() bool { return a.thumbs.Version.Peek() > 0 })
	if !a.thumbs.Has(photoPath) {
		t.Error("真实照片应被解码并缓存为缩略图")
	}
	uitest.CheckClean(t, tt)
}

func TestMediaTimelineLoadsHEICThumbnail(t *testing.T) {
	photoPath := filepath.Join("..", "..", "sidecar", "tests", "fixtures", "sample.heic")
	if _, err := os.Stat(photoPath); err != nil {
		t.Fatalf("缺少 HEIC 测试素材：%v", err)
	}

	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	moment := time.Date(2023, 7, 14, 10, 30, 0, 0, time.UTC)
	if _, err := st.Photos.AddPhoto(context.Background(), domain.Photo{
		OriginPath: photoPath, Caption: "HEIC 照片", TsStart: &moment,
	}, sidecartest.Vector(3)); err != nil {
		t.Fatal(err)
	}
	thumbDone := make(chan struct{}, 1)
	fake := &sidecartest.Fake{ThumbChecked: thumbDone}
	a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)
	select {
	case <-thumbDone:
	case <-time.After(5 * time.Second):
		t.Fatal("等待 sidecar 生成 HEIC 缩略图超时")
	}
	uitest.WaitUntil(t, tt, func() bool { return a.thumbs.Version.Peek() > 0 })
	if !a.thumbs.Has(photoPath) {
		t.Error("HEIC 照片应通过 sidecar 转码后缓存为缩略图")
	}
	uitest.CheckClean(t, tt)
}

func seedSearchStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	moment := time.Date(2023, 7, 14, 10, 30, 0, 0, time.Local)
	for i, tc := range []struct {
		caption string
		place   string
		vector  int
		people  []string
	}{
		{"海边的合影", "青岛", 3, []string{"妈妈", "爸爸"}},
		{"湖边的散步", "杭州", 4, []string{"妈妈"}},
		{"山上的日出", "北京", 5, []string{"爸爸"}},
	} {
		if _, err := st.Photos.AddPhoto(ctx, domain.Photo{
			OriginPath: fmt.Sprintf("/photos/search-%d.jpg", i), Caption: tc.caption,
			TsStart: &moment, PlaceName: tc.place, People: tc.people,
		}, sidecartest.Vector(tc.vector)); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func TestMediaSearchSuggestions(t *testing.T) {
	st := seedSearchStore(t)
	defer st.Close()
	fake := &sidecartest.Fake{EmbedVector: sidecartest.Vector(3)}
	a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)

	if err := tt.Focus("搜索媒体库"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"试试这样搜", "搜索示例：穿红裙子的婚礼", "按人物", "按地点"} {
		if !tt.HasText(want) {
			t.Errorf("搜索建议缺少 %q", want)
		}
	}
	if err := tt.Click("搜索示例：穿红裙子的婚礼"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.Media.Query.Peek() != "穿红裙子的婚礼" || a.Media.SearchOpen.Peek() {
		t.Fatalf("点示例应填词并收起建议：%q open=%v", a.Media.Query.Peek(), a.Media.SearchOpen.Peek())
	}
	if a.Media.Search.Peek().Status != media.SearchLoading {
		t.Fatalf("点示例后应进入搜索中：%+v", a.Media.Search.Peek())
	}
	tt.Advance(350 * time.Millisecond)
	uitest.WaitUntil(t, tt, func() bool { return a.Media.Search.Peek().Status == media.SearchReady })

	if err := tt.Click("搜索媒体库"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("按相关度") || !tt.HasText("张相关照片") {
		t.Fatalf("搜索面板应展示结果计数：%v", tt.Texts())
	}
	// Enter 收起建议，但不改变查询词和结果。
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.Media.SearchOpen.Peek() || a.Media.Query.Peek() != "穿红裙子的婚礼" {
		t.Fatalf("Enter 只应收起建议：open=%v query=%q", a.Media.SearchOpen.Peek(), a.Media.Query.Peek())
	}
	// Ctrl+K（macOS 下也注册了 ⌘K）重新聚焦搜索框并打开建议。
	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
	if !a.Media.SearchOpen.Peek() || !tt.Focused("搜索媒体库") {
		t.Fatalf("⌘K 应聚焦搜索框并打开建议：open=%v focused=%v", a.Media.SearchOpen.Peek(), tt.Focused("搜索媒体库"))
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.Media.SearchOpen.Peek() || a.Media.Query.Peek() != "穿红裙子的婚礼" {
		t.Fatalf("Esc 只应收起建议，不清掉查询词：open=%v query=%q", a.Media.SearchOpen.Peek(), a.Media.Query.Peek())
	}
	// 再点开搜索框，点结果预览应直接进入这张照片的详情（并且收起建议）。
	if err := tt.Click("搜索媒体库"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("搜索结果：照片 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.Media.DetailOpen.Peek() || a.Media.DetailID.Peek() != 1 || a.Media.SearchOpen.Peek() {
		t.Fatalf("点搜索结果应打开该照片详情：detail=%v id=%d searchOpen=%v", a.Media.DetailOpen.Peek(), a.Media.DetailID.Peek(), a.Media.SearchOpen.Peek())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.Media.DetailOpen.Peek() {
		t.Fatal("Esc 应关闭照片详情")
	}
	uitest.CheckClean(t, tt)
}

func TestMediaSearchFallback(t *testing.T) {
	st := seedSearchStore(t)
	defer st.Close()
	fake := &sidecartest.Fake{HealthStatus: http.StatusServiceUnavailable}
	a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)
	if err := tt.Focus("搜索媒体库"); err != nil {
		t.Fatal(err)
	}
	tt.Type("海边")
	tt.Advance(350 * time.Millisecond)
	uitest.WaitUntil(t, tt, func() bool { return a.Media.Search.Peek().Status == media.SearchFallback })
	searchState := a.Media.Search.Peek()
	if len(searchState.IDs) != 1 {
		t.Fatalf("文字匹配应找到 1 张，实际 %+v", searchState)
	}
	if len(fake.Calls()) != 0 {
		t.Fatalf("服务不可用时不应发向量化请求：%+v", fake.Calls())
	}
	if !tt.HasText("本地语义检索暂不可用") || !tt.HasText("当前 1 张 / 共 3 张") {
		t.Fatalf("降级应明确标出并给出文字匹配结果：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestMediaSearchFailureAndEmpty(t *testing.T) {
	t.Run("embed error", func(t *testing.T) {
		st := seedSearchStore(t)
		defer st.Close()
		fake := &sidecartest.Fake{EmbedStatus: http.StatusInternalServerError}
		a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
		tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
		defer tt.Close()
		openMediaPage(t, a, tt)
		if err := tt.Focus("搜索媒体库"); err != nil {
			t.Fatal(err)
		}
		tt.Type("海边")
		tt.Advance(350 * time.Millisecond)
		uitest.WaitUntil(t, tt, func() bool { return a.Media.Search.Peek().Status == media.SearchFailed })
		if !tt.HasText("搜索失败") || !tt.HasText("重试搜索") {
			t.Fatalf("失败态应可见并可以重试：%v", tt.Texts())
		}
		uitest.CheckClean(t, tt)
	})
	t.Run("zero hits", func(t *testing.T) {
		st := seedSearchStore(t)
		defer st.Close()
		fake := &sidecartest.Fake{EmbedVector: sidecartest.Vector(9)}
		a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
		tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
		defer tt.Close()
		openMediaPage(t, a, tt)
		if err := tt.Focus("搜索媒体库"); err != nil {
			t.Fatal(err)
		}
		tt.Type("海边")
		tt.Advance(350 * time.Millisecond)
		uitest.WaitUntil(t, tt, func() bool { return a.Media.Search.Peek().Status == media.SearchReady })
		if got := len(a.Media.Search.Peek().IDs); got != 0 {
			t.Fatalf("弱相关结果应被过滤，得到 %d 条", got)
		}
		if !tt.HasText("没有找到相关照片") || !tt.HasText("换一种说法") {
			t.Fatalf("零结果应有说明：%v", tt.Texts())
		}
		uitest.CheckClean(t, tt)
	})
}

func TestMediaSelectionAndDetail(t *testing.T) {
	st := seedSearchStore(t)
	defer st.Close()
	fake := &sidecartest.Fake{}
	a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)

	if err := tt.Hover("照片 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"选择照片 1", "查看照片 1 的详情"} {
		if !tt.HasText(want) {
			t.Fatalf("hover 后应显示 %q；%v", want, tt.Texts())
		}
	}
	if err := tt.Click("选择照片 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.Media.Selected.Peek()[1] || a.Media.DetailOpen.Peek() {
		t.Fatalf("点选择不应同时打开详情：selected=%v detail=%v", a.Media.Selected.Peek(), a.Media.DetailOpen.Peek())
	}
	if !tt.HasText("已选 1 张") {
		t.Fatal("选中后应出现批量条")
	}

	// 已有选中项时，点另一张照片是继续选择而不是打开详情。
	if err := tt.Click("照片 2"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.Media.Selected.Peek()[2] || a.Media.DetailOpen.Peek() {
		t.Fatalf("多选时点照片应继续选择：selected=%v detail=%v", a.Media.Selected.Peek(), a.Media.DetailOpen.Peek())
	}
	if !tt.HasText("已选 2 张") {
		t.Fatal("批量条应显示已选 2 张")
	}
	if err := tt.Click("全选当前结果"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.Media.Selected.Peek()) != 3 {
		t.Fatalf("全选当前结果应选中 3 张，得到 %v", a.Media.Selected.Peek())
	}
	if err := tt.Click("取消选择"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.Media.Selected.Peek()) != 0 || tt.HasText("已选 3 张") {
		t.Fatal("取消选择后批量条应消失")
	}

	// 没有选中项时，点照片打开详情。
	if err := tt.Click("照片 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.Media.DetailOpen.Peek() || a.Media.DetailID.Peek() != 1 {
		t.Fatalf("点照片应打开详情：open=%v id=%d", a.Media.DetailOpen.Peek(), a.Media.DetailID.Peek())
	}
	for _, want := range []string{"这张照片的画面描述", "海边的合影", "青岛", "妈妈", "第 1 / 3 张", "关闭照片详情"} {
		if !tt.HasText(want) {
			t.Errorf("详情缺少 %q", want)
		}
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if a.Media.DetailID.Peek() != 2 || !tt.HasText("第 2 / 3 张") {
		t.Fatalf("→ 应翻到下一张：id=%d", a.Media.DetailID.Peek())
	}
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if a.Media.DetailID.Peek() != 1 {
		t.Fatalf("← 应回到第一张：id=%d", a.Media.DetailID.Peek())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.Media.DetailOpen.Peek() {
		t.Fatal("Esc 应关闭详情")
	}

	// 选中项存在时也可以走右上角详情入口。
	if err := tt.Hover("照片 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("选择照片 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("查看照片 1 的详情"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.Media.DetailOpen.Peek() || a.Media.DetailID.Peek() != 1 {
		t.Fatal("详情按钮应能打开当前照片")
	}
	if !a.Media.Selected.Peek()[1] {
		t.Fatal("点详情按钮不应顺带取消选择")
	}
	// 详情里的地点入口应关掉详情并应用地点筛选。
	if err := tt.Click("详情地点：青岛"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.Media.DetailOpen.Peek() || a.Media.Filters.Peek().Place != "青岛" || len(a.Media.Selected.Peek()) != 0 {
		t.Fatalf("详情地点应关闭详情并筛选青岛：%+v", a.Media.Filters.Peek())
	}
	uitest.CheckClean(t, tt)
}

func itemFavorite(a *App, id int64) bool {
	for _, item := range a.Media.Items.Peek() {
		if item.ID == id {
			return item.Favorite
		}
	}
	return false
}

func hasMediaItem(a *App, id int64) bool {
	for _, item := range a.Media.Items.Peek() {
		if item.ID == id {
			return true
		}
	}
	return false
}

func TestMediaFavoriteAndTrash(t *testing.T) {
	st := seedSearchStore(t)
	defer st.Close()
	fake := &sidecartest.Fake{}
	a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)

	// 单张收藏：hover 的心形按钮 → 服务写入 → 本地列表与按钮状态更新。
	if err := tt.Hover("照片 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("收藏照片 1"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return itemFavorite(a, 1) })
	if !tt.HasText("取消收藏照片 1") {
		t.Fatal("收藏后按钮应变成取消收藏")
	}
	if err := tt.Click("取消收藏照片 1"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return !itemFavorite(a, 1) })
	tt.Advance(5 * time.Second)
	tt.Frame()

	// 批量收藏：选两张 → 收藏所选照片 → 选中集清空。
	if err := tt.Hover("照片 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("选择照片 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("照片 2"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("已选 2 张") {
		t.Fatal("应已选中 2 张")
	}
	if err := tt.Click("收藏所选照片"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return itemFavorite(a, 1) && itemFavorite(a, 2) })
	tt.Frame()
	if len(a.Media.Selected.Peek()) != 0 || !tt.HasText("共 3 张") {
		t.Fatal("批量收藏后应清空选择并保持 3 张")
	}
	tt.Advance(5 * time.Second)
	tt.Frame()

	// 批量删除：确认框可取消，确认后从时间轴移除并清空选择。
	if err := tt.Hover("照片 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("选择照片 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("照片 2"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("删除所选照片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.Media.DeleteConfirmOpen.Peek() || !tt.HasText("移入最近删除？") {
		t.Fatal("点删除应出现确认框")
	}
	if err := tt.Click("取消删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.Media.DeleteConfirmOpen.Peek() || len(a.Media.Items.Peek()) != 3 {
		t.Fatal("取消删除不应改动照片")
	}
	if err := tt.Click("删除所选照片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("确认移入最近删除"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.Media.Items.Peek()) == 1 })
	if len(a.Media.Selected.Peek()) != 0 || hasMediaItem(a, 1) || hasMediaItem(a, 2) {
		t.Fatalf("删除后列表应只剩第 3 张：%+v", a.Media.Items.Peek())
	}
	if !hasMediaItem(a, 3) {
		t.Fatal("删除第 1、2 张不应影响第 3 张")
	}

	// 最近删除：从筛选面板进入，能看到刚删的两张并逐张恢复。
	if err := tt.Click("添加筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("打开最近删除"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return a.Media.TrashOpen.Peek() && !a.Media.TrashLoading.Peek() && len(a.Media.TrashItems.Peek()) == 2
	})
	tt.Frame()
	if !tt.HasText("最近删除") || !tt.HasText("恢复照片 1") || !tt.HasText("恢复照片 2") {
		t.Fatalf("最近删除应列出两张并带恢复按钮：%v", tt.Texts())
	}
	if err := tt.Click("恢复照片 1"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return hasMediaItem(a, 1) && len(a.Media.TrashItems.Peek()) == 1
	})
	if len(a.Media.TrashItems.Peek()) != 1 || a.Media.TrashItems.Peek()[0].ID != 2 {
		t.Fatalf("恢复后最近删除里应只剩第 2 张：%+v", a.Media.TrashItems.Peek())
	}
	if err := tt.Click("关闭最近删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.Media.TrashOpen.Peek() {
		t.Fatal("关闭最近删除应按掉对话框")
	}

	// 详情里的删除入口也走同一个确认与软删除流程。
	if err := tt.Click("照片 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.Media.DetailOpen.Peek() {
		t.Fatal("应打开照片 1 的详情")
	}
	if err := tt.Click("移到最近删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("确认移入最近删除"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return !a.Media.DetailOpen.Peek() && !hasMediaItem(a, 1) })
	uitest.CheckClean(t, tt)
}

func TestMediaNarrowWindow(t *testing.T) {
	st := seedMediaSnapshotStore(t)
	defer st.Close()
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 940, 760, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)
	uitest.WaitUntil(t, tt, func() bool { return a.thumbs.Version.Peek() >= 4 })
	tt.Frame()

	if !tt.HasText("12 月 10 日 · 周四") || !tt.HasText("北京 · 故宫") {
		t.Fatal("940 宽的窗口下时间轴应仍能显示日期与地点")
	}
	if r, ok := tt.Find("照片 1"); !ok {
		t.Fatal("找不到第一张照片")
	} else if ratio := r.W / r.H; ratio < 1.25 || ratio > 1.45 {
		t.Fatalf("两张照片的 4:3 比例在窄窗口下应保持，实际 W/H = %.2f", ratio)
	}
	if err := tt.Click("添加筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("筛选年份：2026 年") {
		t.Fatal("窄窗口下筛选面板应可打开")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Focus("搜索媒体库"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("试试这样搜") {
		t.Fatal("窄窗口下搜索建议应可打开")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click("照片 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.Media.DetailOpen.Peek() || !tt.HasText("这张照片的画面描述") {
		t.Fatal("窄窗口下照片详情应可打开")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	uitest.CheckClean(t, tt)
}

// seedMediaSnapshotStore 用原型里的示例内容造一个小的媒体库，供布局快照和回归测试。
func seedMediaSnapshotStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	add := func(file string, day time.Time, place string, people []string, caption string) {
		t.Helper()
		path := writeTestPhoto(t, file)
		if _, err := st.Photos.AddPhoto(ctx, domain.Photo{
			OriginPath: path, TsStart: &day, PlaceName: place, People: people, Caption: caption,
		}, sidecartest.Vector(3)); err != nil {
			t.Fatal(err)
		}
	}
	add("wedding-1.jpg", time.Date(2026, 12, 10, 9, 40, 0, 0, time.Local), "北京 · 故宫", []string{"人物 A", "人物 B"},
		"一对男女站在一座传统中式宫殿前，女子身穿红色长裙，裙摆飘扬，手捧花束，男子身着深蓝色西装，两人手牵手面向彼此。背景是红墙金瓦的古典建筑，配有石阶、石栏和修剪整齐的绿植，天空阴沉。这是一张婚纱照。")
	add("wedding-2.jpg", time.Date(2026, 12, 10, 11, 25, 0, 0, time.Local), "北京 · 故宫", []string{"人物 A", "人物 B"},
		"一对新人站在中式庭院的石阶上，女子身着红色长裙，红色绸带在风中飘扬，男子站在她身后微笑。背景是传统中式建筑群，有飞檐、石雕和香炉，天空阴沉。这是一张婚纱照。")
	add("ginkgo-1.jpg", time.Date(2026, 11, 2, 16, 12, 0, 0, time.Local), "北京 · 东城", []string{"人物 A"},
		"傍晚的银杏树下，两个人并肩走过落满黄叶的小路。阳光从树梢间漏下来，把整条路染成金色。")
	add("ginkgo-2.jpg", time.Date(2026, 11, 2, 16, 30, 0, 0, time.Local), "北京 · 东城", []string{"人物 A"},
		"深秋的街道旁，一排银杏树变得金黄。蓝天、路灯和驶过的车，是下班路上遇见的秋天。")
	return st
}

// TestMediaSnapshots 把改版后的媒体库时间轴在浅色 / 深色和筛选面板展开时各画一帧，
// 存成 PNG 供人工查看（与 TestSnapshot 的做法一致，不做像素级断言）。
func TestMediaSnapshots(t *testing.T) {
	for _, c := range []struct {
		name string
		dark bool
	}{
		{"media-batch1-light", false},
		{"media-batch1-dark", true},
	} {
		st := seedMediaSnapshotStore(t)
		a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
		tt := ui.NewTesterWith(mount(a), 1440, 1000, ui.TesterOptions{Dark: c.dark})
		openMediaPage(t, a, tt)
		uitest.WaitUntil(t, tt, func() bool { return a.thumbs.Version.Peek() >= 4 })
		tt.Frame()
		uitest.Save(t, tt.Image(), c.name)
		if !c.dark {
			if err := tt.Hover("照片 1"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			uitest.Save(t, tt.Image(), "media-batch3-hover")
			if err := tt.Click("选择照片 1"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			uitest.Save(t, tt.Image(), "media-batch3-selected")
			if err := tt.Click("取消选择"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if err := tt.Click("照片 1"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			uitest.Save(t, tt.Image(), "media-batch3-detail")
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if err := tt.Click("添加筛选"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			uitest.Save(t, tt.Image(), "media-batch1-filter")
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if err := tt.Focus("搜索媒体库"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			uitest.Save(t, tt.Image(), "media-batch2-search-suggestions")
			tt.Type("穿红裙子的婚礼")
			tt.Frame()
			tt.Advance(350 * time.Millisecond)
			uitest.WaitUntil(t, tt, func() bool { return a.Media.Search.Peek().Status == media.SearchReady })
			tt.Frame()
			uitest.Save(t, tt.Image(), "media-batch2-search-results")
		}
		uitest.CheckClean(t, tt)
		tt.Close()
		st.Close()
	}
}
