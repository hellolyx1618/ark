package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"time"

	"golang.org/x/sync/errgroup"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/artifact"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/adk/v2/tool/toolutils"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/domain"
	arktool "github.com/hellolyx1618/ark/internal/tool"
	"github.com/hellolyx1618/ark/internal/utils"
)

// ListArtifactsArgs 是 list_artifacts 的入参（没有参数）。
type ListArtifactsArgs struct {
	DisplayArgs
}

// ArtifactSummary 是 list_artifacts 返回的生成物摘要。
type ArtifactSummary struct {
	Name     string  `json:"name"`
	Versions []int64 `json:"versions"`
}

// ListArtifactsResult 是 list_artifacts 的返回结果。
type ListArtifactsResult struct {
	Artifacts []ArtifactSummary `json:"artifacts"`
}

type artifactTools struct {
	artifacts ArtifactQueries
}

// ListArtifacts 列出当前会话的生成物及其保留版本。
func (t *artifactTools) ListArtifacts(ctx agent.Context, _ ListArtifactsArgs) (ListArtifactsResult, error) {
	if t == nil || t.artifacts == nil {
		return ListArtifactsResult{}, ErrNotImplemented
	}
	resp, err := t.artifacts.List(ctx, &artifact.ListRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: ctx.SessionID(),
	})
	if err != nil {
		return ListArtifactsResult{}, err
	}
	out := ListArtifactsResult{Artifacts: make([]ArtifactSummary, 0, len(resp.FileNames))}
	for _, name := range resp.FileNames {
		versions, err := t.artifacts.Versions(ctx, &artifact.VersionsRequest{
			AppName: domain.AgentAppName, UserID: domain.AgentUserID,
			SessionID: ctx.SessionID(), FileName: name,
		})
		if err != nil {
			return ListArtifactsResult{}, err
		}
		out.Artifacts = append(out.Artifacts, ArtifactSummary{Name: name, Versions: versions.Versions})
	}
	return out, nil
}

type artifactVersionSelector struct {
	Name    string
	Version *int64
}

type loadArtifactsTool struct {
	artifacts ArtifactQueries
	policy    arktool.PolicyProvider
}

func newLoadArtifactsTool(artifacts ArtifactQueries, policy arktool.PolicyProvider) tool.Tool {
	return &loadArtifactsTool{artifacts: artifacts, policy: policy}
}

func (*loadArtifactsTool) Name() string { return agui.ToolLoadArtifacts }
func (*loadArtifactsTool) Description() string {
	return "Loads the artifacts and adds them to the session."
}
func (*loadArtifactsTool) IsLongRunning() bool { return false }

// Meta 通过 MetaProvider 暴露生成物工具的生命周期元数据；超时经 provider 动态解析。
func (t *loadArtifactsTool) Meta() ToolMeta {
	meta := readOnlyMeta()
	meta.Timeout = resolveToolTimeout(t.policy, agui.ToolLoadArtifacts, defaultToolTimeouts[agui.ToolLoadArtifacts])
	return meta
}

func (*loadArtifactsTool) Declaration() *genai.FunctionDeclaration {
	return &genai.FunctionDeclaration{
		Name:        agui.ToolLoadArtifacts,
		Description: "Loads the artifacts and adds them to the session.",
		Parameters: &genai.Schema{
			Type: "OBJECT",
			Properties: map[string]*genai.Schema{
				arktool.DisplayArgName: {
					Type:        "STRING",
					Description: arktool.DisplayArgDescription,
				},
				"artifact_names": {
					Type:        "ARRAY",
					Description: "Artifact names to load, or to list revisions for when list_versions is true.",
					Items:       &genai.Schema{Type: "STRING"},
				},
				"version": {
					Type:        "INTEGER",
					Description: "Revision to load (1-based); omit for latest.",
				},
				"artifact_versions": {
					Type:        "ARRAY",
					Description: "Specific revisions to load; omit for latest.",
					Items: &genai.Schema{
						Type: "OBJECT",
						Properties: map[string]*genai.Schema{
							"name": {
								Type:        "STRING",
								Description: "Artifact filename.",
							},
							"version": {
								Type:        "INTEGER",
								Description: "Revision (1-based); omit for latest.",
							},
						},
						Required: []string{"name"},
					},
				},
				"list_versions": {
					Type:        "BOOLEAN",
					Description: "Only list available revisions; do not load content.",
				},
			},
		},
	}
}

