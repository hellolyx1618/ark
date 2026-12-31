package store

import (
	"testing"
	"time"

	"github.com/hellolyx1618/ark/internal/domain"
)

func TestListPeopleRedesignFields(t *testing.T) {
	st, ctx := newClusterStore(t)
	day1 := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 12, 10, 9, 40, 0, 0, time.UTC)

	firstID, err := st.Photos.AddPhoto(ctx, domain.Photo{OriginPath: "/photos/first.jpg", TsStart: &day1, People: []string{"妈妈"}}, testPhotoVector())
	if err != nil {
		t.Fatal(err)
	}
	secondID, err := st.Photos.AddPhotoWithFaces(ctx, domain.Photo{
		OriginPath: "/photos/second.jpg", TsStart: &day2, People: []string{"妈妈"},
	}, testPhotoVector(), []domain.Face{
		{Embedding: faceVector(), Box: [4]int{10, 10, 20, 20}, ModelVersion: domain.FaceEmbeddingModelVersion},
		{Embedding: faceVector(), Box: [4]int{50, 50, 60, 80}, ModelVersion: domain.FaceEmbeddingModelVersion},
	})
	if err != nil {
		t.Fatal(err)
	}
	people, err := st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 1 {
		t.Fatalf("应有一张人物卡：%+v, %v", people, err)
	}
	mom := people[0]
	if _, err := st.db.ExecContext(ctx, "UPDATE people_faces SET person_id=? WHERE photo_id=?", mom.ID, secondID); err != nil {
		t.Fatal(err)
	}

	people, err = st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 1 {
		t.Fatalf("应有一张人物卡：%+v, %v", people, err)
	}
	mom = people[0]
	if mom.Count != 2 || mom.LastPhotoAt == nil || !mom.LastPhotoAt.Equal(day2) {
		t.Fatalf("最近出现应为最新一张照片的时间：%+v", mom)
	}
	if mom.RepresentativePhotoID != secondID || mom.RepresentativePath != "/photos/second.jpg" {
		t.Fatalf("代表照片应取最新一张：%+v", mom)
	}
	if mom.RepresentativeFaceBox != [4]int{50, 50, 60, 80} {
		t.Fatalf("应选同照片里最大的该人物人脸框，得到 %v", mom.RepresentativeFaceBox)
	}

	if err := st.Photos.IgnorePerson(ctx, mom.ID, true); err != nil {
		t.Fatal(err)
	}
	if people, _ := st.Photos.ListPeople(ctx); len(people) != 0 {
		t.Fatalf("忽略后不应出现在可见人物：%+v", people)
	}
	ignored, err := st.Photos.ListIgnoredPeople(ctx)
	if err != nil || len(ignored) != 1 || !ignored[0].Ignored || ignored[0].ID != mom.ID {
		t.Fatalf("已忽略列表应返回并标 ignored：%+v, %v", ignored, err)
	}

	if err := st.Photos.TrashPhotos(ctx, []int64{secondID}); err != nil {
		t.Fatal(err)
	}
	if err := st.Photos.IgnorePerson(ctx, mom.ID, false); err != nil {
		t.Fatal(err)
	}
	people, err = st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 1 {
		t.Fatalf("恢复后应回到列表：%+v, %v", people, err)
	}
	mom = people[0]
	if mom.Count != 1 || mom.LastPhotoAt == nil || !mom.LastPhotoAt.Equal(day1) || mom.RepresentativePhotoID != firstID {
		t.Fatalf("最近删除的照片不应参与最近出现 / 代表照片：%+v", mom)
	}
	if mom.RepresentativeFaceBox != [4]int{} {
		t.Fatalf("新代表照片没有可用人脸框时应为零值：%v", mom.RepresentativeFaceBox)
	}
}

func faceVector() []float32 {
	v := make([]float32, domain.FaceEmbeddingDim)
	v[0] = 1
	return v
}

