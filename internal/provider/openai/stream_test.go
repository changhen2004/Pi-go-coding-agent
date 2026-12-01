package openai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"Pigo-agent/internal/agentcore"
)

// TestStreamAssemblesFragmentedToolCall 验证分片工具参数能被完整组装。
func TestStreamAssemblesFragmentedToolCall(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		lines := []string{
			`data: {"choices":[{"delta":{"content":"正在读取"},"finish_reason":null}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"pa"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"a.txt\"}"}}]},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
		}
		for _, line := range lines {
			fmt.Fprintln(w, line)
			fmt.Fprintln(w)
		}
	}))
	defer server.Close()

	var deltas strings.Builder
	message := New(server.URL, "", "test-model").Stream(context.Background(), agentcore.Request{}, func(delta string) {
		deltas.WriteString(delta)
	})
	if message.StopReason != agentcore.StopToolCalls {
		t.Fatalf("停止原因 = %s (%s)", message.StopReason, message.ErrorMessage)
	}
	if agentcore.TextContent(message) != "正在读取" || deltas.String() != "正在读取" {
		t.Fatalf("content = %q / %q", agentcore.TextContent(message), deltas.String())
	}
	calls := agentcore.ToolCalls(message)
	if len(calls) != 1 {
		t.Fatalf("tool calls = %d", len(calls))
	}
	call := calls[0]
	if call.ID != "call_1" || call.Name != "read_file" {
		t.Fatalf("tool call = %+v", call)
	}
	if call.Arguments != `{"path":"a.txt"}` {
		t.Fatalf("arguments = %s", call.Arguments)
	}
}

// TestStreamPreservesInvalidJSONArguments 验证无效参数保留原文，交由工具 Prepare 失败回填。
func TestStreamPreservesInvalidJSONArguments(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"echo","arguments":"not-json"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	message := New(server.URL, "", "test-model").Stream(context.Background(), agentcore.Request{}, nil)
	calls := agentcore.ToolCalls(message)
	if message.StopReason != agentcore.StopToolCalls || len(calls) != 1 || calls[0].Arguments != "not-json" {
		t.Fatalf("message = %+v", message)
	}
}

func TestStreamRejectsTruncatedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"半截"}}]}`)
		fmt.Fprintln(w)
	}))
	defer server.Close()

	message := New(server.URL, "", "test-model").Stream(context.Background(), agentcore.Request{}, nil)
	if message.StopReason != agentcore.StopError {
		t.Fatalf("停止原因 = %s", message.StopReason)
	}
	if agentcore.TextContent(message) != "半截" {
		t.Fatalf("部分文本未保留: %q", agentcore.TextContent(message))
	}
	if !strings.Contains(message.ErrorMessage, "SSE") {
		t.Fatalf("错误 = %s", message.ErrorMessage)
	}
}
