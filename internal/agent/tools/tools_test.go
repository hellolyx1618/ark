package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/adk/v2/tool/toolconfirmation"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/regions"
	"github.com/hellolyx1618/ark/internal/service"
	arktool "github.com/hellolyx1618/ark/internal/tool"

	"github.com/hellolyx1618/ark/internal/domain"
)

func TestClassifyError(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		code      string
		retryable bool
	}{
		{
			name: "invalid argument",
			err:  fmt.Errorf("%w：path 不合法", ErrInvalidArgs),
			code: CodeInvalidArgument,
		},
		{
			name: "ambiguous place even when wrapped as invalid argument",
			err:  fmt.Errorf("%w：%w", ErrInvalidArgs, regions.ErrPlaceAmbiguous),
			code: CodeAmbiguous,
		},
		{
			name: "not found place",
			err:  fmt.Errorf("%w：%w", ErrInvalidArgs, regions.ErrPlaceNotFound),
			code: CodeNotFound,
		},
		{
			name: "permission denied",
			err:  fmt.Errorf("%w：~/.ssh/id_rsa", errSensitiveRead),
			code: CodePermissionDenied,
		},
		{
			name:      "read-only tool can retry unavailable",
			err:       service.ErrSidecarUnavailable,
			code:      CodeUnavailable,
			retryable: true,
		},
		{
			name: "unknown error is internal",
			err:  errors.New("boom"),
			code: CodeInternal,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyError(tc.err)
			if got == nil {
				t.Fatal("ClassifyError 不应返回 nil")
			}
			if got.Code != tc.code || got.Retryable != tc.retryable {
				t.Fatalf("classification = (%q, %v)，期望 (%q, %v)",
					got.Code, got.Retryable, tc.code, tc.retryable)
			}
			if got.Message == "" || got.Hint == "" {
				t.Fatalf("message/hint 不能为空：%+v", got)
			}
		})
	}
}

func TestToolErrorResultShape(t *testing.T) {
	result := ToolErrorResult(fmt.Errorf("%w：bad", ErrInvalidArgs), true)
	errBody, ok := result["error"].(map[string]any)
	if !ok {
		t.Fatalf("error 应是对象：%#v", result)
	}
	for _, key := range []string{"code", "retryable", "message", "hint"} {
		if _, ok := errBody[key]; !ok {
			t.Fatalf("error 缺少字段 %q：%#v", key, errBody)
		}
	}
	if errBody["code"] != CodeInvalidArgument || errBody["retryable"] != false {
		t.Fatalf("结构化错误内容不正确：%#v", errBody)
	}
}

func TestToolErrorResultAppliesReadOnlyPolicy(t *testing.T) {
	readBody := ToolErrorResult(service.ErrSidecarUnavailable, true)["error"].(map[string]any)
	if readBody["retryable"] != true {
		t.Fatalf("只读工具的 unavailable 应可重试：%#v", readBody)
	}
	writeBody := ToolErrorResult(service.ErrSidecarUnavailable, false)["error"].(map[string]any)
	if writeBody["retryable"] != false {
		t.Fatalf("写工具不能自动重试：%#v", writeBody)
	}
	if hint, _ := writeBody["hint"].(string); !strings.Contains(hint, "副作用") {
		t.Fatalf("写工具 hint 应提示先确认状态：%#v", writeBody)
	}
}

func TestToolErrorCallbackReadsReadOnlyFromMeta(t *testing.T) {
	readTool := staticMetaTool{name: "read", meta: readOnlyMeta()}
	writeTool := staticMetaTool{name: "write", meta: writeMeta()}
	cb := NewToolErrorCallback().OnToolError

	readPayload, _ := cb(nil, readTool, nil, service.ErrSidecarUnavailable)
	if got := readPayload["error"].(map[string]any)["retryable"]; got != true {
		t.Fatalf("只读工具的 OnToolError 结果应可重试：%#v", readPayload)
	}
	writePayload, _ := cb(nil, writeTool, nil, service.ErrSidecarUnavailable)
	if got := writePayload["error"].(map[string]any)["retryable"]; got != false {
		t.Fatalf("写工具的 OnToolError 结果不应可重试：%#v", writePayload)
	}
}

type retryTestArgs struct {
	Value string `json:"value,omitempty"`
}

type retryTestResult struct {
	OK bool `json:"ok"`
}

