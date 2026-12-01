package agentcore

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// 本文件实现核心类型的固定标签编码。外部协议与旧数据库格式由各自的边界转换处理。

const (
	roleUser       = "user"
	roleAssistant  = "assistant"
	roleToolResult = "toolResult"

	blockText     = "text"
	blockToolCall = "toolCall"
)

// MarshalMessage 把消息编码为固定标签的 JSON。
func MarshalMessage(message Message) ([]byte, error) {
	switch value := message.(type) {
	case UserMessage:
		return json.Marshal(struct {
			Role string `json:"role"`
			Text string `json:"text"`
		}{Role: roleUser, Text: value.Text})
	case AssistantMessage:
		content := make([]json.RawMessage, 0, len(value.Content))
		for i, block := range value.Content {
			encoded, err := MarshalBlock(block)
			if err != nil {
				return nil, fmt.Errorf("编码内容块 %d: %w", i, err)
			}
			content = append(content, encoded)
		}
		return json.Marshal(struct {
			Role         string            `json:"role"`
			Content      []json.RawMessage `json:"content"`
			StopReason   StopReason        `json:"stopReason"`
			ErrorMessage string            `json:"errorMessage,omitempty"`
			Usage        Usage             `json:"usage"`
		}{
			Role: roleAssistant, Content: content, StopReason: value.StopReason,
			ErrorMessage: value.ErrorMessage, Usage: value.Usage,
		})
	case ToolResultMessage:
		return json.Marshal(struct {
			Role    string     `json:"role"`
			CallID  string     `json:"callId"`
			Name    string     `json:"name"`
			Text    string     `json:"text"`
			IsError bool       `json:"isError"`
			Status  ToolStatus `json:"status"`
		}{
			Role: roleToolResult, CallID: value.CallID, Name: value.Name,
			Text: value.Text, IsError: value.IsError, Status: value.Status,
		})
	default:
		return nil, fmt.Errorf("未知消息类型 %T", message)
	}
}

// UnmarshalMessage 从固定标签的 JSON 还原消息。
func UnmarshalMessage(data []byte) (Message, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, fmt.Errorf("解析消息: %w", err)
	}
	if object == nil {
		return nil, fmt.Errorf("消息不能为 null")
	}
	role, err := requiredString(object, "role")
	if err != nil {
		return nil, err
	}
	switch role {
	case roleUser:
		text, err := requiredString(object, "text")
		if err != nil {
			return nil, err
		}
		return UserMessage{Text: text}, nil
	case roleAssistant:
		content, err := requiredBlockArray(object, "content")
		if err != nil {
			return nil, err
		}
		stop := StopReasonUnknown
		if raw, ok := object["stopReason"]; ok {
			if isNull(raw) {
				return nil, fmt.Errorf("stopReason 不能为 null")
			}
			if err := json.Unmarshal(raw, &stop); err != nil {
				return nil, fmt.Errorf("解析 stopReason: %w", err)
			}
		}
		errorMessage, err := optionalString(object, "errorMessage")
		if err != nil {
			return nil, err
		}
		var usage Usage
		if raw, ok := object["usage"]; ok {
			if isNull(raw) {
				return nil, fmt.Errorf("usage 不能为 null")
			}
			if err := json.Unmarshal(raw, &usage); err != nil {
				return nil, fmt.Errorf("解析 usage: %w", err)
			}
		}
		return AssistantMessage{
			Content: content, StopReason: stop, ErrorMessage: errorMessage, Usage: usage,
		}, nil
	case roleToolResult:
		callID, err := requiredString(object, "callId")
		if err != nil {
			return nil, err
		}
		name, err := requiredString(object, "name")
		if err != nil {
			return nil, err
		}
		text, err := requiredString(object, "text")
		if err != nil {
			return nil, err
		}
		var isError bool
		if raw, ok := object["isError"]; ok {
			if isNull(raw) {
				return nil, fmt.Errorf("isError 不能为 null")
			}
			if err := json.Unmarshal(raw, &isError); err != nil {
				return nil, fmt.Errorf("解析 isError: %w", err)
			}
		}
		status := ToolStatus("")
		if raw, ok := object["status"]; ok {
			if isNull(raw) {
				return nil, fmt.Errorf("status 不能为 null")
			}
			if err := json.Unmarshal(raw, &status); err != nil {
				return nil, fmt.Errorf("解析 status: %w", err)
			}
		}
		return ToolResultMessage{
			CallID: callID, Name: name, Text: text, IsError: isError, Status: status,
		}, nil
	default:
		return nil, fmt.Errorf("未知消息角色 %q", role)
	}
}

