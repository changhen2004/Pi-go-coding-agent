package agentcore

import (
	"strings"
	"testing"
)

func TestMessageRoundTrip(t *testing.T) {
	messages := []Message{
		UserMessage{Text: "问题"},
		AssistantMessage{
			Content: []Block{
				Text{Text: "回答"},
				ToolCall{ID: "call_1", Name: "read_file", Arguments: `{"path":"a.txt"}`},
			},
			StopReason: StopToolCalls,
			Usage:      Usage{PromptTokens: 3, CompletionTokens: 4, TotalTokens: 7},
		},
		ToolResultMessage{CallID: "call_1", Name: "read_file", Text: "内容", IsError: true, Status: ToolFailed},
	}

	data, err := MarshalMessages(messages)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := UnmarshalMessages(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 3 {
		t.Fatalf("消息数 = %d", len(decoded))
	}
	assistant, ok := decoded[1].(AssistantMessage)
	if !ok || assistant.StopReason != StopToolCalls || len(assistant.Content) != 2 {
		t.Fatalf("助手消息 = %+v", decoded[1])
	}
	call, ok := assistant.Content[1].(ToolCall)
	if !ok || call.ID != "call_1" || call.Arguments != `{"path":"a.txt"}` {
		t.Fatalf("工具调用 = %+v", assistant.Content[1])
	}
	result, ok := decoded[2].(ToolResultMessage)
	if !ok || !result.IsError || result.Status != ToolFailed {
		t.Fatalf("工具结果 = %+v", decoded[2])
	}
}

func TestUnmarshalRejectsUnknownLabelsAndLocatesArrayErrors(t *testing.T) {
	if _, err := UnmarshalMessage([]byte(`{"role":"system","text":"x"}`)); err == nil ||
		!strings.Contains(err.Error(), "未知消息角色") {
		t.Fatalf("未知角色错误 = %v", err)
	}
	if _, err := UnmarshalMessage([]byte(`{"role":"assistant","content":[{"type":"unknown"}]}`)); err == nil ||
		!strings.Contains(err.Error(), "content[0]") {
		t.Fatalf("未知块错误 = %v", err)
	}
	if _, err := UnmarshalMessages([]byte(`[{"role":"user","text":"ok"}, null]`)); err == nil ||
		!strings.Contains(err.Error(), "消息[1]") {
		t.Fatalf("数组位置错误 = %v", err)
	}
	if _, err := UnmarshalMessage([]byte(`{"role":"user","text":null}`)); err == nil ||
		!strings.Contains(err.Error(), "不能为 null") {
		t.Fatalf("null 成员错误 = %v", err)
	}
}

func TestEventRoundTrip(t *testing.T) {
	assistant := AssistantMessage{
		Content:    []Block{Text{Text: "完成"}},
		StopReason: StopEnd,
	}
	events := []Event{
		RunStarted{},
		TurnStarted{Round: 2},
		TextDelta{Text: "增量"},
		MessageEnded{Message: assistant},
		ToolStarted{Call: ToolCall{ID: "c1", Name: "echo", Arguments: "{}"}},
		ToolEnded{
			Call:   ToolCall{ID: "c1", Name: "echo", Arguments: "{}"},
			Result: ToolResultMessage{CallID: "c1", Name: "echo", Text: "ok", Status: ToolSucceeded},
		},
		TurnEnded{},
		RunEnded{Result: Result{Status: StatusCompleted, Messages: []Message{assistant}}},
	}
	for _, event := range events {
		data, err := MarshalEvent(event)
		if err != nil {
			t.Fatalf("%T: %v", event, err)
		}
		if _, err := UnmarshalEvent(data); err != nil {
			t.Fatalf("%T: %v (%s)", event, err, data)
		}
	}
	if _, err := UnmarshalEvent([]byte(`{"type":"unknown"}`)); err == nil ||
		!strings.Contains(err.Error(), "未知事件标签") {
		t.Fatalf("未知事件错误 = %v", err)
	}
}
