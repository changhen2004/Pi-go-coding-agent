package agentcore

// Event 是一次运行中被同步、有序交付的事件。封闭集合由包内 marker 限定。
type Event interface{ isEvent() }

// RunStarted 在注入初始用户消息后发出。
type RunStarted struct{}

func (RunStarted) isEvent() {}

// TurnStarted 在每次模型调用前发出。
type TurnStarted struct {
	Round int
}

func (TurnStarted) isEvent() {}

// TextDelta 携带一段文本增量，只供展示，不进入持久化终态。
type TextDelta struct {
	Text string
}

func (TextDelta) isEvent() {}

// MessageEnded 通知一个助手终态已经产生。
type MessageEnded struct {
	Message AssistantMessage
}

func (MessageEnded) isEvent() {}

// ToolStarted 在工具即将执行时发出；被拒绝或参数非法的调用不会发出该事件。
type ToolStarted struct {
	Call ToolCall
}

func (ToolStarted) isEvent() {}

// ToolEnded 在每次工具调用产生结果后发出，包括拒绝与参数错误。
type ToolEnded struct {
	Call   ToolCall
	Result ToolResultMessage
}

func (ToolEnded) isEvent() {}

// TurnEnded 在本次模型调用相关的处理全部结束后发出。
type TurnEnded struct{}

func (TurnEnded) isEvent() {}

// RunEnded 是运行的最后一次事件，携带终态结果。
type RunEnded struct {
	Result Result
}

func (RunEnded) isEvent() {}
