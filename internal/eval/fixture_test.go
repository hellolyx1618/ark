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
