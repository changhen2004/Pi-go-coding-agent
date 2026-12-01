// Package openai 提供 OpenAI 兼容的 /chat/completions 流式客户端。
//
// 它只负责一次模型请求：不保存会话、不执行工具、不做重试或自动路由。
// 跨层消息在这里转换为 wire DTO，响应再组装为 agentcore 的助手终态。
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"Pigo-agent/internal/agentcore"
)

// Client 是 OpenAI 兼容模型连接。
//
// base_url 约定：包含版本前缀（例如 https://api.openai.com/v1），
// 客户端只在末尾拼接 /chat/completions，不会自动补 /v1。
type Client struct {
	baseURL string
	apiKey  string
	model   string
	client  *http.Client
}

// New 创建模型连接。
func New(baseURL, apiKey, model string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		model:   model,
		client:  &http.Client{},
	}
}

// NewStream 返回可交给运行时的 StreamFunc。
func NewStream(baseURL, apiKey, model string) agentcore.StreamFunc {
	return New(baseURL, apiKey, model).Stream
}

// Stream 发起一次真实 SSE 请求并组装唯一助手终态。
func (c *Client) Stream(ctx context.Context, request agentcore.Request, emit func(string)) agentcore.AssistantMessage {
	body, err := c.encodeRequest(request)
	if err != nil {
		return terminalMessage(ctx, fmt.Errorf("编码模型请求: %w", err), "")
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return terminalMessage(ctx, err, "")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.client.Do(httpReq)
	if err != nil {
		return terminalMessage(ctx, fmt.Errorf("请求模型服务: %w", err), "")
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return terminalMessage(ctx, fmt.Errorf("模型服务返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg))), "")
	}
	return readStream(ctx, resp.Body, emit)
}

func (c *Client) encodeRequest(request agentcore.Request) ([]byte, error) {
	messages := make([]wireMessage, 0, len(request.Messages)+1)
	if request.System != "" {
		messages = append(messages, wireMessage{Role: "system", Content: request.System})
	}
	for _, message := range request.Messages {
		switch value := message.(type) {
		case agentcore.UserMessage:
			messages = append(messages, wireMessage{Role: "user", Content: value.Text})
		case agentcore.AssistantMessage:
			calls := make([]wireToolCall, 0, len(agentcore.ToolCalls(value)))
			for _, call := range agentcore.ToolCalls(value) {
				calls = append(calls, wireToolCall{
					ID:   call.ID,
					Type: "function",
					Function: wireFunctionCall{
						Name: call.Name, Arguments: call.Arguments,
					},
				})
			}
			messages = append(messages, wireMessage{
				Role: "assistant", Content: agentcore.TextContent(value), ToolCalls: calls,
			})
		case agentcore.ToolResultMessage:
			messages = append(messages, wireMessage{
				Role: "tool", Content: value.Text, ToolCallID: value.CallID, Name: value.Name,
			})
		}
	}

	tools := make([]wireTool, 0, len(request.Tools))
	for _, definition := range request.Tools {
		parameters := definition.Parameters
		if len(parameters) == 0 {
			parameters = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		tools = append(tools, wireTool{
			Type: "function",
			Function: wireFunction{
				Name: definition.Name, Description: definition.Description, Parameters: parameters,
			},
		})
	}

	return json.Marshal(wireRequest{
		Model:         c.model,
		Messages:      messages,
		Tools:         tools,
		MaxTokens:     request.MaxOutputTokens,
		Stream:        true,
		StreamOptions: &wireStreamOptions{IncludeUsage: true},
	})
}

// --- wire types ---

type wireRequest struct {
	Model         string             `json:"model"`
	Messages      []wireMessage      `json:"messages"`
	Tools         []wireTool         `json:"tools,omitempty"`
	MaxTokens     int                `json:"max_tokens,omitempty"`
	Stream        bool               `json:"stream,omitempty"`
	StreamOptions *wireStreamOptions `json:"stream_options,omitempty"`
}

type wireStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	Name       string         `json:"name,omitempty"`
}

type wireToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function wireFunctionCall `json:"function"`
}

type wireFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireTool struct {
	Type     string       `json:"type"`
	Function wireFunction `json:"function"`
}

type wireFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type wireUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type wireAPIError struct {
	Message string `json:"message"`
}

// terminalMessage 把失败统一转换为 error/aborted 终态，并保留已有文本。
func terminalMessage(ctx context.Context, err error, partial string) agentcore.AssistantMessage {
	reason := agentcore.StopError
	if ctx.Err() != nil {
		reason = agentcore.StopAborted
	}
	message := agentcore.AssistantMessage{StopReason: reason, ErrorMessage: err.Error()}
	if partial != "" {
		message.Content = []agentcore.Block{agentcore.Text{Text: partial}}
	}
	return message
}