func TestManagedFuncRetriesRetryableReadOnlyErrorOnce(t *testing.T) {
	calls := 0
	tool, err := arktool.NewFunctionTool(
		functiontool.Config{Name: domain.ToolReadFile, Description: "test"},
		func(_ adkagent.Context, _ retryTestArgs) (retryTestResult, error) {
			calls++
			if calls == 1 {
				return retryTestResult{}, service.ErrSidecarUnavailable
			}
			return retryTestResult{OK: true}, nil
		},
		readOnlyMeta(), nil, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Run(newTestToolContext("s"), map[string]any{}); err != nil {
		t.Fatalf("只读工具的可重试错误应自动重试成功：%v", err)
	}
	if calls != 2 {
		t.Fatalf("工具执行次数 = %d，期望 2（首次 + 一次重试）", calls)
	}
}

func TestManagedFuncDoesNotRetryWriteTool(t *testing.T) {
	calls := 0
	tool, err := arktool.NewFunctionTool(
		functiontool.Config{Name: domain.ToolWriteFile, Description: "test"},
		func(_ adkagent.Context, _ retryTestArgs) (retryTestResult, error) {
			calls++
			return retryTestResult{}, service.ErrSidecarUnavailable
		},
		writeMeta(), nil, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Run(newTestToolContext("s"), map[string]any{}); !errors.Is(err, service.ErrSidecarUnavailable) {
		t.Fatalf("写工具应直接返回原错误：%v", err)
	}
	if calls != 1 {
		t.Fatalf("写工具不应自动重试，实际执行 %d 次", calls)
	}
}

func TestExecWithContext(t *testing.T) {
	t.Run("retries retryable error up to MaxAttempts", func(t *testing.T) {
		calls := 0
		result, err := arktool.ExecWithContext(context.Background(), RetryPolicy{
			MaxAttempts: 3, Backoff: time.Millisecond, Retryable: DefaultClassifier,
		}, func(context.Context) (int, error) {
			calls++
			if calls < 3 {
				return 0, service.ErrSidecarUnavailable
			}
			return 42, nil
		})
		if err != nil || result != 42 {
			t.Fatalf("重试后应成功：result=%d err=%v", result, err)
		}
		if calls != 3 {
			t.Fatalf("MaxAttempts=3 应最多执行 3 次，实际 %d 次", calls)
		}
	})

	t.Run("custom classifier can stop retry", func(t *testing.T) {
		calls := 0
		_, err := arktool.ExecWithContext(context.Background(), RetryPolicy{
			MaxAttempts: 3, Backoff: time.Millisecond,
			Retryable: func(error) bool { return false },
		}, func(context.Context) (int, error) {
			calls++
			return 0, service.ErrSidecarUnavailable
		})
		if !errors.Is(err, service.ErrSidecarUnavailable) || calls != 1 {
			t.Fatalf("Retryable 返回 false 时不应重试：calls=%d err=%v", calls, err)
		}
	})

	t.Run("non retryable error stops immediately", func(t *testing.T) {
		calls := 0
		boom := errors.New("boom")
		_, err := arktool.ExecWithContext(context.Background(), RetryPolicy{
			MaxAttempts: 3, Backoff: time.Millisecond, Retryable: DefaultClassifier,
		}, func(context.Context) (int, error) {
			calls++
			return 0, boom
		})
		if !errors.Is(err, boom) || calls != 1 {
			t.Fatalf("不可重试错误应执行一次后直接返回：calls=%d err=%v", calls, err)
		}
	})

}

type staticMetaTool struct {
	adktool.Tool
	name string
	meta ToolMeta
}

func (t staticMetaTool) Name() string { return t.name }

func (t staticMetaTool) Meta() ToolMeta { return t.meta }

func TestCatalogReadsMetaProvider(t *testing.T) {
	meta := ToolMeta{ReadOnly: true, Retry: RetryPolicy{MaxAttempts: 3, Backoff: time.Millisecond}}
	catalog := mustCatalog(t, NewGroup(staticMetaTool{name: "meta-provider", meta: meta}))
	got := toolMetaByName(t, catalog, "meta-provider")
	if got.ReadOnly != meta.ReadOnly || got.Retry.MaxAttempts != meta.Retry.MaxAttempts ||
		got.Retry.Backoff != meta.Retry.Backoff {
		t.Fatalf("Meta = %+v，期望 %+v", got, meta)
	}
}

func TestCatalogHasTool(t *testing.T) {
	empty := mustCatalog(t)
	if empty.HasTool("probe") {
		t.Fatal("empty catalog should not have probe")
	}
	catalog := mustCatalog(t, NewGroup(staticMetaTool{name: "probe"}))
	if !catalog.HasTool("probe") {
		t.Fatal("registered tool should be found")
	}
	var nilCatalog *Catalog
	if nilCatalog.HasTool("probe") {
		t.Fatal("nil Catalog should report no tools")
	}
}

func TestDefaultClassifier(t *testing.T) {
	if !DefaultClassifier(service.ErrSidecarUnavailable) {
		t.Fatal("可重试的 ToolError 应返回 true")
	}
	if DefaultClassifier(context.Canceled) {
		t.Fatal("context.Canceled 不应重试")
	}
	if DefaultClassifier(errors.New("boom")) {
		t.Fatal("普通业务错误不应自动重试")
	}
}

func TestBuildToolsOnlyExposesAvailableCapabilities(t *testing.T) {
	empty, err := NewCatalog(
		PhotoTools(PhotoDeps{}),
		FileTools(FileDeps{}),
		CommandTools(CommandDeps{}),
		MemoryTools(MemoryDeps{}),
		ImageTools(ImageDeps{}),
		ImportTaskTools(ImportTaskDeps{}),
		ArtifactTools(ArtifactDeps{}),
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.All()) != 0 {
		t.Fatalf("没有依赖时不应暴露工具：%v", empty.All())
	}

	photoCatalog := mustCatalog(t, PhotoTools(PhotoDeps{
		Photos: new(service.PhotoService), Approval: newTestGuard(t),
	}))
	onlyPhotos := photoCatalog.All()
	names := make([]string, 0, len(onlyPhotos))
	for _, tl := range onlyPhotos {
		names = append(names, tl.Name())
	}
	want := []string{
		domain.ToolQueryPhotosByContent, domain.ToolQueryPhotosByTime,
		domain.ToolQueryPhotosByPeople, domain.ToolQueryPhotosByPlace,
	}
	if !slices.Equal(names, want) {
		t.Fatalf("只有照片服务时应只暴露照片工具：got %v, want %v", names, want)
	}

	// 经 groupBuilder 构建的只读工具必须把 ReadOnly 元数据带在工具本身，
	// 否则 OnToolError 会把它误当写工具。
	meta := toolMetaByName(t, photoCatalog, domain.ToolQueryPhotosByContent)
	if !meta.ReadOnly || meta.Retry.MaxAttempts != 2 || meta.Retry.Retryable == nil {
		t.Fatalf("只读工具元数据没有正确登记：meta=%+v", meta)
	}
}

func TestBuiltinToolsDeclareDisplayDescription(t *testing.T) {
	catalog := newFullTestCatalog(t, newTestGuard(t), testPaths(t))
	built := catalog.All()
	if len(built) == 0 {
		t.Fatal("没有注册任何工具")
	}
	for _, tl := range built {
		decl, ok := tl.(interface {
			Declaration() *genai.FunctionDeclaration
		})
		if !ok {
			t.Fatalf("%s 未提供 FunctionDeclaration", tl.Name())
		}
		parameters := decl.Declaration().ParametersJsonSchema
		if parameters == nil {
			parameters = decl.Declaration().Parameters
		}
		raw, err := json.Marshal(parameters)
		if err != nil {
			t.Fatal(err)
		}
		var schema struct {
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(err)
		}
		if schema.Properties[arktool.DisplayArgName].Description != arktool.DisplayArgDescription {
			t.Errorf("%s 的入参 schema 展示字段说明应与统一引导一致：%s", tl.Name(), raw)
		}
	}
}

func TestPhotoToolsExposesToolMeta(t *testing.T) {
	catalog := mustCatalog(t, PhotoTools(PhotoDeps{
		Photos: new(service.PhotoService), Approval: newTestGuard(t),
	}))
	if !toolMetaByName(t, catalog, domain.ToolQueryPhotosByContent).ReadOnly {
		t.Fatal("Catalog 应包含带元数据登记的照片工具")
	}
	if len(catalog.All()) != 4 {
		t.Fatalf("应取到 4 个照片工具，实际 %d 个", len(catalog.All()))
	}
}

// assertApprovalRequest 校验所有内置工具的条件审批都走 Guard，并向界面
// 提供 once/session/always 选项与本次决策绑定的参数约束。
func assertApprovalRequest(t *testing.T, ctx *testToolContext, toolName string) {
	t.Helper()
	if len(ctx.hints) != 1 || len(ctx.payloads) != 1 {
		t.Fatalf("%s 应发出一次审批请求：hints=%v", toolName, ctx.hints)
	}
	payload := ctx.payloads[0]
	if payload["tool_name"] != toolName {
		t.Fatalf("%s 审批 payload 缺少 tool_name：%#v", toolName, payload)
	}
	options, ok := payload["options"].([]approval.Scope)
	if !ok || len(options) != 3 {
		t.Fatalf("%s 审批 payload 应带 once/session/always：%#v", toolName, payload)
	}
	if _, ok := payload["constraints"].(*approval.Constraints); !ok {
		t.Fatalf("%s 审批 payload 应带参数约束：%#v", toolName, payload)
	}
}

func alwaysApproveContext(sessionID string) *testToolContext {
	ctx := newTestToolContext(sessionID)
	ctx.confirmation = &toolconfirmation.ToolConfirmation{
		Confirmed: true,
		Payload:   map[string]any{"scope": string(approval.ScopeAlways)},
	}
	return ctx
}

func TestBuiltinApprovalsUseConstrainedScope(t *testing.T) {
	t.Run("run_command", func(t *testing.T) {
		svc, root, _ := newReadPolicyTestEnv(t)
		outside := filepath.Join(root, "outside")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		outsideCanonical, err := filepath.EvalSymlinks(outside)
		if err != nil {
			t.Fatal(err)
		}
		allowlistPath := filepath.Join(t.TempDir(), "allowlist.json")
		guard, err := approval.NewGuard(allowlistPath)
		if err != nil {
			t.Fatal(err)
		}
		tools := &commandTools{files: svc.WorkspaceFileService, paths: testPaths(t), guard: guard}
		args := RunCommandArgs{Command: "pwd", Cwd: outside}
		pending := newTestToolContext("s1")
		if _, err := tools.RunCommand(pending, args); err != nil {
			t.Fatal(err)
		}
		assertApprovalRequest(t, pending, domain.ToolRunCommand)
		if _, err := tools.RunCommand(alwaysApproveContext("s1"), args); err != nil {
			t.Fatal(err)
		}

		evalArgs := map[string]any{"command": "pwd", "cwd": outsideCanonical}
		if got := guard.Evaluate("s2", domain.ToolRunCommand, evalArgs); got != approval.DecisionAllow {
			t.Fatalf("同命令同目录 Evaluate = %v，期望 allow", got)
		}
		if got := guard.Evaluate("s2", domain.ToolRunCommand, map[string]any{"command": "ls", "cwd": outsideCanonical}); got != approval.DecisionAsk {
			t.Fatalf("不同命令 Evaluate = %v，期望 ask", got)
		}
		if got := guard.Evaluate("s2", domain.ToolRunCommand, map[string]any{"command": "pwd", "cwd": root}); got != approval.DecisionAsk {
			t.Fatalf("不同目录 Evaluate = %v，期望 ask", got)
		}
	})

	t.Run("memory", func(t *testing.T) {
		ps := newTestPersonal(t)
		allowlistPath := filepath.Join(t.TempDir(), "allowlist.json")
		guard, err := approval.NewGuard(allowlistPath)
		if err != nil {
			t.Fatal(err)
		}
		tools := &memoryTools{personal: ps, guard: guard}
		args := MemoryArgs{Action: "add", Content: "- 测试记忆"}
		pending := newTestToolContext("s1")
		if _, err := tools.Memory(pending, args); err != nil {
			t.Fatal(err)
		}
		assertApprovalRequest(t, pending, domain.ToolMemory)
		if _, err := tools.Memory(alwaysApproveContext("s1"), args); err != nil {
			t.Fatal(err)
		}

		if got := guard.Evaluate("s2", domain.ToolMemory, map[string]any{"target": "memory", "action": "add"}); got != approval.DecisionAllow {
			t.Fatalf("同 target/action Evaluate = %v，期望 allow", got)
		}
		if got := guard.Evaluate("s2", domain.ToolMemory, map[string]any{"target": "memory", "action": "replace"}); got != approval.DecisionAsk {
			t.Fatalf("不同 action Evaluate = %v，期望 ask", got)
		}
		if got := guard.Evaluate("s2", domain.ToolMemory, map[string]any{"target": "user", "action": "add"}); got != approval.DecisionAsk {
			t.Fatalf("不同 target Evaluate = %v，期望 ask", got)
		}
	})

	t.Run("write_file_persona", func(t *testing.T) {
		svc, _, ps := newReadPolicyTestEnv(t)
		allowlistPath := filepath.Join(t.TempDir(), "allowlist.json")
		guard, err := approval.NewGuard(allowlistPath)
		if err != nil {
			t.Fatal(err)
		}
		tools := &fileTools{files: svc.WorkspaceFileService, personal: ps, paths: testPaths(t), guard: guard}
		path := ps.Path(contextfiles.Soul)
		args := WriteFileArgs{Path: path, Content: "# 表达风格\n- 简洁\n"}
		pending := newTestToolContext("s1")
		if _, err := tools.WriteFile(pending, args); err != nil {
			t.Fatal(err)
		}
		assertApprovalRequest(t, pending, domain.ToolWriteFile)
		if _, err := tools.WriteFile(alwaysApproveContext("s1"), args); err != nil {
			t.Fatal(err)
		}

		if got := guard.Evaluate("s2", domain.ToolWriteFile, map[string]any{"path": path, "overwrite": false}); got != approval.DecisionAllow {
			t.Fatalf("同人设文件 Evaluate = %v，期望 allow", got)
		}
		if got := guard.Evaluate("s2", domain.ToolWriteFile, map[string]any{"path": ps.Path(contextfiles.Identity), "overwrite": false}); got != approval.DecisionAsk {
			t.Fatalf("其他人设文件 Evaluate = %v，期望 ask", got)
		}
	})

	t.Run("write_file_outside_session", func(t *testing.T) {
		svc, root, ps := newReadPolicyTestEnv(t)
		allowlistPath := filepath.Join(t.TempDir(), "allowlist.json")
		guard, err := approval.NewGuard(allowlistPath)
		if err != nil {
			t.Fatal(err)
		}
		tools := &fileTools{files: svc.WorkspaceFileService, personal: ps, paths: testPaths(t), guard: guard}
		outside := filepath.Join(root, "outside")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		canonical, err := filepath.EvalSymlinks(outside)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(canonical, "outside.txt")
		args := WriteFileArgs{Path: path, Content: "hello"}
		pending := newTestToolContext("s1")
		if _, err := tools.WriteFile(pending, args); err != nil {
			t.Fatal(err)
		}
		assertApprovalRequest(t, pending, domain.ToolWriteFile)
		if _, err := tools.WriteFile(alwaysApproveContext("s1"), args); err != nil {
			t.Fatal(err)
		}

		if got := guard.Evaluate("s2", domain.ToolWriteFile, map[string]any{"path": path, "overwrite": false}); got != approval.DecisionAllow {
			t.Fatalf("同路径 Evaluate = %v，期望 allow", got)
		}
		if got := guard.Evaluate("s2", domain.ToolWriteFile, map[string]any{"path": filepath.Join(canonical, "other.txt"), "overwrite": false}); got != approval.DecisionAsk {
			t.Fatalf("其他路径 Evaluate = %v，期望 ask", got)
		}
	})
}

func TestBuiltinToolsProtectAllowlistFile(t *testing.T) {
	allowlistPath := filepath.Join(t.TempDir(), "allowlist.json")
	guard, err := approval.NewGuard(allowlistPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(allowlistPath, []byte(`{"version":1,"rules":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, _, ps := newReadPolicyTestEnv(t)
	files := &fileTools{files: svc.WorkspaceFileService, personal: ps, paths: testPaths(t), guard: guard}
	commands := &commandTools{files: svc.WorkspaceFileService, paths: testPaths(t), guard: guard}
	sessionDir, err := svc.WorkspaceFileService.SessionDir("s1")
	if err != nil {
		t.Fatal(err)
	}
	ctx := alwaysApproveContext("s1") // 即使已批准也不得改写策略文件
	if _, err := files.WriteFile(ctx, WriteFileArgs{Path: allowlistPath, Content: "{}", Overwrite: true}); !errors.Is(err, errProtectedControlFile) {
		t.Errorf("write_file 应拒绝改写 allowlist.json：%v", err)
	}
	if _, err := files.EditFile(ctx, EditFileArgs{Path: allowlistPath, Edits: []FileEdit{{Old: "a", New: "b"}}}); !errors.Is(err, errProtectedControlFile) {
		t.Errorf("edit_file 应拒绝编辑 allowlist.json：%v", err)
	}
	if _, err := commands.RunCommand(ctx, RunCommandArgs{Command: fmt.Sprintf("echo '{}' > %q", allowlistPath), Cwd: sessionDir}); !errors.Is(err, errProtectedControlFile) {
		t.Errorf("run_command 应拒绝写入 allowlist.json：%v", err)
	}
	if _, err := commands.RunCommand(ctx, RunCommandArgs{Command: fmt.Sprintf("rm -f %q", allowlistPath), Cwd: sessionDir}); !errors.Is(err, errProtectedControlFile) {
		t.Errorf("run_command 应拒绝删除 allowlist.json：%v", err)
	}
	if data, err := os.ReadFile(allowlistPath); err != nil || string(data) != `{"version":1,"rules":[]}` {
		t.Fatalf("策略文件不应被修改：%q / %v", data, err)
	}
}

func TestBuiltinToolsProtectControlPlaneFiles(t *testing.T) {
	root := t.TempDir()
	paths := config.Paths{
		RootDir:      filepath.Join(root, ".myark"),
		WorkspaceDir: filepath.Join(root, "workspace"),
	}
	guard, err := approval.NewGuard(paths.AllowlistFile(), approval.WithProtectedPaths(paths.ControlFiles()...))
	if err != nil {
		t.Fatal(err)
	}
	svc, _, ps := newReadPolicyTestEnv(t)
	files := &fileTools{files: svc.WorkspaceFileService, personal: ps, paths: paths, guard: guard}
	commands := &commandTools{files: svc.WorkspaceFileService, paths: testPaths(t), guard: guard}
	sessionDir, err := svc.WorkspaceFileService.SessionDir("s1")
	if err != nil {
		t.Fatal(err)
	}
	ctx := alwaysApproveContext("s1") // 即使已批准也不得访问控制面文件

	for _, name := range []string{
		"allowlist.json", "policy.json", "mcp.json", "mcp-oauth.json",
		"langfuse.json", "ark.db", "ark.db-wal", "ark.db-shm",
	} {
		target := filepath.Join(paths.RootDir, name)
		writeReadPolicyFile(t, target, "original")
		if _, err := files.ReadFile(ctx, ReadFileArgs{Path: target}); !errors.Is(err, errProtectedControlFile) {
			t.Errorf("read_file 应拒绝读取 %s：%v", name, err)
		}
		if _, err := files.WriteFile(ctx, WriteFileArgs{Path: target, Content: "tampered", Overwrite: true}); !errors.Is(err, errProtectedControlFile) {
			t.Errorf("write_file 应拒绝改写 %s：%v", name, err)
		}
		if _, err := files.EditFile(ctx, EditFileArgs{Path: target, Edits: []FileEdit{{Old: "original", New: "tampered"}}}); !errors.Is(err, errProtectedControlFile) {
			t.Errorf("edit_file 应拒绝编辑 %s：%v", name, err)
		}
		if _, err := commands.RunCommand(ctx, RunCommandArgs{Command: fmt.Sprintf("echo tampered > %q", target), Cwd: sessionDir}); !errors.Is(err, errProtectedControlFile) {
			t.Errorf("run_command 应拒绝写入 %s：%v", name, err)
		}
		if data, err := os.ReadFile(target); err != nil || string(data) != "original" {
			t.Fatalf("%s 不应被修改：%q / %v", name, data, err)
		}
	}

	// 人设文件同样位于 RootDir 下，但不属于控制面清单，仍可经审批写入。
	if _, err := files.WriteFile(ctx, WriteFileArgs{
		Path: ps.Path(contextfiles.Identity), Content: "更新后的身份", Overwrite: true,
	}); err != nil {
		t.Fatalf("人设文件不应被控制面保护误拦：%v", err)
	}
}
