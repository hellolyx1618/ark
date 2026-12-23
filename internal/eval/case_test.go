package eval

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStarterCasesAndFixturesLoad(t *testing.T) {
	cases, err := LoadCases(filepath.Join("..", "..", "evals", "cases"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) < 10 {
		t.Fatalf("起步评测集用例太少：%d", len(cases))
	}
	fixtures, err := LoadFixtures(filepath.Join("..", "..", "evals", "fixtures"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if c.Fixture == "" {
			continue
		}
		if _, ok := fixtures[c.Fixture]; !ok {
			t.Errorf("用例 %s 引用了不存在的 fixture %q", c.ID, c.Fixture)
		}
	}
	if _, ok := fixtures["basic"]; !ok {
		t.Fatal("缺少 basic fixture")
	}
}

func TestLoadCasesDefaultsSuiteAndRejectsDuplicates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "demo.jsonl")
	data := `{"id":"a","prompt":"你好"}` + "\n" +
		`{"id":"b","prompt":"再见","approvals":["reject"]}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cases, err := LoadCases(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 2 || cases[0].Suite != "demo" || cases[1].Suite != "demo" {
		t.Fatalf("suite 默认值不正确：%+v", cases)
	}

	dup := filepath.Join(dir, "dup.jsonl")
	if err := os.WriteFile(dup, []byte(`{"id":"a","prompt":"x"}`+"\n"+`{"id":"a","prompt":"y"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCases(dup); err == nil {
		t.Fatal("重复用例 ID 应报错")
	}
}

func TestCaseValidateRejectsBadApproval(t *testing.T) {
	c := Case{ID: "x", Prompt: "hi", Approvals: []string{"maybe"}}
	if err := c.Validate(); err == nil {
		t.Fatal("非法审批决定应被拒绝")
	}
}
