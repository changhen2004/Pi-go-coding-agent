package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	qc "github.com/qdrant/go-client/qdrant"
	"google.golang.org/grpc"

	"Pigo-agent/internal/llm"
)

type readOnlyQdrant struct {
	qc.UnimplementedPointsServer
	qc.UnimplementedQdrantServer
}

func (readOnlyQdrant) HealthCheck(context.Context, *qc.HealthCheckRequest) (*qc.HealthCheckReply, error) {
	return &qc.HealthCheckReply{Version: "1.17.1"}, nil
}

func (readOnlyQdrant) Query(_ context.Context, req *qc.QueryPoints) (*qc.QueryResponse, error) {
	if req.GetCollectionName() != "test_runbooks" {
		return nil, fmt.Errorf("集合不匹配: %s", req.GetCollectionName())
	}
	return &qc.QueryResponse{Result: []*qc.ScoredPoint{{
		Payload: map[string]*qc.Value{"chunk_id": qc.NewValueString("backlog#0")},
		Score:   1,
	}}}, nil
}

func TestRunRetrievesKnowledgeWithoutIndexing(t *testing.T) {
	for _, key := range []string{"AGENT_RAG_ENABLED", "AGENT_TOOL_TIMEOUT", "EMBEDDING_BASE_URL", "EMBEDDING_MODEL", "QDRANT_URL"} {
		t.Setenv(key, "")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	vector := grpc.NewServer()
	qc.RegisterQdrantServer(vector, readOnlyQdrant{})
	qc.RegisterPointsServer(vector, readOnlyQdrant{})
	go func() { _ = vector.Serve(listener) }()
	t.Cleanup(vector.Stop)

	services := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/embeddings" {
			var req struct{ Input []string }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Input) != 1 || req.Input[0] != "queue" {
				t.Errorf("只应向量化检索词: %v, %v", req.Input, err)
			}
			fmt.Fprint(w, `{"data":[{"embedding":[1,0,0],"index":0}]}`)
			return
		}
		var req struct {
			Tools    []llm.Tool
			Messages []llm.Message
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			t.Errorf("模型请求无效: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(req.Tools) != 4 || req.Tools[0].Function.Name != "knowledge_search" {
			t.Errorf("缺少只读知识检索: %+v", req.Tools)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		last := req.Messages[len(req.Messages)-1]
		switch last.Role {
		case llm.RoleUser:
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"rag-1","type":"function","function":{"name":"knowledge_search","arguments":"{\"query\":\"queue\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		case llm.RoleTool:
			if last.ToolCallID != "rag-1" || !strings.Contains(last.Content, `"doc_id":"backlog"`) {
				t.Errorf("检索结果未回填: %+v", last)
			}
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"查询完成"},"finish_reason":"stop"}]}`+"\n\n")
		default:
			t.Errorf("意外消息角色: %s", last.Role)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer services.Close()

	root := t.TempDir()
	runbooks := filepath.Join(root, "runbooks")
	if err := os.Mkdir(runbooks, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runbooks, "backlog.md"), []byte("---\ndoc_id: backlog\n---\n# Backlog\nIncrease consumers.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(root, "config.env")
	body := fmt.Sprintf("rag: {enabled: true, docs_dir: %q}\nembedding: {base_url: %q, model: test}\nqdrant: {url: %q, collection: test_runbooks, dim: 3}\n",
		root, services.URL+"/v1", listener.Addr().String())
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"PI_AGENT_BASE_URL": services.URL + "/v1", "PI_AGENT_MODEL": "test"}
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"-workdir", root, "-rag-config", cfg, "-p", "查询 Runbook"}, func(key string) string { return env[key] }, &stdout, &stderr)
	if code != 0 || strings.TrimSpace(stdout.String()) != "查询完成" {
		t.Fatalf("退出码=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}