func TestUndoPeopleMergeRestoresBeforeState(t *testing.T) {
	st, ctx := newClusterStore(t)
	first, err := st.Photos.AddPhoto(ctx, domain.Photo{OriginPath: "/photos/shared.jpg", People: []string{"妈妈", "爸爸"}}, testPhotoVector())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Photos.AddPhoto(ctx, domain.Photo{OriginPath: "/photos/mom.jpg", People: []string{"妈妈"}}, testPhotoVector()); err != nil {
		t.Fatal(err)
	}
	third, err := st.Photos.AddPhotoWithFaces(ctx, domain.Photo{OriginPath: "/photos/dad.jpg", People: []string{"爸爸"}},
		testPhotoVector(), []domain.Face{{Embedding: faceVector(), Box: [4]int{1, 2, 3, 4}, ModelVersion: domain.FaceEmbeddingModelVersion}})
	if err != nil {
		t.Fatal(err)
	}
	people, _ := st.Photos.ListPeople(ctx)
	var momID, dadID int64
	for _, p := range people {
		switch p.Name {
		case "妈妈":
			momID = p.ID
		case "爸爸":
			dadID = p.ID
		}
	}
	if _, err := st.db.ExecContext(ctx, "UPDATE people_faces SET person_id=? WHERE photo_id=?", dadID, third); err != nil {
		t.Fatal(err)
	}
	faces, _ := st.Photos.ListFaceEmbeddings(ctx)
	if len(faces) != 1 {
		t.Fatalf("应有一个人脸：%+v", faces)
	}

	undo, err := st.Photos.MergePeopleWithUndo(ctx, []int64{dadID}, momID)
	if err != nil {
		t.Fatal(err)
	}
	merged, _ := st.Photos.ListPeople(ctx)
	if len(merged) != 1 || merged[0].Count != 3 {
		t.Fatalf("合并后妈妈应有 3 张：%+v", merged)
	}
	if facesAfter, _ := st.Photos.ListFaceEmbeddings(ctx); len(facesAfter) != 1 || facesAfter[0].PersonID.Int64 != momID {
		t.Fatalf("合并后脸应归到妈妈：%+v", facesAfter)
	}

	if err := st.Photos.UndoPeopleMerge(ctx, undo); err != nil {
		t.Fatal(err)
	}
	restored, err := st.Photos.ListPeople(ctx)
	if err != nil || len(restored) != 2 {
		t.Fatalf("撤销后应回到两位人物：%+v, %v", restored, err)
	}
	for _, p := range restored {
		if p.Name == "妈妈" && p.Count != 2 {
			t.Fatalf("妈妈的照片数应恢复为 2：%+v", p)
		}
		if p.Name == "爸爸" && p.Count != 2 {
			t.Fatalf("爸爸的照片数应恢复为 2：%+v", p)
		}
	}
	linkOwners := func(photoID int64) []int64 {
		t.Helper()
		rows, err := st.db.QueryContext(ctx, "SELECT person_id FROM source_people WHERE photo_id=? ORDER BY person_id", photoID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		return ids
	}
	sharedOwners := linkOwners(first)
	if !containsInt64(sharedOwners, momID) || !containsInt64(sharedOwners, dadID) {
		t.Fatalf("共同照片应同时恢复给两位：%v", sharedOwners)
	}
	if thirdOwners := linkOwners(third); containsInt64(thirdOwners, momID) || !containsInt64(thirdOwners, dadID) {
		t.Fatalf("撤销后爸爸独有的照片只应还给爸爸：%v", thirdOwners)
	}
	restoredFaces, _ := st.Photos.ListFaceEmbeddings(ctx)
	if len(restoredFaces) != 1 || restoredFaces[0].PersonID.Int64 != dadID {
		t.Fatalf("撤销后人脸应回到爸爸：%+v", restoredFaces)
	}
}

func TestListPeopleTogetherPicksMostFrequent(t *testing.T) {
	st, ctx := newClusterStore(t)
	for i := 0; i < 2; i++ {
		if _, err := st.Photos.AddPhoto(ctx, domain.Photo{OriginPath: "/photos/pair.jpg", People: []string{"妈妈", "爸爸"}}, testPhotoVector()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.Photos.AddPhoto(ctx, domain.Photo{OriginPath: "/photos/solo.jpg", People: []string{"妈妈"}}, testPhotoVector()); err != nil {
		t.Fatal(err)
	}
	people, _ := st.Photos.ListPeople(ctx)
	for _, p := range people {
		if p.Name == "妈妈" {
			if p.TogetherName != "爸爸" || p.TogetherCount != 2 {
				t.Fatalf("妈妈最常同框的人应是爸爸 ×2：%+v", p)
			}
		}
	}
}

func TestListPeopleTogetherExcludesTrash(t *testing.T) {
	st, ctx := newClusterStore(t)
	id, err := st.Photos.AddPhoto(ctx, domain.Photo{OriginPath: "/photos/pair.jpg", People: []string{"妈妈", "爸爸"}}, testPhotoVector())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Photos.TrashPhotos(ctx, []int64{id}); err != nil {
		t.Fatal(err)
	}
	people, _ := st.Photos.ListPeople(ctx)
	for _, p := range people {
		if p.TogetherName != "" || p.TogetherCount != 0 {
			t.Fatalf("最近删除的照片不应计入同框：%+v", p)
		}
	}
}
