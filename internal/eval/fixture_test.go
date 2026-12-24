package eval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hellolyx1618/ark/internal/contextfiles"
)

func TestNewEnvSeedsIsolatedFixture(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	fixtures, err := LoadFixtures(filepath.Join("..", "..", "evals", "fixtures"))
	if err != nil {
		t.Fatal(err)
	}
	fixture := fixtures["basic"]
	env, err := NewEnv(context.Background(), "fixture-test", fixture, ModelOptions{})
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = env.Close()
		}
	}()

	if env.SessionID == "" || env.SessionDir == "" {
		t.Fatal("会话没有创建")
	}
	if !strings.HasPrefix(env.SessionDir, env.Paths.WorkspaceDir) {
		t.Fatalf("会话目录不在隔离工作区内：%s", env.SessionDir)
	}
	if _, err := os.Stat(filepath.Join(env.SessionDir, "notes", "travel.md")); err != nil {
		t.Fatal(err)
	}
	memory, err := env.ContextFiles.Read(contextfiles.Memory)
	if err != nil || !strings.Contains(memory, "桂花") {
		t.Fatalf("fixture memory 没有写入：%q / %v", memory, err)
	}
	if len(env.PhotoIDs) != 4 {
		t.Fatalf("照片 fixture 应写 4 张，实际 %d", len(env.PhotoIDs))
	}

	ctx := context.Background()
	hits, err := env.Photos.Search(ctx, "我结婚时的婚纱照", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 || !strings.Contains(hits[0].Caption, "婚纱") {
		t.Fatalf("关键词检索应命中婚纱照：%+v", hits)
	}
	none, err := env.Photos.Search(ctx, "沙漠里骑骆驼", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("无关键词的查询不应命中照片：%+v", none)
	}
	people, err := env.Photos.PhotosForPerson(ctx, "阿青")
	if err != nil {
		t.Fatal(err)
	}
	if len(people) != 3 {
		t.Fatalf("阿青应出现在 3 张照片里，实际 %d", len(people))
	}

	tempDir := env.tempDir
	if err := env.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	if _, err := os.Stat(tempDir); !os.IsNotExist(err) {
		t.Fatalf("Close 应删除临时目录：%v", err)
	}
	if _, err := os.Stat(env.Paths.RootDir); !os.IsNotExist(err) {
		t.Fatalf("Close 应删除隔离数据根目录：%v", err)
	}
}

func TestNewEnvSeedsDemoLibraryOwnerAndOrigin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	fixtures, err := LoadFixtures(filepath.Join("..", "..", "evals", "fixtures"))
	if err != nil {
		t.Fatal(err)
	}
	fixture, ok := fixtures["demo"]
	if !ok {
		t.Fatal("缺少 demo fixture")
	}
	env, err := NewEnv(context.Background(), "demo-fixture-test", fixture, ModelOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer env.Close()

	if len(env.PhotoIDs) != 34 {
		t.Fatalf("demo 照片 fixture 应写 34 张，实际 %d", len(env.PhotoIDs))
	}
	ownerID, ok := env.ContextFiles.OwnerPersonID()
	if !ok || ownerID == 0 {
		t.Fatal("demo fixture 应写入本人绑定")
	}
	people, err := env.Photos.ListPeople(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ownerName string
	for _, person := range people {
		if person.ID == ownerID {
			ownerName = person.Name
		}
	}
	if ownerName != "我" {
		t.Fatalf("本人绑定应指向“我”，实际 %q", ownerName)
	}

	ctx := context.Background()
	hits, err := env.Photos.Search(ctx, "我结婚时的婚纱照", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("婚纱照检索应命中 2 张，实际 %d", len(hits))
	}
	containsOrigin := false
	for _, hit := range hits {
		if hit.OriginPath == "2T7A0636.jpg" {
			containsOrigin = true
		}
	}
	if !containsOrigin {
		t.Fatalf("检索结果应保留照片文件名：%+v", hits)
	}
	mine, err := env.Photos.PhotosForPerson(ctx, "我")
	if err != nil {
		t.Fatal(err)
	}
	if len(mine) == 0 {
		t.Fatal("“我”应关联到 demo 库里的照片")
	}
}
