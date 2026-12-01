package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"Pigo-agent/internal/agentcore"
	"Pigo-agent/internal/runtime"
	"Pigo-agent/internal/session"
	"Pigo-agent/internal/store"
)

// fakeProvider 按顺序返回预设终态，用于验证运行时与会话存储的集成。
type fakeProvider struct {
	responses []agentcore.AssistantMessage
	index     int
}

func (p *fakeProvider) stream(_ context.Context, _ agentcore.Request, emit func(string)) agentcore.AssistantMessage {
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

func TestApprovalFlowEndToEnd(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "agent.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	executed := make(chan struct{}, 1)
	tools, err := runtime.NewToolSet([]agentcore.Tool{{
		Definition:       agentcore.ToolDefinition{Name: "write_demo", Description: "测试写操作"},
		RequiresApproval: true,
		Prepare: func(json.RawMessage) (agentcore.ExecuteFunc, error) {
			return func(context.Context) (string, error) {
				executed <- struct{}{}
				return "written", nil
			}, nil
		},
	}})
	if err != nil {
		t.Fatalf("NewToolSet: %v", err)
	}

	provider := &fakeProvider{responses: []agentcore.AssistantMessage{
		{
			StopReason: agentcore.StopToolCalls,
			Content: []agentcore.Block{agentcore.ToolCall{
				ID: "call_1", Name: "write_demo", Arguments: `{"path":"a.txt"}`,
			}},
		},
		{
			StopReason: agentcore.StopEnd,
			Content:    []agentcore.Block{agentcore.Text{Text: "完成"}},
		},
	}}

	svc, err := session.New(db, session.Options{
		Models: map[string]session.Model{
			"fake": {Provider: provider.stream, ContextWindow: 8192, MaxOutputTokens: 512},
		},
		DefaultModel: "fake",
		MaxRounds:    4,
		RunBudget:    time.Minute,
		ApprovalTTL:  time.Minute,
		Tools:        tools,
		ProcessID:    "test",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()
	conversation, err := svc.CreateConversation(ctx)
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	run, err := svc.Submit(ctx, conversation.ID, "请写入文件", "")
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	waitFor(t, func() bool {
		detail, err := svc.RunDetail(ctx, run.ID)
		return err == nil && detail.Run.Status == session.RunWaitingApproval && len(detail.Approvals) == 1
	})

	// 等待审批期间，同一会话的新消息直接拒绝。
	if _, err := svc.Submit(ctx, conversation.ID, "再来一条", ""); !errors.Is(err, session.ErrRunActive) {
		t.Fatalf("并发提交错误 = %v", err)
	}

	detail, err := svc.RunDetail(ctx, run.ID)
	if err != nil {
		t.Fatalf("RunDetail: %v", err)
	}
	approval := detail.Approvals[0]
	if err := svc.Decide(ctx, approval.ID, true); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if err := svc.Decide(ctx, approval.ID, true); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("重复批准错误 = %v", err)
	}

	waitFor(t, func() bool {
		detail, err := svc.RunDetail(ctx, run.ID)
		return err == nil && detail.Run.Status == session.RunCompleted
	})
	select {
	case <-executed:
	default:
		t.Fatal("审批通过后工具未执行")
	}

	_, messages, _, err := svc.Conversation(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("Conversation: %v", err)
	}
	var hasToolResult, hasFinal bool
	for _, message := range messages {
		if message.Role == session.RoleTool && message.Content == "written" {
			hasToolResult = true
		}
		if message.Role == session.RoleAssistant && message.Content == "完成" {
			hasFinal = true
		}
	}
	if !hasToolResult || !hasFinal {
		t.Fatalf("消息记录不完整: %+v", messages)
	}

	detail, err = svc.RunDetail(ctx, run.ID)
	if err != nil {
		t.Fatalf("RunDetail: %v", err)
	}
	if len(detail.Tools) != 1 || detail.Tools[0].Status != session.ToolSucceeded {
		t.Fatalf("工具执行记录 = %+v", detail.Tools)
	}
}

// TestToolFailureCommitsFailedExecutionAndSingleMessage 验证已开始且返回普通错误的
// 工具仍通过 After 在原事务中保存 failed 执行记录及恰好一条配对消息，并继续运行。
func TestToolFailureCommitsFailedExecutionAndSingleMessage(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "agent.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	tools, err := runtime.NewToolSet([]agentcore.Tool{{
		Definition: agentcore.ToolDefinition{Name: "explode", Description: "测试失败"},
		Prepare: func(json.RawMessage) (agentcore.ExecuteFunc, error) {
			return func(context.Context) (string, error) {
				return "", errors.New("磁盘只读")
			}, nil
		},
	}})
	if err != nil {
		t.Fatalf("NewToolSet: %v", err)
	}

	provider := &fakeProvider{responses: []agentcore.AssistantMessage{
		{
			StopReason: agentcore.StopToolCalls,
			Content: []agentcore.Block{agentcore.ToolCall{
				ID: "call_1", Name: "explode", Arguments: `{}`,
			}},
		},
		{
			StopReason: agentcore.StopEnd,
			Content:    []agentcore.Block{agentcore.Text{Text: "已处理"}},
		},
	}}

	svc, err := session.New(db, session.Options{
		Models: map[string]session.Model{
			"fake": {Provider: provider.stream, ContextWindow: 8192, MaxOutputTokens: 512},
		},
		DefaultModel: "fake",
		MaxRounds:    4,
		RunBudget:    time.Minute,
		ApprovalTTL:  time.Minute,
		Tools:        tools,
		ProcessID:    "test",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()
	conversation, err := svc.CreateConversation(ctx)
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	run, err := svc.Submit(ctx, conversation.ID, "请触发失败", "")
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitFor(t, func() bool {
		detail, err := svc.RunDetail(ctx, run.ID)
		return err == nil && detail.Run.Status == session.RunCompleted
	})

	detail, err := svc.RunDetail(ctx, run.ID)
	if err != nil {
		t.Fatalf("RunDetail: %v", err)
	}
	if len(detail.Tools) != 1 || detail.Tools[0].Status != session.ToolFailed {
		t.Fatalf("工具执行记录 = %+v", detail.Tools)
	}
	if detail.Tools[0].Result != "工具执行失败: 磁盘只读" {
		t.Fatalf("执行结果 = %q", detail.Tools[0].Result)
	}

	_, messages, _, err := svc.Conversation(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("Conversation: %v", err)
	}
	toolMessages := 0
	hasFinal := false
	for _, message := range messages {
		switch message.Role {
		case session.RoleTool:
			toolMessages++
			if message.ToolCallID != "call_1" || message.Content != "工具执行失败: 磁盘只读" {
				t.Fatalf("工具消息错误: %+v", message)
			}
		case session.RoleAssistant:
			if message.Content == "已处理" {
				hasFinal = true
			}
		}
	}
	if toolMessages != 1 {
		t.Fatalf("配对工具消息数 = %d", toolMessages)
	}
	if !hasFinal {
		t.Fatalf("失败后未继续回填: %+v", messages)
	}

	// 历史回读时由执行记录恢复错误标记，保证失败结果不是“未知成功”。
	history, err := db.CompletedHistory(ctx, conversation.ID, "")
	if err != nil {
		t.Fatalf("CompletedHistory: %v", err)
	}
	restored := false
	for _, message := range history {
		if message.Role == session.RoleTool && message.ToolCallID == "call_1" {
			restored = true
			if !message.IsError || message.ToolStatus != string(agentcore.ToolFailed) {
				t.Fatalf("恢复的工具状态错误: %+v", message)
			}
		}
	}
	if !restored {
		t.Fatal("历史中缺少工具结果")
	}
}

// waitFor 轮询后台运行状态，避免依赖固定 sleep 时长。
func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("等待条件超时")
}