/*
	{
	  "artifact_names": ["a.md"],
	  "artifact_versions": [{"name": "b.md", "version": 2}],
	  "list_versions": true
	}
*/
func (t *loadArtifactsTool) Run(ctx agent.Context, args any) (map[string]any, error) {
	return arktool.ExecWithRetry(ctx, t.Meta(), func(callCtx agent.Context) (map[string]any, error) {
		return t.run(callCtx, args)
	})
}

func (t *loadArtifactsTool) run(_ agent.Context, args any) (map[string]any, error) {
	m, ok := args.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("unexpected args type, got: %T", args)
	}
	var artifactNames []string
	artifactNamesRaw, exists := m["artifact_names"]
	if !exists {
		artifactNames = []string{}
	} else {
		artifactNamesJSON, err := json.Marshal(artifactNamesRaw)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal artifact_names to JSON: %w", err)
		}
		if err := json.Unmarshal(artifactNamesJSON, &artifactNames); err != nil || hasNullElement(artifactNamesRaw) {
			return map[string]any{
				"error":      "'artifact_names' must be a list of strings.",
				"error_code": "INVALID_ARGUMENTS",
			}, nil
		}
		if artifactNames == nil {
			artifactNames = []string{}
		}
	}
	result := map[string]any{"artifact_names": artifactNames}

	if rawVersion, exists := m["version"]; exists && rawVersion != nil {
		version, err := parseNonNegativeInt(rawVersion, "version")
		if err != nil {
			return nil, err
		}
		result["version"] = version
	}
	if rawSelectors, exists := m["artifact_versions"]; exists && rawSelectors != nil {
		selectors, err := parseArtifactVersionSelectors(rawSelectors)
		if err != nil {
			return nil, err
		}
		if len(selectors) > 0 {
			encoded := make([]map[string]any, len(selectors))
			for i, sel := range selectors {
				encoded[i] = map[string]any{"name": sel.Name}
				if sel.Version != nil {
					encoded[i]["version"] = int(*sel.Version)
				}
			}
			result["artifact_versions"] = encoded
		}
	}
	if rawListVersions, exists := m["list_versions"]; exists && rawListVersions != nil {
		listVersions, extraNames, err := parseListVersionsArg(rawListVersions)
		if err != nil {
			return nil, err
		}
		for _, name := range extraNames {
			if !slices.Contains(artifactNames, name) {
				artifactNames = append(artifactNames, name)
			}
		}
		result["artifact_names"] = artifactNames
		if listVersions {
			result["list_versions"] = true
		}
	}
	return result, nil
}

func (t *loadArtifactsTool) ProcessRequest(ctx agent.Context, req *adkmodel.LLMRequest) error {
	artifactsService := ctx.Artifacts()
	if artifactsService == nil {
		return fmt.Errorf("load_artifacts tool requires an artifact service to be configured")
	}
	// 把 load_artifacts 注册到本次 LLM 请求：PackTool 将工具放进 req.Tools
	//（同时检查重名），并把 Declaration() 追加到 req.Config.Tools，
	// 这样模型请求里才会出现 load_artifacts 的函数声明。
	// 自定义的 ProcessRequest 没有通用包装层代劳，需在这里手动调用。
	if err := toolutils.PackTool(req, t); err != nil {
		return err
	}
	listed, err := arktool.ExecWithContext(ctx, t.Meta().Retry, func(context.Context) (*artifact.ListResponse, error) {
		return artifactsService.List(ctx)
	})
	if err != nil {
		return fmt.Errorf("failed to list artifacts: %w", err)
	}
	// 与 ADK 原版不同：这里不追加 artifact 列表和调用指引到系统提示词。
	// 生成物列表由 list_artifacts 工具按需查询。
	return t.processLoadArtifactsFunctionCall(ctx, req, listed.FileNames)
}

