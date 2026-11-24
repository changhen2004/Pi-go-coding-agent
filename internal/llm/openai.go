package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// OpenAI 是 OpenAI 兼容 /chat/completions 客户端。
//
// base_url 约定：包含版本前缀（例如 https://api.openai.com/v1），
// 客户端只在末尾拼接 /chat/completions，不会自动补 /v1。
type OpenAI struct {
	baseURL string
	apiKey  string
	model   string
	client  *http.Client
}

// NewOpenAI 创建模型连接。
func NewOpenAI(baseURL, apiKey, model string) *OpenAI {
	return &OpenAI{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		model:   model,
		client:  &http.Client{},
	}
}

// ChatStream 发起一次真实 SSE 请求。
func (o *OpenAI) ChatStream(ctx context.Context, req Request) (Stream, error) {
	body := openAIRequest{
		Model:         o.model,
		Messages:      toWireMessages(req.Messages),
		Tools:         req.Tools,
		MaxTokens:     req.MaxTokens,
		Temperature:   req.Temperature,
		Stream:        true,
		StreamOptions: &streamOptions{IncludeUsage: true},
	}
	if req.Model != "" {
		body.Model = req.Model
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("编码模型请求: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/chat/completions", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if o.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+o.apiKey)
	}

	resp, err := o.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("请求模型服务: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return nil, fmt.Errorf("%w: HTTP %d: %s", ErrUpstream, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return newStream(resp.Body), nil
}

// --- OpenAI wire types ---

type openAIRequest struct {
	Model         string         `json:"model"`
	Messages      []Message      `json:"messages"`
	Tools         []Tool         `json:"tools,omitempty"`
	MaxTokens     int            `json:"max_tokens,omitempty"`
	Temperature   *float64       `json:"temperature,omitempty"`
	Stream        bool           `json:"stream,omitempty"`
	StreamOptions *streamOptions `json:"stream_options,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type openAIAPIError struct {
	Message string `json:"message"`
}

// toWireMessages 补齐历史消息中可能缺失的默认值。
func toWireMessages(msgs []Message) []Message {
	out := make([]Message, 0, len(msgs))
	for _, m := range msgs {
		cp := m
		for i := range cp.ToolCalls {
			if cp.ToolCalls[i].Type == "" {
				cp.ToolCalls[i].Type = "function"
			}
		}
		out = append(out, cp)
	}
	return out
}
