package store

import (
	"context"
	"slices"
	"testing"

	"github.com/hellolyx1618/ark/internal/domain"
)

func addFlagTestPhotos(t *testing.T, st *Store, ctx context.Context) []int64 {
	t.Helper()
	ids := make([]int64, 0, 3)
	for _, caption := range []string{"第一张", "第二张", "第三张"} {
		id, err := st.Photos.AddPhoto(ctx, domain.Photo{Caption: caption}, testPhotoVector())
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func TestPhotoFavoriteFlagPersists(t *testing.T) {
	st, ctx := newClusterStore(t)
	ids := addFlagTestPhotos(t, st, ctx)

	if err := st.Photos.SetPhotosFavorite(ctx, ids[:2], true); err != nil {
		t.Fatal(err)
	}
	items, err := st.Photos.ListPhotos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]bool{}
	for _, item := range items {
		got[item.ID] = item.Favorite
	}
	if !got[ids[0]] || !got[ids[1]] || got[ids[2]] {
		t.Fatalf("收藏标记不对：%v", got)
	}
	if err := st.Photos.SetPhotosFavorite(ctx, ids[:1], false); err != nil {
		t.Fatal(err)
	}
	items, _ = st.Photos.ListPhotos(ctx)
	for _, item := range items {
		if item.ID == ids[0] && item.Favorite {
			t.Fatal("取消收藏没有写回")
		}
		if item.ID == ids[1] && !item.Favorite {
			t.Fatal("取消收藏不应影响其他照片")
		}
	}
}

func TestPhotoTrashHidesAndRestoreReturns(t *testing.T) {
	st, ctx := newClusterStore(t)
	ids := addFlagTestPhotos(t, st, ctx)
	if err := st.Photos.SetPhotosFavorite(ctx, ids[:1], true); err != nil {
		t.Fatal(err)
	}
	if err := st.Photos.TrashPhotos(ctx, ids[:1]); err != nil {
		t.Fatal(err)
	}

	items, err := st.Photos.ListPhotos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(idsOf(items), ids[0]) || len(items) != 2 {
		t.Fatalf("已移入最近删除的照片不应出现在时间轴：%v", idsOf(items))
	}
	if n, _ := st.Photos.CountPhotos(ctx); n != 2 {
		t.Fatalf("CountPhotos 应排除最近删除，得到 %d", n)
	}
	search, err := st.Photos.SearchPhotosRelevant(ctx, testPhotoVector(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(idsOf(search), ids[0]) || len(search) != 2 {
		t.Fatalf("搜索应排除最近删除，得到 %v", idsOf(search))
	}
	trash, err := st.Photos.ListTrashedPhotos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(trash) != 1 || trash[0].ID != ids[0] || trash[0].DeletedAt == nil || !trash[0].Favorite {
		t.Fatalf("最近删除列表不对：%+v", trash)
	}

	// 重复删除是幂等的，不会产生第二条记录。
	if err := st.Photos.TrashPhotos(ctx, ids[:1]); err != nil {
		t.Fatal(err)
	}
	if trash, _ = st.Photos.ListTrashedPhotos(ctx); len(trash) != 1 {
		t.Fatalf("重复删除后最近删除仍应只有 1 张，得到 %d", len(trash))
	}

	if err := st.Photos.RestorePhotos(ctx, ids[:1]); err != nil {
		t.Fatal(err)
	}
	items, _ = st.Photos.ListPhotos(ctx)
	if len(items) != 3 || !slices.Contains(idsOf(items), ids[0]) {
		t.Fatalf("恢复后应回到时间轴：%v", idsOf(items))
	}
	if trash, _ = st.Photos.ListTrashedPhotos(ctx); len(trash) != 0 {
		t.Fatalf("恢复后最近删除应为空：%+v", trash)
	}
	for _, item := range items {
		if item.ID == ids[0] && !item.Favorite {
			t.Fatal("删除 / 恢复不应丢掉收藏状态")
		}
	}
}

func TestPhotoTrashExcludesPeopleQueries(t *testing.T) {
	st, ctx := newClusterStore(t)
	one, err := st.Photos.AddPhoto(ctx, domain.Photo{Caption: "合影", People: []string{"妈妈", "爸爸"}}, testPhotoVector())
	if err != nil {
		t.Fatal(err)
	}
	two, err := st.Photos.AddPhoto(ctx, domain.Photo{Caption: "妈妈", People: []string{"妈妈"}}, testPhotoVector())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Photos.TrashPhotos(ctx, []int64{one}); err != nil {
		t.Fatal(err)
	}
	people, err := st.Photos.ListPeople(ctx)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, p := range people {
		counts[p.Name] = p.Count
	}
	if counts["妈妈"] != 1 || counts["爸爸"] != 0 {
		t.Fatalf("最近删除的照片不应算进人物数量：%v", counts)
	}
	byMom, err := st.Photos.QueryPhotosByPerson(ctx, "妈妈")
	if err != nil {
		t.Fatal(err)
	}
	if len(byMom) != 1 || byMom[0].ID != two {
		t.Fatalf("按人物查询应排除最近删除：%v", idsOf(byMom))
	}
	if err := st.Photos.RestorePhotos(ctx, []int64{one}); err != nil {
		t.Fatal(err)
	}
	people, _ = st.Photos.ListPeople(ctx)
	for _, p := range people {
		if p.Name == "妈妈" && p.Count != 2 {
			t.Fatalf("恢复后妈妈的数量应回到 2：%+v", p)
		}
	}
}