func (t *loadArtifactsTool) processLoadArtifactsFunctionCall(ctx agent.Context, req *adkmodel.LLMRequest, availableNames []string) error {
	if len(req.Contents) == 0 {
		return nil
	}
	responses := functionResponses(req.Contents[len(req.Contents)-1])
	responses = slices.DeleteFunc(responses, func(response *genai.FunctionResponse) bool {
		return response.Name != t.Name()
	})
	parallel := len(responses) > 1
	var jobs []loadJob
	for i, response := range responses {
		prefix := ""
		if parallel {
			prefix = fmt.Sprintf("load_artifacts[%d].", i)
		}
		responseJobs, err := loadJobsFromResponse(response.Response, prefix)
		if err != nil {
			if parallel {
				continue
			}
			return err
		}
		jobs = append(jobs, responseJobs...)
	}
	if parallel {
		jobs = slices.DeleteFunc(jobs, func(job loadJob) bool {
			return !slices.Contains(availableNames, job.Name)
		})
	}
	if len(jobs) == 0 {
		return nil
	}

	artifactsService := ctx.Artifacts()
	results := make([]*genai.Content, len(jobs))
	group, childCtx := errgroup.WithContext(ctx)
	for i, job := range jobs {
		group.Go(func() error {
			var content *genai.Content
			var err error
			if job.listVersions {
				content, err = arktool.ExecWithContext(childCtx, t.Meta().Retry, func(context.Context) (*genai.Content, error) {
					return t.listArtifactVersions(childCtx, ctx.SessionID(), job.loadItem)
				})
			} else {
				content, err = arktool.ExecWithContext(childCtx, t.Meta().Retry, func(context.Context) (*genai.Content, error) {
					return t.loadIndividualArtifact(childCtx, artifactsService, job.loadItem)
				})
			}
			if err != nil {
				if parallel && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			results[i] = content
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	for _, content := range results {
		if content != nil {
			cleanArtifactContent(content)
			req.Contents = append(req.Contents, content)
		}
	}
	return nil
}

// cleanArtifactContent 清洗 load_artifacts 直接追加到 LLMRequest 的文本。
// 这条路径绕过工具结果的 AfterTool 护栏，需要单独清理不可见字符。
func cleanArtifactContent(content *genai.Content) {
	if content == nil {
		return
	}
	for _, part := range content.Parts {
		if part != nil && part.Text != "" {
			part.Text = utils.CleanInvisibleText(part.Text)
		}
	}
}

type loadItem struct {
	artifactVersionSelector
	position string
}

type loadJob struct {
	loadItem
	listVersions bool
}

func functionResponses(content *genai.Content) []*genai.FunctionResponse {
	if content == nil {
		return nil
	}
	var out []*genai.FunctionResponse
	for _, part := range content.Parts {
		if part != nil && part.FunctionResponse != nil {
			out = append(out, part.FunctionResponse)
		}
	}
	return out
}

// loadJobsFromResponse returns the work one load_artifacts function response asks
// for. prefix identifies the position when several load calls share a response.
func loadJobsFromResponse(response map[string]any, prefix string) ([]loadJob, error) {
	var artifactNames []string
	if raw, ok := response["artifact_names"]; ok && raw != nil {
		var err error
		artifactNames, err = artifactNamesFromResponse(raw)
		if err != nil {
			return nil, err
		}
	}
	var version *int64
	if rawVersion, ok := response["version"]; ok && rawVersion != nil {
		v, err := parseNonNegativeInt(rawVersion, "version")
		if err != nil {
			return nil, err
		}
		version = new(int64(v))
	}
	var selectors []artifactVersionSelector
	if rawSelectors, ok := response["artifact_versions"]; ok && rawSelectors != nil {
		var err error
		selectors, err = parseArtifactVersionSelectors(rawSelectors)
		if err != nil {
			return nil, err
		}
	}
	nameJobs := make([]loadJob, len(artifactNames))
	for i, name := range artifactNames {
		nameJobs[i] = loadJob{loadItem: loadItem{
			artifactVersionSelector: artifactVersionSelector{Name: name, Version: version},
			position:                fmt.Sprintf("%sartifact_names[%d]", prefix, i),
		}}
	}
	if rawListVersions, ok := response["list_versions"]; ok && rawListVersions != nil {
		listVersions, extraNames, err := parseListVersionsArg(rawListVersions)
		if err != nil {
			return nil, err
		}
		for i, name := range extraNames {
			if !slices.Contains(artifactNames, name) {
				artifactNames = append(artifactNames, name)
				nameJobs = append(nameJobs, loadJob{loadItem: loadItem{
					artifactVersionSelector: artifactVersionSelector{Name: name, Version: version},
					position:                fmt.Sprintf("%slist_versions[%d]", prefix, i),
				}})
			}
		}
		if listVersions {
			for i := range nameJobs {
				nameJobs[i].listVersions = true
			}
			return nameJobs, nil
		}
	}
	jobs := nameJobs
	for i, sel := range selectors {
		jobs = append(jobs, loadJob{loadItem: loadItem{
			artifactVersionSelector: sel,
			position:                fmt.Sprintf("%sartifact_versions[%d]", prefix, i),
		}})
	}
	return jobs, nil
}

func artifactNamesFromResponse(raw any) ([]string, error) {
	switch names := raw.(type) {
	case []string:
		return names, nil
	case []any:
		result := make([]string, len(names))
		for i, name := range names {
			s, ok := name.(string)
			if !ok {
				return nil, fmt.Errorf("invalid artifact name type at index %d: %T, expected string", i, name)
			}
			result[i] = s
		}
		return result, nil
	default:
		return nil, fmt.Errorf("invalid artifact names type: %T, expected []string or []any", raw)
	}
}

func (t *loadArtifactsTool) loadIndividualArtifact(ctx context.Context, artifactsService agent.Artifacts, item loadItem) (*genai.Content, error) {
	if item.Version != nil {
		resp, err := artifactsService.LoadVersion(ctx, item.Name, item.Version)
		if err != nil {
			return nil, fmt.Errorf("failed to load artifact at %s (version %d): %w", item.position, *item.Version, err)
		}
		return &genai.Content{
			Role: genai.RoleUser,
			Parts: []*genai.Part{
				genai.NewPartFromText(fmt.Sprintf("Artifact %s (version %d) is:", item.Name, *item.Version)),
				resp.Part,
			},
		}, nil
	}
	resp, err := artifactsService.Load(ctx, item.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to load artifact at %s: %w", item.position, err)
	}
	return &genai.Content{
		Role: genai.RoleUser,
		Parts: []*genai.Part{
			genai.NewPartFromText("Artifact " + item.Name + " is:"),
			resp.Part,
		},
	}, nil
}

type artifactVersionSummary struct {
	Version    int64  `json:"version"`
	CreateTime string `json:"create_time,omitempty"`
	MimeType   string `json:"mime_type,omitempty"`
}

func (t *loadArtifactsTool) listArtifactVersions(ctx context.Context, sessionID string, item loadItem) (*genai.Content, error) {
	versions, err := t.artifacts.Versions(ctx, &artifact.VersionsRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID, FileName: item.Name,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list versions of artifact at %s: %w", item.position, err)
	}
	sorted := slices.Clone(versions.Versions)
	slices.Sort(sorted)
	summaries := make([]artifactVersionSummary, 0, len(sorted))
	for _, v := range sorted {
		summary := artifactVersionSummary{Version: v}
		meta, err := t.artifacts.GetArtifactVersion(ctx, &artifact.GetArtifactVersionRequest{
			AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID,
			FileName: item.Name, Version: &v,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to get version %d metadata for artifact at %s: %w", v, item.position, err)
		}
		if meta.ArtifactVersion != nil {
			summary.Version = meta.ArtifactVersion.Version
			if !meta.ArtifactVersion.CreateTime.IsZero() {
				summary.CreateTime = meta.ArtifactVersion.CreateTime.UTC().Format(time.RFC3339Nano)
			}
			summary.MimeType = meta.ArtifactVersion.MimeType
		}
		summaries = append(summaries, summary)
	}
	encoded, err := json.Marshal(summaries)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal versions: %w", err)
	}
	return &genai.Content{
		Role: genai.RoleUser,
		Parts: []*genai.Part{
			genai.NewPartFromText(fmt.Sprintf("Versions of artifact %s:", item.Name)),
			genai.NewPartFromText(string(encoded)),
		},
	}, nil
}

func hasNullElement(v any) bool {
	list, _ := v.([]any)
	for _, e := range list {
		if e == nil {
			return true
		}
	}
	return false
}

func parseNonNegativeInt(raw any, field string) (int, error) {
	var v int
	switch n := raw.(type) {
	case int:
		v = n
	case int64:
		v = int(n)
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n < 0 || n > float64(math.MaxInt32) {
			return 0, fmt.Errorf("invalid %s: must be a non-negative integer", field)
		}
		v = int(n)
	case json.Number:
		i64, err := n.Int64()
		if err != nil {
			return 0, fmt.Errorf("invalid %s: %w", field, err)
		}
		v = int(i64)
	default:
		return 0, fmt.Errorf("invalid %s type: %T, expected integer", field, raw)
	}
	if v < 0 {
		return 0, fmt.Errorf("invalid %s: %d must be non-negative", field, v)
	}
	return v, nil
}

func parseArtifactVersionSelectors(raw any) ([]artifactVersionSelector, error) {
	var items []any
	switch v := raw.(type) {
	case []any:
		items = v
	case []map[string]any:
		items = make([]any, len(v))
		for i, item := range v {
			items[i] = item
		}
	default:
		return nil, fmt.Errorf("invalid artifact_versions type: %T, expected array of objects", raw)
	}
	out := make([]artifactVersionSelector, len(items))
	for i, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid artifact_versions[%d] type: %T, expected object", i, item)
		}
		nameRaw, ok := obj["name"]
		if !ok {
			return nil, fmt.Errorf("missing required field \"name\" in artifact_versions[%d]", i)
		}
		name, ok := nameRaw.(string)
		if !ok || name == "" {
			return nil, fmt.Errorf("invalid \"name\" in artifact_versions[%d]: expected non-empty string", i)
		}
		var version *int64
		if verRaw, exists := obj["version"]; exists && verRaw != nil {
			v, err := parseNonNegativeInt(verRaw, fmt.Sprintf("artifact_versions[%d].version", i))
			if err != nil {
				return nil, err
			}
			version = new(int64(v))
		}
		out[i] = artifactVersionSelector{Name: name, Version: version}
	}
	return out, nil
}

func parseListVersionsArg(raw any) (bool, []string, error) {
	if b, ok := raw.(bool); ok {
		return b, nil, nil
	}
	names, err := parseStringSliceArg(map[string]any{"list_versions": raw}, "list_versions")
	if err != nil {
		return false, nil, fmt.Errorf("invalid list_versions: expected bool or []string: %w", err)
	}
	return len(names) > 0, names, nil
}

func parseStringSliceArg(m map[string]any, key string) ([]string, error) {
	raw, exists := m[key]
	if !exists || raw == nil {
		return []string{}, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal %s to JSON: %w", key, err)
	}
	var out []string
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("failed to unmarshal %s from JSON to []string: %w", key, err)
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

func ArtifactTools(deps ArtifactDeps) Group {
	if deps.Artifacts == nil {
		return NewGroup()
	}
	t := &artifactTools{artifacts: deps.Artifacts}
	b := newGroupBuilder(deps.Approval, deps.Policy)
	b.addFunc(functiontool.Config{
		Name: agui.ToolListArtifacts,
		Description: "列出当前会话可用的生成物及各自保留的版本。查看内容用 load_artifacts 按名称加载；" +
			"只在需要了解生成物时调用，不要每轮都调用。",
	}, t.ListArtifacts, readOnlyMeta())
	// 手写工具：不经过 ManagedTool 包装，由自身实现 MetaProvider 携带元数据。
	b.add(newLoadArtifactsTool(deps.Artifacts, deps.Policy))
	return b.group()
}
