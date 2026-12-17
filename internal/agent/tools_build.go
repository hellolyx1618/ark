package agent

import (
	"encoding/json"
	"strings"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/adk/v2/tool/loadartifactstool"
)

type searchPhotosArgs struct {
	Query string `json:"query"`
	Limit int    `json:"limit,omitempty"`
}

type queryPeopleArgs struct {
	Name string `json:"name"`
}

func (r *Runner) buildTools() ([]tool.Tool, error) {
	search, err := functiontool.New(functiontool.Config{
		Name:        ToolSearchPhotos,
		Description: "按语义检索本机照片库。用户问过去的事、照片、地点或时间时优先调用。",
	}, func(ctx agent.Context, args searchPhotosArgs) ([]PhotoHit, error) {
		if strings.TrimSpace(args.Query) == "" {
			return nil, ErrInvalidArgs
		}
		raw, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		items, err := r.tools.SearchPhotos(ctx, raw)
		if err != nil {
			return nil, err
		}
		return PhotoHits(items), nil
	})
	if err != nil {
		return nil, err
	}
	people, err := functiontool.New(functiontool.Config{
		Name:        ToolQueryPeople,
		Description: "按人物名称查与该人相关的照片。用户提到某个人的名字时调用。",
	}, func(ctx agent.Context, args queryPeopleArgs) ([]PhotoHit, error) {
		if strings.TrimSpace(args.Name) == "" {
			return nil, ErrInvalidArgs
		}
		raw, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		items, err := r.tools.QueryPhotosByPerson(ctx, raw)
		if err != nil {
			return nil, err
		}
		return PhotoHits(items), nil
	})
	if err != nil {
		return nil, err
	}
	readFile, err := functiontool.New(functiontool.Config{
		Name:        ToolReadFile,
		Description: "读取文本文件内容。path 支持当前会话目录内的相对路径，也支持用户主目录内的绝对路径或 ~/ 路径；个人上下文文件的路径由每轮提示词提供。只在需要核对、引用或比较内容时调用，不要只凭文件名猜测内容。",
	}, func(ctx agent.Context, args readFileArgs) (ReadFileResult, error) {
		return readUserFile(ctx, r.tools.svc, ctx.SessionID(), r.tools.personal, args)
	})
	if err != nil {
		return nil, err
	}
	editFile, err := functiontool.New(functiontool.Config{
		Name:        ToolEditFile,
		Description: "对已有文本文件做局部精确替换。调用前必须先 read_file 获取当前原文；每个 old 必须与文件内容完全匹配，默认只替换唯一命中处，设置 replace_all 才替换全部。个人上下文文件按提示词给出的路径更新，只改真实文件、不产生生成物；其他文件会保存生成物快照。绝对路径或 ~/ 路径只能编辑当前用户主目录内的文件。",
	}, func(ctx agent.Context, args editFileArgs) (EditFileResult, error) {
		return editUserFile(ctx, ctx.Artifacts(), r.tools.svc, ctx.SessionID(), r.tools.personal, args)
	})
	if err != nil {
		return nil, err
	}

	writeFile, err := functiontool.New(functiontool.Config{
		Name:        ToolWriteFile,
		Description: "写入文本文件。默认不覆盖；更新已有文件需显式设 overwrite=true。相对路径按当前会话目录解析；绝对路径或 ~/ 路径只能落在当前用户主目录内。未给路径时根据内容起简洁安全的文件名。交付文件另存可回读生成物；个人上下文文件按其路径只改真实文件、不产生生成物，内容受字符上限约束。",
	}, func(ctx agent.Context, args writeFileArgs) (WriteFileResult, error) {
		// adk-go v2.9.1 起工具上下文的 Session() 返回 nil，只有 SessionID() 会转发到 invocation context。
		return writeGeneratedFile(ctx, ctx.Artifacts(), r.tools.svc, ctx.SessionID(), r.tools.personal, args)
	})
	if err != nil {
		return nil, err
	}

	importTaskTools, err := r.buildImportTaskTools()
	if err != nil {
		return nil, err
	}
	allTools := []tool.Tool{search, people, readFile, editFile, writeFile}
	allTools = append(allTools, importTaskTools...)
	allTools = append(allTools, loadartifactstool.New())
	return allTools, nil
}
