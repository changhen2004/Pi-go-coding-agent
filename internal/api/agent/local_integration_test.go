package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"Pigo-agent/internal/agentcore"
	"Pigo-agent/internal/provider/openai"
	"Pigo-agent/internal/runtime"
	"Pigo-agent/internal/session"
	"Pigo-agent/internal/store"
)

type modelRequest struct {
	Messages []struct {
		Role       string `json:"role"`
		Content    string `json:"content"`
		ToolCallID string `json:"tool_call_id"`
	} `json:"messages"`
}

func TestLocalConversationRunEventsAndApprovalWithoutToken(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req modelRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			t.Errorf("模型请求无效: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		if last.Content == "等待取消" {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if last.Role == "user" {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call1","type":"function","function":{"name":"approval_test","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		} else if last.Role == "tool" && last.Content == "执行成功" {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"完成"},"finish_reason":"stop"}]}`+"\n\n")
		} else {
			t.Errorf("工具结果未回填: %+v", last)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()

	db, err := store.Open(filepath.Join(t.TempDir(), "http.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	toolSet, err := runtime.NewToolSet([]agentcore.Tool{{
		Definition:       agentcore.ToolDefinition{Name: "approval_test", Description: "验证审批后才执行"},
		RequiresApproval: true,
		Prepare: func(json.RawMessage) (agentcore.ExecuteFunc, error) {
			return func(context.Context) (string, error) { return "执行成功", nil }, nil
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := session.New(db, session.Options{
		Models: map[string]session.Model{"test": {Provider: openai.NewStream(model.URL, "", "test")}},
		Tools:  toolSet,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := svc.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	}()
	api := httptest.NewServer(New(svc, nil))
	defer api.Close()
	client := &http.Client{Timeout: 3 * time.Second}
	request := func(method, path, body string, status int, dst any) {
		t.Helper()
		req, err := http.NewRequest(method, api.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			content, _ := io.ReadAll(resp.Body)
			t.Fatalf("%s %s: status=%d body=%s", method, path, resp.StatusCode, content)
		}
		if dst != nil {
			if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	var conversation session.Conversation
	request("POST", "/v1/conversations", "", 201, &conversation)
	base := "/v1/conversations/" + conversation.ID
	var submitted struct {
		RunID string `json:"run_id"`
	}
	request("POST", base+"/messages", `{"content":"运行审批"}`, 202, &submitted)
	runPath := "/v1/runs/" + submitted.RunID
	stream, err := client.Get(api.URL + runPath + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if stream.StatusCode != http.StatusOK || !strings.HasPrefix(stream.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE 响应无效: %s", stream.Status)
	}
	var pending struct{ Approvals []approvalView }
	deadline := time.Now().Add(2 * time.Second)
	for len(pending.Approvals) == 0 && time.Now().Before(deadline) {
		request("GET", runPath+"/approvals", "", 200, &pending)
		if len(pending.Approvals) == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if len(pending.Approvals) != 1 || pending.Approvals[0].Arguments != "{}" {
		t.Fatalf("待审批项无效: %+v", pending)
	}
	decision := "/v1/approvals/" + pending.Approvals[0].ID + "/decision"
	request("POST", decision, `{"decision":"approve"}`, 200, nil)
	request("POST", decision, `{"decision":"approve"}`, 409, nil)
	events, err := io.ReadAll(stream.Body)
	if err != nil || !strings.Contains(string(events), "event: snapshot") ||
		!strings.Contains(string(events), "event: text_delta") || !strings.Contains(string(events), "event: run_finished") {
		t.Fatalf("事件序列无效: %s, err=%v", events, err)
	}
	var detail session.RunDetail
	request("GET", runPath, "", 200, &detail)
	if detail.Run == nil || detail.Run.Status != session.RunCompleted || len(detail.Tools) != 1 || detail.Tools[0].Result != "执行成功" {
		t.Fatalf("运行结果无效: %+v", detail)
	}
	var history struct{ Messages []session.Message }
	request("GET", base, "", 200, &history)
	if len(history.Messages) != 4 || history.Messages[2].ToolCallID != "call1" {
		t.Fatalf("持久化消息无效: %+v", history)
	}

	request("POST", base+"/messages", `{"content":"等待取消"}`, 202, &submitted)
	runPath = "/v1/runs/" + submitted.RunID
	request("POST", runPath+"/cancel", "", 200, nil)
	request("GET", runPath, "", 200, &detail)
	if detail.Run.Status != session.RunCanceled {
		t.Fatalf("取消后状态: %s", detail.Run.Status)
	}
	request("POST", "/v1/auth/login", "{}", 404, nil)
	request("POST", "/v1/auth/logout", "", 404, nil)
	request("GET", "/v1/me", "", 404, nil)
}

func TestLocalHTTPRejectsRemoteAndCrossOriginRequests(t *testing.T) {
	for _, tc := range []struct{ addr, host, origin string }{
		{"192.0.2.1:4040", "localhost:8091", ""},
		{"127.0.0.1:4040", "external.invalid:8091", ""},
		{"127.0.0.1:4040", "localhost:8091", "https://external.invalid"},
	} {
		req := httptest.NewRequest("POST", "http://"+tc.host+"/v1/conversations", nil)
		req.RemoteAddr = tc.addr
		req.Header.Set("Origin", tc.origin)
		rec := httptest.NewRecorder()
		New(nil, nil).ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("边界请求未拒绝: %+v，status=%d", tc, rec.Code)
		}
	}
}
