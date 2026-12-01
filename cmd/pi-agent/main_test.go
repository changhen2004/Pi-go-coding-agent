package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// wire 请求结构：模型端点收到的是 OpenAI 兼容协议，不是核心 JSON。
type wireModelRequest struct {
	Model    string `json:"model"`
	Stream   bool   `json:"stream"`
	Tools    []wireTool
	Messages []wireMessage
}

type wireTool struct {
	Type     string `json:"type"`
	Function struct {
		Name string `json:"name"`
	} `json:"function"`
}

type wireMessage struct {
	Role       string `json:"role"`
	Content    string `json:"content"`
	ToolCallID string `json:"tool_call_id"`
	Name       string `json:"name"`
}

func TestRunReadsWorkspaceThroughModel(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("请求路径 = %s", r.URL.Path)
		}
		var request wireModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.Model != "test-model" || !request.Stream || len(request.Tools) != 3 ||
			request.Tools[0].Function.Name != "list_directory" || request.Tools[1].Function.Name != "read_file" {
			t.Errorf("模型请求参数不匹配: %+v", request)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		last := request.Messages[len(request.Messages)-1]
		switch last.Role {
		case "user":
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"read-1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"main.go\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		case "tool":
			if last.ToolCallID != "read-1" || !strings.Contains(last.Content, "1: package main\n") {
				t.Errorf("模型收到错误的工具结果: %+v", last)
			}
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"main.go:1 声明了 main 包。"},"finish_reason":"stop"}]}`+"\n\n")
		default:
			t.Errorf("意外的消息角色: %s", last.Role)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	env := map[string]string{
		"PI_AGENT_BASE_URL": server.URL + "/v1",
		"PI_AGENT_MODEL":    "test-model",
	}
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"-workdir", root, "-p", "入口文件是什么？"}, func(key string) string {
		return env[key]
	}, &stdout, &stderr)
	if code != 0 || stderr.Len() != 0 || strings.TrimSpace(stdout.String()) != "main.go:1 声明了 main 包。" {
		t.Fatalf("退出码=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}
