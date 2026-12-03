package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"Pigo-agent/internal/agentcore"
	"Pigo-agent/internal/app"
)

// lockedBuffer 允许审批 goroutine 写提示的同时由测试读取输出。
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(data)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitContains(t *testing.T, buffer *lockedBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buffer.String(), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待输出 %q 超时: %q", want, buffer.String())
}

func modelEnv(serverURL string) func(string) string {
	return func(key string) string {
		switch key {
		case "PI_AGENT_BASE_URL":
			return serverURL + "/v1"
		case "PI_AGENT_MODEL":
			return "test"
		}
		return ""
	}
}

func sseText(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	data, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"delta":         map[string]any{"content": text},
			"finish_reason": "stop",
		}},
	})
	fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
}

// TestREPLDispatchModes 验证参数缺席、显式空白与额外位置参数的区分。
func TestREPLDispatchModes(t *testing.T) {
	emptyEnv := func(string) string { return "" }
	for _, tc := range []struct {
		name        string
		args        []string
		interactive bool
		want        int
	}{
		{name: "未提供任务且非交互", args: nil, interactive: false, want: 2},
		{name: "未提供任务在交互终端进入 REPL", args: nil, interactive: true, want: 0},
		{name: "显式空白任务", args: []string{"-p", "  "}, interactive: true, want: 2},
		{name: "显式空白任务非交互", args: []string{"-p", ""}, interactive: false, want: 2},
		{name: "额外位置参数", args: []string{"-p", "任务", "多余"}, interactive: true, want: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			input := strings.NewReader("")
			getenv := emptyEnv
			if tc.name == "未提供任务在交互终端进入 REPL" {
				// 该分支需要有效环境；模型端点不会被调用。
				getenv = modelEnv("http://127.0.0.1:1")
			}
			code := runWithInput(context.Background(), tc.args, getenv, input, tc.interactive, &stdout, &stderr)
			if code != tc.want {
				t.Fatalf("退出码 = %d, 期望 %d; stderr=%q", code, tc.want, stderr.String())
			}
		})
	}
}

