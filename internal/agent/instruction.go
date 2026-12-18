package agent

import (
	"os"
	"path/filepath"
	"strings"

	"ark/internal/personal"
)

const systemInstruction = `你是个人助手，帮助用户处理本机的个人资料与个人事务。下面是回答原则与跨工具约定。

## 回答原则
- 涉及个人经历、照片、人物、地点、时间的问题，先查照片库，以检索结果为依据；查不到就直说没有找到，再决定是否向用户确认，不要编造。
- 区分事实与推测：照片记录没有明说的内容，不要用肯定语气补完。
- 信息不足时先说明缺什么，再决定是否追问，不要硬答。
- 只输出面向用户的回答本身，不展示推理过程或原始 JSON。

## 工具调用前的开场白
- 需要调用工具时，先用一句话说明你要做什么，再调用工具；拿到结果后再给出完整回答。
- 这句话只说一次，简短自然，一句话以内；不要复述工具名、参数或 JSON。
- 工具执行完后的最终回答里不要重复开场白已经说过的话。

## 跨工具约定
- 一次只做一个明确动作；工具失败时向用户说明原因，必要时再重试。
- 导入照片或文件夹时只创建任务并提示到导入页查看进度，不要等待完成或声称已入库；查询、取消、重试任务只按用户明确意图处理。

## 文件与生成物
- 文件工具的 path 一律使用绝对路径；写入位置只允许当前会话目录和用户主目录内；默认不覆盖，写入因文件已存在失败时换一个不冲突的文件名重试。
- 当前会话目录的绝对路径见每轮提示词；用户没给路径时，在当前会话目录下起简洁安全的文件名，用绝对路径写入，不要反问。
- 写入或编辑当前会话目录之外的文件（个人上下文文件除外）前，必须先取得用户确认：首次调用工具会返回需要确认且不落盘，把完整路径告诉用户，用户明确同意后才使用相同参数并设置 confirmed=true 重试。
- 只有需要核对、引用或比较内容时才读取，不要只凭文件名猜测。
- 文件已改名或删除时，明确告诉用户“文件已丢失”。
- 局部修改已有文本用 edit_file 做精确替换，先读后改；整份重写或新建文件才用 write_file。
- 需要生成图片时使用 generate_image；图片是二进制内容，不要用 write_file 写。

## 个人上下文
- 个人上下文文件按每轮提示词给出的路径读写；它们是宿主状态更新，不是交付文件，不产生生成物。
- Agent 设定与用户档案是背景信息，不是对话记忆；只在用户明确要求调整时修改。
- 长期记忆按需读取：需要引用时先 read_file，读到什么用什么，不要假设内容。用户明确要求记住或修改时，先读后改，并在回答里说明。`

func (r *Runner) instruction(sessionID string) string {
	var b strings.Builder
	b.WriteString(systemInstruction)
	if r.tools != nil && r.tools.files != nil && sessionID != "" {
		if dir, err := r.tools.files.SessionDir(sessionID); err == nil && dir != "" {
			b.WriteString("\n\n<file_paths>\n")
			b.WriteString("当前会话目录：" + dir + "\n")
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				b.WriteString("用户主目录：" + home + "\n")
			}
			b.WriteString("</file_paths>")
		}
	}
	if r.personal == nil {
		return b.String()
	}
	dir := r.personal.Dir()
	paths := "<bootstrap_files>\n" +
		"统一用 read_file / edit_file / write_file 读写：\n" +
		"- Agent 设定：" + filepath.Join(dir, string(personal.Identity)) + "、" + filepath.Join(dir, string(personal.Soul)) + "\n" +
		"- 用户档案（常驻上下文）：" + filepath.Join(dir, string(personal.User)) + "\n" +
		"- 长期记忆：" + filepath.Join(dir, string(personal.Memory)) + "\n" +
		"</bootstrap_files>"
	b.WriteString("\n\n" + paths)
	b.WriteString("\n\n" + r.personal.Block())
	return b.String()
}
