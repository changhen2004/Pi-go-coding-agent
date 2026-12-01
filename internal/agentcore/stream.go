package agentcore

import "context"

// StreamFunc 执行一次模型请求，同步推送文本增量并返回唯一助手终态。
//
// 适配器负责关闭响应体并检查协议结束标志。建连失败、非成功状态和流中失败
// 都返回带原因的 error 终态；取消返回 aborted 终态。增量只供展示，
// 完整的工具调用只来自返回的终态。
type StreamFunc func(ctx context.Context, request Request, emit func(string)) AssistantMessage

// EventSink 接收运行时事件。同步有序交付，返回错误即视为关键故障，运行应终止。
type EventSink func(ctx context.Context, event Event) error