// TestREPLTwoTurnsShareHistory 验证环境只装配一次，第二轮收到完整首轮且用户消息不重复。
func TestREPLTwoTurnsShareHistory(t *testing.T) {
	var setupCalls int
	original := setupAgentEnv
	setupAgentEnv = func(opts app.EnvOptions) (*app.Env, error) {
		setupCalls++
		return original(opts)
	}
	defer func() { setupAgentEnv = original }()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request wireModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("解码请求: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		last := request.Messages[len(request.Messages)-1]
		switch last.Content {
		case "第一问":
			sseText(w, "答一")
		case "第二问":
			var firstUser, firstAnswer, secondUser int
			for _, message := range request.Messages {
				switch {
				case message.Role == "user" && message.Content == "第一问":
					firstUser++
				case message.Role == "assistant" && message.Content == "答一":
					firstAnswer++
				case message.Role == "user" && message.Content == "第二问":
					secondUser++
				}
			}
			if firstUser != 1 || firstAnswer != 1 || secondUser != 1 {
				t.Errorf("第二轮历史错误: 第一问=%d 答一=%d 第二问=%d %+v", firstUser, firstAnswer, secondUser, request.Messages)
			}
			sseText(w, "答二")
		default:
			t.Errorf("意外请求: %+v", last)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()

	root := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := runWithInput(context.Background(), []string{"-workdir", root}, modelEnv(server.URL),
		strings.NewReader("第一问\n第二问\n/exit\n"), true, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("退出码 = %d; stderr=%q", code, stderr.String())
	}
	if setupCalls != 1 {
		t.Fatalf("环境装配次数 = %d", setupCalls)
	}
	if strings.Count(stdout.String(), "答一") != 1 || strings.Count(stdout.String(), "答二") != 1 {
		t.Fatalf("助手文本重复或缺失: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "pi> ") {
		t.Fatalf("缺少提示符: %q", stderr.String())
	}
}

// TestREPLResumesNamedSession 验证进程重启后从 SQLite 续接完整轮次。
func TestREPLResumesNamedSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request wireModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("解码请求: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		last := request.Messages[len(request.Messages)-1]
		switch last.Content {
		case "第一轮":
			sseText(w, "一")
		case "第二轮":
			var firstUser, firstAnswer int
			for _, message := range request.Messages {
				if message.Role == "user" && message.Content == "第一轮" {
					firstUser++
				}
				if message.Role == "assistant" && message.Content == "一" {
					firstAnswer++
				}
			}
			if firstUser != 1 || firstAnswer != 1 {
				t.Errorf("重启后历史未恢复: 第一轮=%d 一=%d %+v", firstUser, firstAnswer, request.Messages)
			}
			sseText(w, "二")
		default:
			t.Errorf("意外请求: %+v", last)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()

	root := t.TempDir()
	dbPath := filepath.Join(root, "sessions.db")
	for _, step := range []struct{ input, want string }{
		{"第一轮\n/exit\n", "一\n"},
		{"第二轮\n/exit\n", "二\n"},
	} {
		var stdout, stderr bytes.Buffer
		args := []string{"-workdir", root, "-session", "project", "-session-db", dbPath}
		if code := runWithInput(context.Background(), args, modelEnv(server.URL), strings.NewReader(step.input), true, &stdout, &stderr); code != 0 {
			t.Fatalf("退出码 = %d; stderr=%q", code, stderr.String())
		}
		if stdout.String() != step.want {
			t.Fatalf("stdout = %q, 期望 %q", stdout.String(), step.want)
		}
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("会话库不存在: %v", err)
	}
}

// TestREPLContinuesAfterRecoverableFailure 验证失败轮次不进入历史，之后仍可提问。
func TestREPLContinuesAfterRecoverableFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request wireModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("解码请求: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		last := request.Messages[len(request.Messages)-1]
		switch last.Content {
		case "失败":
			w.WriteHeader(http.StatusBadGateway)
		case "继续":
			for _, message := range request.Messages {
				if message.Content == "失败" {
					t.Errorf("失败轮次不应进入历史: %+v", request.Messages)
				}
			}
			sseText(w, "继续完成")
		default:
			t.Errorf("意外请求: %+v", last)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	code := runWithInput(context.Background(), []string{"-workdir", t.TempDir()}, modelEnv(server.URL),
		strings.NewReader("失败\n继续\n/exit\n"), true, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("退出码 = %d; stderr=%q", code, stderr.String())
	}
	if stdout.String() != "继续完成\n" {
		t.Fatalf("stdout = %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "运行结束（failed）") {
		t.Fatalf("未展示失败终态: %q", stderr.String())
	}
}

// TestREPLDisplayFallsBackAndDoesNotDuplicate 验证增量与终态文本只展示一次。
func TestREPLDisplayFallsBackAndDoesNotDuplicate(t *testing.T) {
	final := agentcore.AssistantMessage{Content: []agentcore.Block{agentcore.Text{Text: "终态"}}}
	for _, tc := range []struct {
		name string
		emit []agentcore.Event
		want string
	}{
		{name: "终态补显", emit: []agentcore.Event{agentcore.MessageEnded{Message: final}}, want: "终态\n"},
		{
			name: "有增量不重复",
			emit: []agentcore.Event{
				agentcore.TextDelta{Text: "终态"},
				agentcore.MessageEnded{Message: final},
			},
			want: "终态\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			display := &replDisplay{out: &out}
			for _, event := range tc.emit {
				if err := display.emit(context.Background(), event); err != nil {
					t.Fatal(err)
				}
			}
			if err := display.finish(); err != nil {
				t.Fatal(err)
			}
			if out.String() != tc.want {
				t.Fatalf("输出 = %q, 期望 %q", out.String(), tc.want)
			}
		})
	}
}

// stepReader 允许测试逐字节控制输入，便于稳定覆盖审批边界。
type stepReader struct {
	bytes chan byte
	once  sync.Once
}

func (r *stepReader) Read(buffer []byte) (int, error) {
	b, ok := <-r.bytes
	if !ok {
		return 0, io.EOF
	}
	buffer[0] = b
	return 1, nil
}

func (r *stepReader) Close() error {
	r.once.Do(func() { close(r.bytes) })
	return nil
}

func (r *stepReader) send(text string) {
	for i := 0; i < len(text); i++ {
		r.bytes <- text[i]
	}
}

// TestApprovalBoundaryDropsPartialLine 验证边界前尚未成行的输入不会与
// 之后的输入拼接成授权，旧行也不能跨代次成为本次回答。
func TestApprovalBoundaryDropsPartialLine(t *testing.T) {
	reader := &stepReader{bytes: make(chan byte)}
	source := newTerminalInput(reader)
	defer source.Close()

	reader.send("ye")
	deadline := time.Now().Add(time.Second)
	for source.partialLen() != 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if source.partialLen() != 2 {
		t.Fatalf("部分行未组装: %d", source.partialLen())
	}

	epoch := source.BeginApproval()
	if source.partialLen() != 0 {
		t.Fatal("审批边界未清空部分行")
	}
	reader.send("s\n")
	line, err := source.ReadApprovalLine(context.Background(), epoch)
	if err != nil || line != "s" {
		t.Fatalf("边界后输入 = %q err=%v，旧的部分行不应参与授权", line, err)
	}
}

// TestTerminalInputCloseStopsReader 验证退出时读取 goroutine 能被回收。
func TestTerminalInputCloseStopsReader(t *testing.T) {
	reader, writer := io.Pipe()
	input := newTerminalInput(reader)

	done := make(chan error, 1)
	go func() { done <- input.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close 未能停止读取 goroutine")
	}
	_ = writer.Close()
	select {
	case <-input.done:
	default:
		t.Fatal("读取 goroutine 未结束")
	}
	// 重复关闭应保持幂等。
	if err := input.Close(); err != nil {
		t.Fatalf("重复 Close: %v", err)
	}
}

// TestApprovalRejectsPrePastedYes 验证审批前已排队的 yes 不能充当授权。
func TestApprovalRejectsPrePastedYes(t *testing.T) {
	source := newTerminalInput(strings.NewReader("yes\n"))
	// 等待输入源结束，确保 yes 与 EOF 都已排队。
	<-source.done

	var output bytes.Buffer
	hooks := &cliHooks{source: source, output: &output, allowWrite: true}
	decision, err := hooks.Before(context.Background(),
		agentcore.ToolCall{Arguments: `{}`},
		agentcore.Tool{Definition: agentcore.ToolDefinition{Name: "edit_file"}, RequiresApproval: true})
	if decision != agentcore.DecisionDeny || !errors.Is(err, errInputClosed) {
		t.Fatalf("预输入 yes 不应授权: decision=%v err=%v", decision, err)
	}
	if !hooks.inputClosed {
		t.Fatal("审批 EOF 应结束交互")
	}
}

// TestApprovalAcceptsYesAfterPrompt 验证提示发出后的独立 yes 才被接受。
func TestApprovalAcceptsYesAfterPrompt(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	source := newTerminalInput(reader)
	output := &lockedBuffer{}
	hooks := &cliHooks{source: source, output: output, allowWrite: true}

	type result struct {
		decision agentcore.Decision
		err      error
	}
	done := make(chan result, 1)
	go func() {
		decision, err := hooks.Before(context.Background(),
			agentcore.ToolCall{Arguments: `{"path":"a.txt"}`},
			agentcore.Tool{Definition: agentcore.ToolDefinition{Name: "edit_file"}, RequiresApproval: true})
		done <- result{decision: decision, err: err}
	}()

	waitContains(t, output, "仅本次批准")
	if _, err := io.WriteString(writer, "yes\n"); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || got.decision != agentcore.DecisionAllow {
		t.Fatalf("提示后 yes 应授权: decision=%v err=%v", got.decision, got.err)
	}
}

// TestApprovalCancelKeepsNextLine 验证取消审批不会留下第二个读取者抢走下一行。
func TestApprovalCancelKeepsNextLine(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	source := newTerminalInput(reader)
	output := &lockedBuffer{}
	hooks := &cliHooks{source: source, output: output, allowWrite: true}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := hooks.Before(ctx,
			agentcore.ToolCall{Arguments: `{}`},
			agentcore.Tool{Definition: agentcore.ToolDefinition{Name: "run_command"}, RequiresApproval: true})
		done <- err
	}()

	waitContains(t, output, "仅本次批准")
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("取消审批错误 = %v", err)
	}

	if _, err := io.WriteString(writer, "下一任务\n"); err != nil {
		t.Fatal(err)
	}
	line, err := source.ReadLine(context.Background())
	if err != nil || line != "下一任务" {
		t.Fatalf("下一行 = %q err=%v", line, err)
	}
}
