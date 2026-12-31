package tools

// DisplayArgs 是所有内置工具可选的展示字段。模型填写一句简短用途，
// 宿主只用于工具行描述，不参与执行与审批；字段名与 tool.DisplayArgName 一致。
type DisplayArgs struct {
	Description string `json:"_description,omitempty" jsonschema:"一句话中文用途，仅界面展示"`
}