// MarshalBlock 把内容块编码为固定标签的 JSON。
func MarshalBlock(block Block) (json.RawMessage, error) {
	switch value := block.(type) {
	case Text:
		return json.Marshal(struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{Type: blockText, Text: value.Text})
	case ToolCall:
		return json.Marshal(struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Type: blockToolCall, ID: value.ID, Name: value.Name, Arguments: value.Arguments})
	default:
		return nil, fmt.Errorf("未知内容块类型 %T", block)
	}
}

// UnmarshalBlock 从固定标签的 JSON 还原内容块。
func UnmarshalBlock(data []byte) (Block, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, fmt.Errorf("解析内容块: %w", err)
	}
	if object == nil {
		return nil, fmt.Errorf("内容块不能为 null")
	}
	blockType, err := requiredString(object, "type")
	if err != nil {
		return nil, err
	}
	switch blockType {
	case blockText:
		text, err := requiredString(object, "text")
		if err != nil {
			return nil, err
		}
		return Text{Text: text}, nil
	case blockToolCall:
		id, err := requiredString(object, "id")
		if err != nil {
			return nil, err
		}
		name, err := requiredString(object, "name")
		if err != nil {
			return nil, err
		}
		arguments, err := requiredString(object, "arguments")
		if err != nil {
			return nil, err
		}
		return ToolCall{ID: id, Name: name, Arguments: arguments}, nil
	default:
		return nil, fmt.Errorf("未知内容块标签 %q", blockType)
	}
}

// MarshalMessages 编码一组消息。
func MarshalMessages(messages []Message) ([]byte, error) {
	out := make([]json.RawMessage, 0, len(messages))
	for i, message := range messages {
		encoded, err := MarshalMessage(message)
		if err != nil {
			return nil, fmt.Errorf("消息 %d: %w", i, err)
		}
		out = append(out, encoded)
	}
	return json.Marshal(out)
}

// UnmarshalMessages 解码一组消息，错误信息包含数组位置。
func UnmarshalMessages(data []byte) ([]Message, error) {
	if isNull(data) {
		return nil, fmt.Errorf("消息数组不能为 null")
	}
	var raws []json.RawMessage
	if err := json.Unmarshal(data, &raws); err != nil {
		return nil, fmt.Errorf("解析消息数组: %w", err)
	}
	out := make([]Message, 0, len(raws))
	for i, raw := range raws {
		message, err := UnmarshalMessage(raw)
		if err != nil {
			return nil, fmt.Errorf("消息[%d]: %w", i, err)
		}
		out = append(out, message)
	}
	return out, nil
}

func requiredBlockArray(object map[string]json.RawMessage, name string) ([]Block, error) {
	raw, ok := object[name]
	if !ok {
		return nil, fmt.Errorf("缺少 %s", name)
	}
	if isNull(raw) {
		return nil, fmt.Errorf("%s 不能为 null", name)
	}
	var elements []json.RawMessage
	if err := json.Unmarshal(raw, &elements); err != nil {
		return nil, fmt.Errorf("%s 必须是数组", name)
	}
	out := make([]Block, 0, len(elements))
	for i, element := range elements {
		block, err := UnmarshalBlock(element)
		if err != nil {
			return nil, fmt.Errorf("%s[%d]: %w", name, i, err)
		}
		out = append(out, block)
	}
	return out, nil
}

func requiredString(object map[string]json.RawMessage, name string) (string, error) {
	raw, ok := object[name]
	if !ok {
		return "", fmt.Errorf("缺少 %s", name)
	}
	if isNull(raw) {
		return "", fmt.Errorf("%s 不能为 null", name)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("%s 必须是字符串", name)
	}
	return value, nil
}

func optionalString(object map[string]json.RawMessage, name string) (string, error) {
	raw, ok := object[name]
	if !ok {
		return "", nil
	}
	if isNull(raw) {
		return "", fmt.Errorf("%s 不能为 null", name)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("%s 必须是字符串", name)
	}
	return value, nil
}

func isNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// IsJSONObject 判断原始参数是否为完整的 JSON 对象；null、数组和其他标量都不算。
func IsJSONObject(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed)
}
