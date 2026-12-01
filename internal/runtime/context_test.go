package runtime

import (
	"context"
	"strings"
	"testing"

	"Pigo-agent/internal/agentcore"
)

// TestDefaultPrepareKeepsRecentWholeTurns 验证从最近向前选取完整轮次，不拆开一轮消息。
func TestDefaultPrepareKeepsRecentWholeTurns(t *testing.T) {
	system := "系统提示"
	current := []agentcore.Message{agentcore.UserMessage{Text: "本次输入"}}
	oldTurn := agentcore.Turn{Messages: []agentcore.Message{
		agentcore.UserMessage{Text: strings.Repeat("a", 8000)},
		agentcore.AssistantMessage{Content: []agentcore.Block{agentcore.Text{Text: "旧回答"}}, StopReason: agentcore.StopEnd},
	}}
	recentTurn := agentcore.Turn{Messages: []agentcore.Message{
		agentcore.UserMessage{Text: "近期问题"},
		agentcore.AssistantMessage{Content: []agentcore.Block{agentcore.Text{Text: "近期回答"}}, StopReason: agentcore.StopEnd},
	}}

	required := 4 + EstimateTokens(system) + messageTokens(current[0])
	budget := required + turnTokens(recentTurn) + 10
	contextWindow := budget + 2048 + contextSafetyMargin

	request, err := DefaultPrepare(context.Background(), agentcore.Input{
		System:          system,
		History:         []agentcore.Turn{oldTurn, recentTurn},
		Messages:        current,
		ContextWindow:   contextWindow,
		MaxOutputTokens: 2048,
	})
	if err != nil {
		t.Fatalf("DefaultPrepare: %v", err)
	}
	if request.System != system {
		t.Fatalf("系统提示 = %q", request.System)
	}
	if len(request.Messages) != 3 {
		t.Fatalf("消息数 = %d，期望最近轮次 + 本次输入", len(request.Messages))
	}
	first, _ := request.Messages[0].(agentcore.UserMessage)
	if first.Text != "近期问题" {
		t.Fatalf("消息顺序 = %+v", request.Messages)
	}
	last, _ := request.Messages[len(request.Messages)-1].(agentcore.UserMessage)
	if last.Text != "本次输入" {
		t.Fatalf("末条消息 = %+v", request.Messages)
	}
}

func TestDefaultPrepareStopsWhenRequiredContentExceedsBudget(t *testing.T) {
	_, err := DefaultPrepare(context.Background(), agentcore.Input{
		System:          "系统",
		Messages:        []agentcore.Message{agentcore.UserMessage{Text: strings.Repeat("x", 10000)}},
		ContextWindow:   4096,
		MaxOutputTokens: 2048,
	})
	if err == nil {
		t.Fatal("必要内容超预算时应明确返错")
	}
}
