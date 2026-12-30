package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultsAndDerivedPaths(t *testing.T) {
	t.Setenv(envRootDir, "")
	t.Setenv(envWorkspaceDir, "")
	paths, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".myark"); paths.RootDir != want {
		t.Errorf("RootDir = %q，期望 %q", paths.RootDir, want)
	}
	if want := filepath.Join(home, "MyArk"); paths.WorkspaceDir != want {
		t.Errorf("WorkspaceDir = %q，期望 %q", paths.WorkspaceDir, want)
	}
	for got, want := range map[string]string{
		paths.ModelsDir():          filepath.Join(paths.RootDir, "models"),
		paths.DBFile():             filepath.Join(paths.RootDir, "ark.db"),
		paths.PersonaDir():         filepath.Join(paths.RootDir, "persona"),
		paths.MemoriesDir():        filepath.Join(paths.RootDir, "memories"),
		paths.SessionsDir():        filepath.Join(paths.RootDir, "sessions"),
		paths.OriginalsDir():       filepath.Join(paths.WorkspaceDir, "originals"),
		paths.LangfuseConfigFile(): filepath.Join(paths.RootDir, "langfuse.json"),
		paths.PolicyFile():         filepath.Join(paths.RootDir, "policy.json"),
	} {
		if got != want {
			t.Errorf("派生目录 = %q，期望 %q", got, want)
		}
	}
}

func TestLoadOverridesAndEnsure(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root")
	workspace := filepath.Join(t.TempDir(), "workspace")
	t.Setenv(envRootDir, root)
	t.Setenv(envWorkspaceDir, workspace)
	paths, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if paths.RootDir != root || paths.WorkspaceDir != workspace {
		t.Fatalf("Load() = %+v", paths)
	}
	if want := filepath.Join(root, "models"); paths.ModelsDir() != want {
		t.Errorf("ModelsDir 应从 RootDir 派生：%q", paths.ModelsDir())
	}
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		t.Fatalf("Ensure 应创建 RootDir：%v", err)
	}
	if _, err := os.Stat(workspace); !os.IsNotExist(err) {
		t.Errorf("Ensure 不应提前创建工作区目录：%v", err)
	}
}

func TestControlFiles(t *testing.T) {
	paths := Paths{RootDir: filepath.Join(t.TempDir(), ".myark")}
	got := make(map[string]bool)
	for _, file := range paths.ControlFiles() {
		got[file] = true
	}
	db := paths.DBFile()
	for _, want := range []string{
		paths.AllowlistFile(),
		paths.PolicyFile(),
		paths.MCPFile(),
		paths.MCPOAuthFile(),
		paths.LangfuseConfigFile(),
		db, db + "-wal", db + "-shm", db + "-journal",
	} {
		if !got[want] {
			t.Errorf("ControlFiles 缺少 %s", want)
		}
	}
	if len((Paths{}).ControlFiles()) != 0 {
		t.Fatal("空 RootDir 不应返回控制面文件")
	}
}
