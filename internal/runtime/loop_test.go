package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"Pigo-agent/internal/agentcore"
)

type fakeProvider struct {
	responses []agentcore.AssistantMessage
	index     int
	seen      []agentcore.Request
}

func (p *fakeProvider) stream(_ context.Context, request agentcore.Request, emit func(string)) agentcore.AssistantMessage {
	p.seen = append(p.seen, request)
	response := p.responses[p.index]
	if p.index < len(p.responses)-1 {
		p.index++
	}
	for _, block := range response.Content {
		if text, ok := block.(agentcore.Text); ok && text.Text != "" {
			emit(text.Text)
		}
	}
	return response
}

func toolCallResponse(name, args string) agentcore.AssistantMessage {
	return agentcore.AssistantMessage{
		StopReason: agentcore.StopToolCalls,
		Content: []agentcore.Block{agentcore.ToolCall{
			ID: "call_1", Name: name, Arguments: args,
		}},
	}
}

func echoToolSet(t *testing.T, requiresApproval bool, executed *bool) *ToolSet {
	t.Helper()
	set, err := NewToolSet([]agentcore.Tool{{
		Definition:       agentcore.ToolDefinition{Name: "echo", Description: "回显参数"},
		RequiresApproval: requiresApproval,
		Prepare: func(args json.RawMessage) (agentcore.ExecuteFunc, error) {
			return func(context.Context) (string, error) {
				*executed = true
				return "ok:" + string(args), nil
			}, nil
		},
	}})
	if err != nil {
		t.Fatalf("NewToolSet: %v", err)
	}
	return set
}

func baseConfig(stream agentcore.StreamFunc, tools *ToolSet) Config {
	return Config{
		Input: agentcore.Input{
			System:          "系统",
			Messages:        []agentcore.Message{agentcore.UserMessage{Text: "开始"}},
			ContextWindow:   8192,
			MaxOutputTokens: 256,
			Budget:          time.Minute,
		},
		Stream:    stream,
		Tools:     tools,
		MaxRounds: 3,
		Budget:    time.Minute,
	}
}

func TestRunExecutesToolAndContinues(t *testing.T) {
	executed := false
	provider := &fakeProvider{responses: []agentcore.AssistantMessage{
		toolCallResponse("echo", `{"text":"hi"}`),
		{Content: []agentcore.Block{agentcore.Text{Text: "完成"}}, StopReason: agentcore.StopEnd},
	}}
	cfg := baseConfig(provider.stream, echoToolSet(t, false, &executed))

	result, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != agentcore.StatusCompleted || result.Content() != "完成" {
		t.Fatalf("result = %+v", result)
	}
	if !executed {
		t.Fatal("工具未执行")
	}
	if len(result.Messages) != 4 {
		t.Fatalf("消息数 = %d", len(result.Messages))
	}
	user, ok := result.Messages[0].(agentcore.UserMessage)
	if !ok || user.Text != "开始" {
		t.Fatalf("结果应包含初始输入: %+v", result.Messages)
	}
	if len(provider.seen) != 2 {
		t.Fatalf("模型调用次数 = %d", len(provider.seen))
	}
	second := provider.seen[1].Messages
	last, ok := second[len(second)-1].(agentcore.ToolResultMessage)
	if !ok || last.CallID != "call_1" || last.IsError {
		t.Fatalf("工具结果未正确回填: %+v", last)
	}
}

func TestRunBackfillsRejectedTool(t *testing.T) {
	executed := false
	provider := &fakeProvider{responses: []agentcore.AssistantMessage{
		toolCallResponse("echo", `{"text":"hi"}`),
		{Content: []agentcore.Block{agentcore.Text{Text: "好的"}}, StopReason: agentcore.StopEnd},
	}}
	cfg := baseConfig(provider.stream, echoToolSet(t, true, &executed))
	cfg.Hooks.Before = func(context.Context, agentcore.ToolCall, agentcore.Tool) (agentcore.Decision, error) {
		return agentcore.DecisionDeny, nil
	}

	result, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != agentcore.StatusCompleted {
		t.Fatalf("status = %s", result.Status)
	}
	if executed {
		t.Fatal("被拒绝的工具不应执行")
	}
	if len(result.Messages) != 4 {
		t.Fatalf("消息数 = %d", len(result.Messages))
	}
	rejected, ok := result.Messages[2].(agentcore.ToolResultMessage)
	if !ok || !rejected.IsError || !strings.Contains(rejected.Text, "拒绝") {
		t.Fatalf("拒绝结果未回填: %+v", result.Messages[2])
	}
}

