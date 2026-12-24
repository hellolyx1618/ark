package originals

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsEphemeral(t *testing.T) {
	photosProvider := "/private/var/folders/85/abc/T/TemporaryItems/com.apple.Photos.NSItemProvider/uuid=x.jpeg/IMG_0001.jpeg"
	cases := []struct {
		path string
		want bool
	}{
		{photosProvider, true},
		{"/private/tmp/photo.jpg", true},
		{"/tmp/photo.jpg", true},
		{filepath.Join(os.TempDir(), "photo.jpg"), true},
		{"/Users/example/Downloads/photos/IMG_0001.jpg", false},
		{"/Users/example/MyArk/originals/IMG_0001.jpg", false},
	}
	for _, tc := range cases {
		if got := IsEphemeral(tc.path); got != tc.want {
			t.Errorf("IsEphemeral(%q) = %v，期望 %v", tc.path, got, tc.want)
		}
	}
}

func TestStashCopiesAndReusesSameContent(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := filepath.Join(t.TempDir(), "originals")
	src := filepath.Join(srcDir, "IMG_0001.jpeg")
	if err := os.WriteFile(src, []byte("first image"), 0o644); err != nil {
		t.Fatal(err)
	}
	stable, err := Stash(src, dstDir)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dstDir, "IMG_0001.jpeg"); stable != want {
		t.Fatalf("Stash 返回 %q，期望 %q", stable, want)
	}
	data, err := os.ReadFile(stable)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "first image" {
		t.Fatalf("复制内容不对：%q", data)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("原件应保持不变：%v", err)
	}

	again, err := Stash(src, dstDir)
	if err != nil {
		t.Fatal(err)
	}
	if again != stable {
		t.Fatalf("相同内容应复用同一个文件：%q vs %q", again, stable)
	}
}

func TestStashKeepsBothSameNamedDifferentFiles(t *testing.T) {
	dstDir := filepath.Join(t.TempDir(), "originals")
	dir1, dir2 := t.TempDir(), t.TempDir()
	src1 := filepath.Join(dir1, "IMG_0001.jpg")
	src2 := filepath.Join(dir2, "IMG_0001.jpg")
	if err := os.WriteFile(src1, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src2, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	first, err := Stash(src1, dstDir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Stash(src2, dstDir)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("同名不同内容不应覆盖：%q", first)
	}
	if filepath.Base(first) != "IMG_0001.jpg" {
		t.Fatalf("第一个文件应保留原名：%q", first)
	}
	if filepath.Base(second) == "IMG_0001.jpg" {
		t.Fatalf("第二个同名文件应加区分后缀：%q", second)
	}
	for path, want := range map[string]string{first: "one", second: "two"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != want {
			t.Fatalf("%s 内容为 %q，期望 %q", path, data, want)
		}
	}
}
