package agentcore

import "context"

// Hooks 是运行时可选的同步回调。缺省行为在装配时确定：
// 未设置的 Prepare 使用运行时的默认上下文裁剪，未设置的 Before 仅对无需审批的
// 工具直接允许（需要审批的工具必须显式获准），未设置的 After 不做任何持久化。
type Hooks struct {
	// Prepare 在每次模型调用前生成本轮请求快照。
	Prepare PrepareFunc
	// Before 在工具执行前完成审批或执行记录，返回拒绝时不得执行该调用。
	Before func(context.Context, ToolCall, Tool) (Decision, error)
	// After 在工具产生结果后同步保存；错误表示持久化等基础设施故障。
	After func(context.Context, ToolCall, ToolResultMessage) error
}
