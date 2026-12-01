package agentcore

import "strings"

// Message 是一轮对话中的一条消息。封闭集合由包内 marker 限定。
type Message interface{ isMessage() }

// UserMessage 是用户输入。
type UserMessage struct {
	Text string
}

func (UserMessage) isMessage() {}

// AssistantMessage 是模型的一次终态回复。
//
// Content 中可能同时包含文本和工具调用；StopReason 描述模型为何结束，
// ErrorMessage 在协议或传输失败时给出原因。流式增量只供展示，完整内容以本类型为准。
type AssistantMessage struct {
	Content      []Block
	StopReason   StopReason
	ErrorMessage string
	Usage        Usage
}

func (AssistantMessage) isMessage() {}

// ToolResultMessage 是一条工具结果，按 CallID 与调用配对。
//
// IsError 标记该结果是否应作为错误回填给模型；Status 保留更细的工具状态。
type ToolResultMessage struct {
	CallID  string
	Name    string
	Text    string
	IsError bool
	Status  ToolStatus
}

func (ToolResultMessage) isMessage() {}

// Turn 是一轮完整历史：用户输入、完整模型回复、工具调用及结果。
// 上下文裁剪以 Turn 为最小单位，不会拆开工具调用与对应结果。
type Turn struct {
	Messages []Message
}

// TextContent 拼接助手消息中的所有文本块，常用于展示最终回答。
func TextContent(message AssistantMessage) string {
	var builder strings.Builder
	for _, block := range message.Content {
		if text, ok := block.(Text); ok {
			builder.WriteString(text.Text)
		}
	}
	return builder.String()
}

// ToolCalls 返回助手消息中的全部工具调用，保持模型给出的顺序。
func ToolCalls(message AssistantMessage) []ToolCall {
	var calls []ToolCall
	for _, block := range message.Content {
		if call, ok := block.(ToolCall); ok {
			calls = append(calls, call)
		}
	}
	return calls
}
