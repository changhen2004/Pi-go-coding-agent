package openai

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"Pigo-agent/internal/agentcore"
)

// readStream 解析 OpenAI 兼容 SSE，并在正常收到 [DONE] 后组装助手终态。
//
// 只有收到 [DONE] 才视为正常结束；工具调用必须同时具备 id 与名称，
// 但参数允许保留为无效 JSON，由工具 Prepare 产生失败回填。
func readStream(ctx context.Context, body io.Reader, emit func(string)) agentcore.AssistantMessage {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)

	var content strings.Builder
	calls := make(map[int]*assembledCall)
	var usage agentcore.Usage
	finish := ""
	done := false

	for !done {
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return terminalMessage(ctx, fmt.Errorf("读取 SSE 流: %w", err), content.String())
			}
			return terminalMessage(ctx, fmt.Errorf("SSE 流在 [DONE] 前结束"), content.String())
		}

		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			done = true
			break
		}

		var event streamEvent
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return terminalMessage(ctx, fmt.Errorf("解析 SSE 数据: %w", err), content.String())
		}
		if event.Error != nil {
			return terminalMessage(ctx, fmt.Errorf("模型服务返回错误: %s", event.Error.Message), content.String())
		}
		if event.Usage != nil {
			usage = agentcore.Usage{
				PromptTokens:     event.Usage.PromptTokens,
				CompletionTokens: event.Usage.CompletionTokens,
				TotalTokens:      event.Usage.TotalTokens,
			}
		}

		for _, choice := range event.Choices {
			if choice.Delta.Content != "" {
				content.WriteString(choice.Delta.Content)
				if emit != nil {
					emit(choice.Delta.Content)
				}
			}
			for _, delta := range choice.Delta.ToolCalls {
				call := calls[delta.Index]
				if call == nil {
					call = &assembledCall{}
					calls[delta.Index] = call
				}
				if delta.ID != "" {
					call.id = delta.ID
				}
				if delta.Function.Name != "" {
					call.name = delta.Function.Name
				}
				call.arguments.WriteString(delta.Function.Arguments)
			}
			if choice.FinishReason != "" {
				finish = choice.FinishReason
			}
		}
	}

	if ctx.Err() != nil {
		return terminalMessage(ctx, ctx.Err(), content.String())
	}

	stopReason := mapFinishReason(finish)
	message := agentcore.AssistantMessage{StopReason: stopReason, Usage: usage}
	if content.Len() > 0 {
		message.Content = append(message.Content, agentcore.Text{Text: content.String()})
	}

	// 长度截断与内容过滤一律不执行任何调用，只保留已有文本。
	if stopReason == agentcore.StopLength || stopReason == agentcore.StopContentFilter {
		return message
	}

	indexes := make([]int, 0, len(calls))
	for index := range calls {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	for _, index := range indexes {
		call := calls[index]
		if call.id == "" || call.name == "" {
			return terminalMessage(ctx, fmt.Errorf("工具调用缺少 id 或名称"), content.String())
		}
		arguments := strings.TrimSpace(call.arguments.String())
		if arguments == "" {
			arguments = "{}"
		}
		message.Content = append(message.Content, agentcore.ToolCall{
			ID: call.id, Name: call.name, Arguments: arguments,
		})
	}
	return message
}

type assembledCall struct {
	id        string
	name      string
	arguments strings.Builder
}

func mapFinishReason(reason string) agentcore.StopReason {
	switch reason {
	case "stop":
		return agentcore.StopEnd
	case "tool_calls", "function_call":
		return agentcore.StopToolCalls
	case "length":
		return agentcore.StopLength
	case "content_filter":
		return agentcore.StopContentFilter
	default:
		return agentcore.StopReasonUnknown
	}
}

// --- SSE wire types ---

type streamEvent struct {
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *wireUsage    `json:"usage"`
	Error *wireAPIError `json:"error"`
}
