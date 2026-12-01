package agentcore

// Block 是助手消息中的内容块。封闭集合由包内 marker 限定。
type Block interface{ isBlock() }

// Text 是一段文本内容。
type Text struct {
	Text string
}

func (Text) isBlock() {}

// ToolCall 是模型请求的一次工具调用。
//
// Arguments 保留模型给出的原始参数字符串，可能是无效 JSON；只有 Prepare 负责解析。
// ID 只在本轮运行内与工具结果配对。
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

func (ToolCall) isBlock() {}
