package session

import (
	"context"
	"path/filepath"
	"testing"

	"Pigo-agent/internal/agent/core"
	"Pigo-agent/internal/llm"
)

func TestStoreIsolatesWorkspaceAndRejectsStaleAppend(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "history.db")
	first, err := Open(ctx, path, "/one", "ops")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Open(ctx, path, "/two", "ops")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	turn := core.Turn{Messages: []llm.Message{
		{Role: llm.RoleUser, Content: "问题"},
		{Role: llm.RoleAssistant, Content: "回答"},
	}}
	if err := first.Append(ctx, 0, turn); err != nil {
		t.Fatal(err)
	}
	if err := first.Append(ctx, 0, turn); err == nil {
		t.Fatal("过期版本不应写入")
	}
	got, version, err := first.Load(ctx)
	if err != nil || len(got) != 1 || version == 0 {
		t.Fatalf("会话轮次错误: len=%d version=%d err=%v", len(got), version, err)
	}
	got, version, err = second.Load(ctx)
	if err != nil || len(got) != 0 || version != 0 {
		t.Fatalf("跨工作区读到会话: len=%d version=%d err=%v", len(got), version, err)
	}
}
