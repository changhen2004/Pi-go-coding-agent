package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"Pigo-agent/internal/agentcore"
)

// contextSafetyMargin 为协议开销预留的估算余量。
const contextSafetyMargin = 512

// DefaultPrepare 组装本次模型输入：系统提示、按预算选择的最近完整历史、本轮消息。
// 历史按 Turn 整体取舍，遇到第一个放不下的轮次即停止，保证工具调用与结果成对。
func DefaultPrepare(_ context.Context, input agentcore.Input) (agentcore.Request, error) {
	contextWindow := input.ContextWindow
	if contextWindow <= 0 {
		contextWindow = 32768
	}
	maxOutput := input.MaxOutputTokens
	if maxOutput <= 0 {
		maxOutput = 2048
	}
	budget := contextWindow - maxOutput - contextSafetyMargin
	if budget <= 0 {
		return agentcore.Request{}, fmt.Errorf("上下文窗口 %d 不足以为输出预留空间", contextWindow)
	}

	used := 4 + EstimateTokens(input.System) + toolsTokens(input.Tools)
	for _, message := range input.Messages {
		used += messageTokens(message)
	}
	if used > budget {
		return agentcore.Request{}, fmt.Errorf("本轮必要输入约 %d tokens，超出可用预算 %d", used, budget)
	}

	start := len(input.History)
	for i := len(input.History) - 1; i >= 0; i-- {
		cost := turnTokens(input.History[i])
		if used+cost > budget {
			break
		}
		used += cost
		start = i
	}

	out := make([]agentcore.Message, 0, len(input.Messages)+8)
	for _, turn := range input.History[start:] {
		out = append(out, turn.Messages...)
	}
	out = append(out, input.Messages...)
	tools := make([]agentcore.ToolDefinition, len(input.Tools))
	copy(tools, input.Tools)
	return agentcore.Request{
		System:          input.System,
		Messages:        out,
		Tools:           tools,
		MaxOutputTokens: maxOutput,
	}, nil
}

// EstimateTokens 粗略估算 token 数。
//
// 这是保守近似：ASCII 约 4 字符 1 token，非 ASCII 字符按 1 字符 1 token 计算。
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	ascii, other := 0, 0
	for _, r := range s {
		if r < utf8.RuneSelf {
			ascii++
		} else {
			other++
		}
	}
	return (ascii+3)/4 + other
}

func turnTokens(turn agentcore.Turn) int {
	total := 0
	for _, message := range turn.Messages {
		total += messageTokens(message)
	}
	return total
}

func messageTokens(message agentcore.Message) int {
	switch value := message.(type) {
	case agentcore.UserMessage:
		return 4 + EstimateTokens(value.Text)
	case agentcore.AssistantMessage:
		total := 4 + EstimateTokens(agentcore.TextContent(value))
		for _, call := range agentcore.ToolCalls(value) {
			total += 8 + EstimateTokens(call.ID) + EstimateTokens(call.Name) + EstimateTokens(call.Arguments)
		}
		return total
	case agentcore.ToolResultMessage:
		return 8 + EstimateTokens(value.Text) + EstimateTokens(value.Name) + EstimateTokens(value.CallID)
	default:
		return 4
	}
}

func toolsTokens(defs []agentcore.ToolDefinition) int {
	total := 0
	for _, def := range defs {
		data, err := json.Marshal(def)
		if err != nil {
			continue
		}
		total += EstimateTokens(string(data)) + 4
	}
	return total
}