// TestRunRequiresExplicitApproval 验证需要审批的工具不能被缺省行为放行：
// 缺少 Before 或返回未知决策时零执行，且不得调用 After 伪造执行记录。
func TestRunRequiresExplicitApproval(t *testing.T) {
	for _, tc := range []struct {
		name   string
		before func(context.Context, agentcore.ToolCall, agentcore.Tool) (agentcore.Decision, error)
	}{
		{name: "缺少审批钩子", before: nil},
		{
			name: "未知决策",
			before: func(context.Context, agentcore.ToolCall, agentcore.Tool) (agentcore.Decision, error) {
				return agentcore.Decision(99), nil
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executed := false
			afterCalls := 0
			provider := &fakeProvider{responses: []agentcore.AssistantMessage{
				toolCallResponse("echo", `{"text":"hi"}`),
				{Content: []agentcore.Block{agentcore.Text{Text: "完成"}}, StopReason: agentcore.StopEnd},
			}}
			cfg := baseConfig(provider.stream, echoToolSet(t, true, &executed))
			cfg.Hooks.Before = tc.before
			cfg.Hooks.After = func(context.Context, agentcore.ToolCall, agentcore.ToolResultMessage) error {
				afterCalls++
				return nil
			}

			result, err := Run(context.Background(), cfg)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if executed {
				t.Fatal("未获批准的工具不应执行")
			}
			if afterCalls != 0 {
				t.Fatalf("零执行时不应调用 After，实际 %d 次", afterCalls)
			}
			if result.Status != agentcore.StatusCompleted {
				t.Fatalf("status = %s", result.Status)
			}
			toolResults := 0
			for _, message := range result.Messages {
				if toolResult, ok := message.(agentcore.ToolResultMessage); ok {
					toolResults++
					if !toolResult.IsError || toolResult.Status != agentcore.ToolRejected {
						t.Fatalf("拒绝结果未正确回填: %+v", toolResult)
					}
				}
			}
			if toolResults != 1 {
				t.Fatalf("工具结果数 = %d", toolResults)
			}
			if len(provider.seen) != 2 {
				t.Fatalf("模型调用次数 = %d", len(provider.seen))
			}
		})
	}
}

// TestRunAfterOnceForStartedToolError 验证已开始且返回普通错误的工具仍经过
// After 恰好一次，失败结果随后继续回填给模型。
func TestRunAfterOnceForStartedToolError(t *testing.T) {
	executed := false
	afterCalls := 0
	set, err := NewToolSet([]agentcore.Tool{{
		Definition: agentcore.ToolDefinition{Name: "echo", Description: "回显参数"},
		Prepare: func(json.RawMessage) (agentcore.ExecuteFunc, error) {
			return func(context.Context) (string, error) {
				executed = true
				return "", errors.New("磁盘只读")
			}, nil
		},
	}})
	if err != nil {
		t.Fatalf("NewToolSet: %v", err)
	}
	provider := &fakeProvider{responses: []agentcore.AssistantMessage{
		toolCallResponse("echo", `{"text":"hi"}`),
		{Content: []agentcore.Block{agentcore.Text{Text: "已处理"}}, StopReason: agentcore.StopEnd},
	}}
	cfg := baseConfig(provider.stream, set)
	cfg.Hooks.Before = func(context.Context, agentcore.ToolCall, agentcore.Tool) (agentcore.Decision, error) {
		return agentcore.DecisionAllow, nil
	}
	cfg.Hooks.After = func(_ context.Context, _ agentcore.ToolCall, result agentcore.ToolResultMessage) error {
		afterCalls++
		if !result.IsError || result.Status != agentcore.ToolFailed {
			t.Fatalf("After 收到错误终态: %+v", result)
		}
		return nil
	}

	result, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !executed {
		t.Fatal("工具未执行")
	}
	if afterCalls != 1 {
		t.Fatalf("After 调用次数 = %d", afterCalls)
	}
	if result.Status != agentcore.StatusCompleted {
		t.Fatalf("status = %s", result.Status)
	}
	toolResults := 0
	for _, message := range result.Messages {
		if toolResult, ok := message.(agentcore.ToolResultMessage); ok {
			toolResults++
			if !toolResult.IsError || toolResult.Status != agentcore.ToolFailed {
				t.Fatalf("失败结果 = %+v", toolResult)
			}
		}
	}
	if toolResults != 1 {
		t.Fatalf("工具结果数 = %d", toolResults)
	}
	if len(provider.seen) != 2 {
		t.Fatalf("模型调用次数 = %d", len(provider.seen))
	}
}

func TestRunBackfillsInvalidToolBeforeApproval(t *testing.T) {
	for _, tc := range []struct{ name, args, want string }{
		{"missing", `{}`, "工具不存在"},
		{"echo", `[]`, "不是有效的 JSON 对象"},
		{"echo", `null`, "不是有效的 JSON 对象"},
	} {
		t.Run(tc.name+"/"+tc.args, func(t *testing.T) {
			executed := false
			provider := &fakeProvider{responses: []agentcore.AssistantMessage{
				toolCallResponse(tc.name, tc.args),
				{Content: []agentcore.Block{agentcore.Text{Text: "完成"}}, StopReason: agentcore.StopEnd},
			}}
			began := 0
			cfg := baseConfig(provider.stream, echoToolSet(t, true, &executed))
			cfg.Hooks.Before = func(context.Context, agentcore.ToolCall, agentcore.Tool) (agentcore.Decision, error) {
				began++
				return agentcore.DecisionAllow, nil
			}
			if _, err := Run(context.Background(), cfg); err != nil {
				t.Fatal(err)
			}
			if began != 0 || executed {
				t.Fatal("非法调用不应进入审批或执行")
			}
			messages := provider.seen[1].Messages
			last, ok := messages[len(messages)-1].(agentcore.ToolResultMessage)
			if !ok || last.CallID != "call_1" || !strings.Contains(last.Text, tc.want) {
				t.Fatalf("错误未回填给模型: %+v", last)
			}
		})
	}
}
