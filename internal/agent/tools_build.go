package agent

import (
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	// load_artifacts 在当前方案 A 中停用，保留 import 供恢复旧链路时使用。
	// "google.golang.org/adk/v2/tool/loadartifactstool"
)

func (r *Runner) buildTools() ([]tool.Tool, error) {
	search, err := functiontool.New(functiontool.Config{
		Name:        ToolSearchPhotos,
		Description: "按语义检索本机照片库。用户问过去的事、照片、地点或时间时优先调用。",
	}, func(ctx agent.Context, args SearchPhotosArgs) ([]PhotoHit, error) {
		items, err := r.tools.SearchPhotos(ctx, args)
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
	}, func(ctx agent.Context, args QueryPeopleArgs) ([]PhotoHit, error) {
		items, err := r.tools.QueryPhotosByPerson(ctx, args)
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
		Description: "读取文本文件内容。path 必须是绝对路径，只能读取当前会话目录或用户主目录内的普通文件；当前会话目录见本轮 <host_context>，Agent 设定与用户上下文文件的绝对路径见系统提示中的背景文件位置。凭据、密钥等敏感路径不可读取。默认最多返回 32KB，结果可能被截断；truncated 为 true 且 next_offset 非 0 时，用该值继续读取，不要假设未返回的内容。只在需要核对、引用或比较内容时调用，不要只凭文件名猜测内容。",
	}, func(ctx agent.Context, args readFileArgs) (ReadFileResult, error) {
		return readUserFile(ctx, r.tools.files, ctx.SessionID(), r.tools.personal, args)
	})
	if err != nil {
		return nil, err
	}
	editFile, err := functiontool.New(functiontool.Config{
		Name:        ToolEditFile,
		Description: "对已有文本文件做局部精确替换。path 必须是绝对路径，只能编辑当前会话目录或用户主目录内的普通文件，凭据、密钥等敏感路径不可编辑。调用前必须先 read_file 获取当前原文；每个 old 必须与文件内容完全匹配，默认只替换唯一命中处，设置 replace_all 才替换全部。Agent 设定与用户上下文文件按系统提示中的背景文件位置更新，只改真实文件、不产生生成物；其他文件只登记生成物索引，不再保存 artifact 快照。当前会话目录之外的文件（Agent 设定与用户上下文文件除外）会先请求用户批准，批准前不会修改文件；批准后本次调用会自动继续执行。",
	}, func(ctx agent.Context, args editFileArgs) (EditFileResult, error) {
		return editUserFile(ctx, ctx.Artifacts(), r.tools.files, ctx.SessionID(), r.tools.personal, args)
	})
	if err != nil {
		return nil, err
	}

	writeFile, err := functiontool.New(functiontool.Config{
		Name:        ToolWriteFile,
		Description: "写入文本文件。path 必须是绝对路径，且只能是当前会话目录或用户主目录内的文件。默认不覆盖；更新已有文件需显式设 overwrite=true。当前会话目录之外的文件（Agent 设定与用户上下文文件除外）会先请求用户批准，批准前不会写入；批准后本次调用会自动继续执行。交付文件登记生成物索引；Agent 设定与用户上下文文件只改真实文件、不产生生成物，内容受字符上限约束。",
	}, func(ctx agent.Context, args writeFileArgs) (WriteFileResult, error) {
		// adk-go v2.9.1 起工具上下文的 Session() 返回 nil，只有 SessionID() 会转发到 invocation context。
		return writeGeneratedFile(ctx, ctx.Artifacts(), r.tools.files, ctx.SessionID(), r.tools.personal, args)
	})
	if err != nil {
		return nil, err
	}

	generateImage, err := functiontool.New(functiontool.Config{
		Name:        ToolGenerateImage,
		Description: "根据文本提示生成图片。prompt 必填；path 可选且必须是绝对路径，省略时在当前会话目录生成唯一图片文件。默认不覆盖；当前会话目录之外的目标会先请求用户批准，批准前不会生成也不会写入；批准后本次调用会自动继续执行。图片会保存为真实文件并登记生成物索引。",
	}, func(ctx agent.Context, args generateImageArgs) (GenerateImageResult, error) {
		return r.generateImage(ctx, args)
	})
	if err != nil {
		return nil, err
	}

	importTaskTools, err := r.buildImportTaskTools()
	if err != nil {
		return nil, err
	}
	allTools := []tool.Tool{search, people, readFile, editFile, writeFile, generateImage}
	allTools = append(allTools, importTaskTools...)
	// 方案 A：生成物使用真实文件 + agent_session_files，模型应使用 read_file；停用 load_artifacts。
	// allTools = append(allTools, loadartifactstool.New())
	return allTools, nil
}
