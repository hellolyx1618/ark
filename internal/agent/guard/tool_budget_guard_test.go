package guard

import "testing"

func TestCallKeyIgnoresMapOrderAndSeparatesToolNames(t *testing.T) {
	a := callKey("read_file", map[string]any{"path": "/tmp/a", "opts": map[string]any{"x": 1, "y": 2}})
	b := callKey("read_file", map[string]any{"opts": map[string]any{"y": 2, "x": 1}, "path": "/tmp/a"})
	if a != b {
		t.Fatal("相同工具和参数的调用指纹应一致（不受 map 键顺序影响）")
	}
	if c := callKey("read_file", map[string]any{"path": "/tmp/b", "opts": map[string]any{"x": 1, "y": 2}}); a == c {
		t.Fatal("参数不同的调用指纹应不同")
	}
	if d := callKey("write_file", map[string]any{"path": "/tmp/a", "opts": map[string]any{"x": 1, "y": 2}}); a == d {
		t.Fatal("工具名不同的调用指纹应不同")
	}
}
