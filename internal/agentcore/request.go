package agentcore

import (
	"context"
	"encoding/json"
	"time"
)

// ToolDefinition 是提供给模型的工具声明，只包含名称、描述与参数 schema。
type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// Input 是一次运行在某一轮开始时的完整输入。
//
// History 是已经完成的旧轮次；Messages 是本次运行已经产生的消息（含当前用户输入）。
// 两者都由 Prepare 生成本轮只读的 Request，原历史不会被修改。
type Input struct {
	System          string
	History         []Turn
	Messages        []Message
	Tools           []ToolDefinition
	ContextWindow   int
	MaxOutputTokens int
	Budget          time.Duration
}

// Request 是一次模型调用的只读快照。
type Request struct {
	System          string
	Messages        []Message
	Tools           []ToolDefinition
	MaxOutputTokens int
}

// Result 是一次运行的终态。
//
// Messages 只包含本次新增的消息（含初始输入），不包含 History。
type Result struct {
	Status   Status
	Reason   string
	Messages []Message
}

// Content 返回最后一个助手终态的文本内容，供调用方展示。
func (r Result) Content() string {
	for i := len(r.Messages) - 1; i >= 0; i-- {
		if assistant, ok := r.Messages[i].(AssistantMessage); ok {
			return TextContent(assistant)
		}
	}
	return ""
}

// PrepareFunc 把当前 Input 裁剪为一次请求。默认实现由 runtime 提供。
type PrepareFunc func(context.Context, Input) (Request, error)
