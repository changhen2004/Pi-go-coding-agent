package agentcore

import (
	"encoding/json"
	"fmt"
)

const (
	eventRunStarted   = "runStarted"
	eventTurnStarted  = "turnStarted"
	eventTextDelta    = "textDelta"
	eventMessageEnded = "messageEnded"
	eventToolStarted  = "toolStarted"
	eventToolEnded    = "toolEnded"
	eventTurnEnded    = "turnEnded"
	eventRunEnded     = "runEnded"
)

// MarshalEvent 把事件编码为带 type 标签的 JSON。
func MarshalEvent(event Event) ([]byte, error) {
	switch value := event.(type) {
	case RunStarted:
		return json.Marshal(struct {
			Type string `json:"type"`
		}{Type: eventRunStarted})
	case TurnStarted:
		return json.Marshal(struct {
			Type  string `json:"type"`
			Round int    `json:"round"`
		}{Type: eventTurnStarted, Round: value.Round})
	case TextDelta:
		return json.Marshal(struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{Type: eventTextDelta, Text: value.Text})
	case MessageEnded:
		message, err := MarshalMessage(value.Message)
		if err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type    string          `json:"type"`
			Message json.RawMessage `json:"message"`
		}{Type: eventMessageEnded, Message: message})
	case ToolStarted:
		call, err := marshalToolCall(value.Call)
		if err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type string          `json:"type"`
			Call json.RawMessage `json:"call"`
		}{Type: eventToolStarted, Call: call})
	case ToolEnded:
		call, err := marshalToolCall(value.Call)
		if err != nil {
			return nil, err
		}
		result, err := MarshalMessage(value.Result)
		if err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type   string          `json:"type"`
			Call   json.RawMessage `json:"call"`
			Result json.RawMessage `json:"result"`
		}{Type: eventToolEnded, Call: call, Result: result})
	case TurnEnded:
		return json.Marshal(struct {
			Type string `json:"type"`
		}{Type: eventTurnEnded})
	case RunEnded:
		result, err := marshalResult(value.Result)
		if err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type   string          `json:"type"`
			Result json.RawMessage `json:"result"`
		}{Type: eventRunEnded, Result: result})
	default:
		return nil, fmt.Errorf("未知事件类型 %T", event)
	}
}

// UnmarshalEvent 从带 type 标签的 JSON 还原事件。
func UnmarshalEvent(data []byte) (Event, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, fmt.Errorf("解析事件: %w", err)
	}
	if object == nil {
		return nil, fmt.Errorf("事件不能为 null")
	}
	eventType, err := requiredString(object, "type")
	if err != nil {
		return nil, err
	}
	switch eventType {
	case eventRunStarted:
		return RunStarted{}, nil
	case eventTurnStarted:
		raw, ok := object["round"]
		if !ok || isNull(raw) {
			return nil, fmt.Errorf("缺少 round")
		}
		var round int
		if err := json.Unmarshal(raw, &round); err != nil {
			return nil, fmt.Errorf("round 必须是整数")
		}
		return TurnStarted{Round: round}, nil
	case eventTextDelta:
		text, err := requiredString(object, "text")
		if err != nil {
			return nil, err
		}
		return TextDelta{Text: text}, nil
	case eventMessageEnded:
		raw, ok := object["message"]
		if !ok || isNull(raw) {
			return nil, fmt.Errorf("缺少 message")
		}
		message, err := UnmarshalMessage(raw)
		if err != nil {
			return nil, err
		}
		assistant, ok := message.(AssistantMessage)
		if !ok {
			return nil, fmt.Errorf("message 必须是助手消息")
		}
		return MessageEnded{Message: assistant}, nil
	case eventToolStarted:
		call, err := unmarshalToolCallField(object, "call")
		if err != nil {
			return nil, err
		}
		return ToolStarted{Call: call}, nil
	case eventToolEnded:
		call, err := unmarshalToolCallField(object, "call")
		if err != nil {
			return nil, err
		}
		raw, ok := object["result"]
		if !ok || isNull(raw) {
			return nil, fmt.Errorf("缺少 result")
		}
		message, err := UnmarshalMessage(raw)
		if err != nil {
			return nil, err
		}
		result, ok := message.(ToolResultMessage)
		if !ok {
			return nil, fmt.Errorf("result 必须是工具结果消息")
		}
		return ToolEnded{Call: call, Result: result}, nil
	case eventTurnEnded:
		return TurnEnded{}, nil
	case eventRunEnded:
		raw, ok := object["result"]
		if !ok || isNull(raw) {
			return nil, fmt.Errorf("缺少 result")
		}
		result, err := unmarshalResult(raw)
		if err != nil {
			return nil, err
		}
		return RunEnded{Result: result}, nil
	default:
		return nil, fmt.Errorf("未知事件标签 %q", eventType)
	}
}

func marshalToolCall(call ToolCall) (json.RawMessage, error) {
	return MarshalBlock(call)
}

func unmarshalToolCallField(object map[string]json.RawMessage, name string) (ToolCall, error) {
	raw, ok := object[name]
	if !ok || isNull(raw) {
		return ToolCall{}, fmt.Errorf("缺少 %s", name)
	}
	block, err := UnmarshalBlock(raw)
	if err != nil {
		return ToolCall{}, err
	}
	call, ok := block.(ToolCall)
	if !ok {
		return ToolCall{}, fmt.Errorf("%s 必须是工具调用", name)
	}
	return call, nil
}

func marshalResult(result Result) (json.RawMessage, error) {
	messages, err := MarshalMessages(result.Messages)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		Status   Status          `json:"status"`
		Reason   string          `json:"reason,omitempty"`
		Messages json.RawMessage `json:"messages"`
	}{Status: result.Status, Reason: result.Reason, Messages: messages})
}

func unmarshalResult(data []byte) (Result, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return Result{}, fmt.Errorf("解析运行结果: %w", err)
	}
	if object == nil {
		return Result{}, fmt.Errorf("运行结果不能为 null")
	}
	var status Status
	raw, ok := object["status"]
	if !ok || isNull(raw) {
		return Result{}, fmt.Errorf("缺少 status")
	}
	if err := json.Unmarshal(raw, &status); err != nil {
		return Result{}, fmt.Errorf("status 必须是字符串")
	}
	reason, err := optionalString(object, "reason")
	if err != nil {
		return Result{}, err
	}
	raw, ok = object["messages"]
	if !ok || isNull(raw) {
		return Result{}, fmt.Errorf("缺少 messages")
	}
	messages, err := UnmarshalMessages(raw)
	if err != nil {
		return Result{}, err
	}
	return Result{Status: status, Reason: reason, Messages: messages}, nil
}
