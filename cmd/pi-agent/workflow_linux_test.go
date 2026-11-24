package main

import (
	"bytes"
	"context"
	"crypto/sha256"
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

func TestCodingWorkflow(t *testing.T) {
	for _, approve := range []bool{true, false} {
		t.Run(fmt.Sprint(approve), func(t *testing.T) {
			dir := t.TempDir()
			before := "package demo\nfunc Value() int { return 1 }\n"
			for name, content := range map[string]string{"go.mod": "module demo\n\ngo 1.25\n", "value.go": before, "value_test.go": "package demo\nimport \"testing\"\nfunc TestValue(t *testing.T) { if Value()!=2 { t.Fatal(Value()) } }\n"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			step := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Messages []llm.Message
					Tools    []llm.Tool
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				if len(req.Tools) != 6 {
					t.Errorf("工具数=%d", len(req.Tools))
				}
				last := req.Messages[len(req.Messages)-1]
				name := ""
				var args any
				final := ""
				switch step {
				case 0:
					name = "read_file"
					args = map[string]any{"path": "value.go"}
				case 1:
					if !strings.Contains(last.Content, "return 1") {
						t.Errorf("未读取源码: %s", last.Content)
					}
					name = "edit_file"
					args = map[string]any{"path": "value.go", "expected_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(before))), "old_text": "return 1", "new_text": "return 2"}
				case 2:
					if !approve {
						if !strings.Contains(last.Content, "用户拒绝") {
							t.Errorf("未回传拒绝: %s", last.Content)
						}
						final = "用户拒绝，未修改。"
						break
					}
					if !strings.Contains(last.Content, "已修改") {
						t.Errorf("未完成修改: %s", last.Content)
					}
					name = "run_command"
					args = map[string]any{"program": "go", "args": []string{"test", "."}, "timeout_seconds": 30}
				case 3:
					if !strings.Contains(last.Content, `"exit_code":0`) || !strings.Contains(last.Content, "ok") {
						t.Errorf("真实 Go 测试失败: %s", last.Content)
					}
					name = "read_file"
					args = map[string]any{"path": "value.go"}
				case 4:
					if !strings.Contains(last.Content, "return 2") {
						t.Errorf("修改未保存: %s", last.Content)
					}
					final = "已修改 value.go，go test . 通过。"
				default:
					t.Errorf("意外模型轮次 %d", step)
					final = "停止"
				}
				step++
				delta := map[string]any{"content": final}
				reason := "stop"
				if name != "" {
					b, _ := json.Marshal(args)
					delta = map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprint(step), "type": "function", "function": map[string]any{"name": name, "arguments": string(b)}}}}
					reason = "tool_calls"
				}
				data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": reason}}})
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
			}))
			defer server.Close()
			env := func(key string) string {
				switch key {
				case "PI_AGENT_BASE_URL":
					return server.URL + "/v1"
				case "PI_AGENT_MODEL":
					return "fake"
				}
				return ""
			}
			input := "no\n"
			if approve {
				input = "yes\nyes\n"
			}
			var stdout, stderr bytes.Buffer
			code := runWithInput(context.Background(), []string{"-workdir", dir, "-p", "让 Value 返回 2 并验证", "-allow-write"}, env, strings.NewReader(input), true, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("code=%d stderr=%s", code, stderr.String())
			}
			got, err := os.ReadFile(filepath.Join(dir, "value.go"))
			if err != nil {
				t.Fatal(err)
			}
			if approve && !strings.Contains(string(got), "return 2") || !approve && string(got) != before {
				t.Fatalf("文件内容 %q", got)
			}
			if !strings.Contains(stderr.String(), "expected_sha256") || !strings.Contains(stderr.String(), "new_text") {
				t.Fatal("审批未展示具体修改")
			}
		})
	}
}
