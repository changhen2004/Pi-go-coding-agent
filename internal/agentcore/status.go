package agentcore

// Status 是一次运行的最终状态。
type Status string

const (
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
	StatusCanceled  Status = "canceled"
	StatusTimeout   Status = "timeout"
	StatusMaxRounds Status = "max_rounds"
	StatusUnknown   Status = "unknown"
)

// StopReason 描述一次模型调用为何结束；它只描述模型，不描述工具执行结果。
type StopReason string

const (
	// StopReasonUnknown 表示上游没有给出可识别的停止原因。
	StopReasonUnknown StopReason = ""
	// StopEnd 表示模型正常结束。
	StopEnd StopReason = "stop"
	// StopToolCalls 表示模型请求执行工具。
	StopToolCalls StopReason = "tool_calls"
	// StopLength 表示输出因长度限制被截断。
	StopLength StopReason = "length"
	// StopContentFilter 表示输出被内容策略过滤。
	StopContentFilter StopReason = "content_filter"
	// StopError 表示协议或传输失败。
	StopError StopReason = "error"
	// StopAborted 表示本次流被取消或超时。
	StopAborted StopReason = "aborted"
)

// ToolStatus 是工具执行结果状态；它与 StopReason 相互独立。
type ToolStatus string

const (
	ToolSucceeded ToolStatus = "succeeded"
	ToolFailed    ToolStatus = "failed"
	ToolRejected  ToolStatus = "rejected"
	ToolCanceled  ToolStatus = "canceled"
	ToolUnknown   ToolStatus = "unknown"
)

// Usage 是上游返回的 token 用量（不保证所有兼容服务都提供）。
type Usage struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	TotalTokens      int `json:"totalTokens"`
}
