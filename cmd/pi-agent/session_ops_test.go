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

	"Pigo-agent/internal/llm"
)

func TestCLIResumesReadOnlyOpsSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/query":
			if r.Method != http.MethodGet || r.URL.Query().Get("query") != "up" {
				t.Errorf("Prometheus 请求无效: %s %s", r.Method, r.URL)
			}
			fmt.Fprint(w, `{"status":"success","data":{"result":[{"metric":{"job":"demo"},"value":[1700000000,"1"]}]}}`)
			return
		case strings.HasPrefix(r.URL.Path, "/api/queues/"):
			if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/orders") {
				t.Errorf("RabbitMQ 请求无效: %s %s", r.Method, r.URL)
			}
			fmt.Fprint(w, `{"name":"orders","messages":7}`)
			return
		}

		var req struct {
			Tools    []llm.Tool
			Messages []llm.Message
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) < 2 {
			t.Errorf("模型请求无效: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(req.Tools) != 7 {
			t.Errorf("应有三个工作区工具和四个运维工具，实际 %d", len(req.Tools))
		}
		messages := req.Messages
		last := messages[len(messages)-1]
		if last.Role == llm.RoleUser && last.Content == "失败" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch {
		case last.Role == llm.RoleUser && last.Content == "首次查询":
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"metrics","type":"function","function":{"name":"prometheus_query","arguments":"{\"query\":\"up\"}"}},{"index":1,"id":"queue","type":"function","function":{"name":"rabbitmq_queue_status","arguments":"{\"queue\":\"orders\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		case last.Role == llm.RoleTool:
			if len(messages) < 5 || messages[len(messages)-2].ToolCallID != "metrics" ||
				!strings.Contains(messages[len(messages)-2].Content, `"job":"demo"`) ||
				last.ToolCallID != "queue" || !strings.Contains(last.Content, `"messages":7`) {
				t.Errorf("运维结果回填无效: %+v", messages)
			}
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"查询完成"},"finish_reason":"stop"}]}`+"\n\n")
		case last.Role == llm.RoleUser && last.Content == "续接查询":
			if len(messages) != 7 || messages[1].Content != "首次查询" || messages[3].ToolCallID != "metrics" ||
				messages[4].ToolCallID != "queue" || messages[5].Content != "查询完成" {
				t.Errorf("历史未按完整轮次恢复: %+v", messages)
			}
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"续接完成"},"finish_reason":"stop"}]}`+"\n\n")
		default:
			t.Errorf("意外消息: %+v", last)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	root := t.TempDir()
	cfg := filepath.Join(root, "config.env")
	body := fmt.Sprintf("prometheus: {enabled: true, url: %q}\nrabbitmq: {enabled: true, management_url: %q}\n", server.URL, server.URL)
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"PI_AGENT_BASE_URL": server.URL + "/v1", "PI_AGENT_MODEL": "test"}
	for _, step := range []struct {
		prompt string
		code   int
		reply  string
	}{
		{"首次查询", 0, "查询完成"},
		{"失败", 1, ""},
		{"续接查询", 0, "续接完成"},
	} {
		var stdout, stderr bytes.Buffer
		args := []string{"-workdir", root, "-ops-config", cfg, "-session", "ops", "-session-db", filepath.Join(root, "sessions.db"), "-p", step.prompt}
		code := run(context.Background(), args, func(key string) string { return env[key] }, &stdout, &stderr)
		if code != step.code || strings.TrimSpace(stdout.String()) != step.reply {
			t.Fatalf("任务 %q: 退出码=%d stdout=%q stderr=%q", step.prompt, code, stdout.String(), stderr.String())
		}
	}
}
