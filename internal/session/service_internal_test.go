package session

import (
	"strings"
	"testing"
)

func TestGroupTurnsRejectsUnpairedToolCall(t *testing.T) {
	messages := []Message{
		{RunID: "r1", Seq: 1, Role: RoleUser, Content: "问题"},
		{RunID: "r1", Seq: 2, Role: RoleAssistant, ToolCalls: []ToolCall{{
			ID: "call_1", Type: "function",
			Function: FunctionCall{Name: "read_file", Arguments: "{}"},
		}}},
	}
	if _, err := groupTurns(messages); err == nil || !strings.Contains(err.Error(), "缺少结果") {
		t.Fatalf("不完整历史错误 = %v", err)
	}

	messages = append(messages, Message{
		RunID: "r1", Seq: 3, Role: RoleTool, Content: "结果",
		ToolCallID: "call_1", Name: "read_file",
	})
	turns, err := groupTurns(messages)
	if err != nil {
		t.Fatalf("完整历史不应失败: %v", err)
	}
	if len(turns) != 1 || len(turns[0].Messages) != 3 {
		t.Fatalf("轮次 = %+v", turns)
	}
}
