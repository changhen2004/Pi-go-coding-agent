package clisession

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"Pigo-agent/internal/agentcore"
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

	turn := agentcore.Turn{Messages: []agentcore.Message{
		agentcore.UserMessage{Text: "问题"},
		agentcore.AssistantMessage{Content: []agentcore.Block{agentcore.Text{Text: "回答"}}, StopReason: agentcore.StopEnd},
	}}
	id, err := first.Append(ctx, 0, turn)
	if err != nil || id == 0 {
		t.Fatalf("Append: id=%d err=%v", id, err)
	}
	if _, err := first.Append(ctx, 0, turn); err == nil {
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

// TestAppendReturnsActualIDAcrossSessions 验证版本来自实际插入行 ID：
// 不同会话交错写入会跳号，不能由旧版本加一推算。
func TestAppendReturnsActualIDAcrossSessions(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "history.db")
	first, err := Open(ctx, path, "/ws", "first")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Open(ctx, path, "/ws", "second")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	turn := agentcore.Turn{Messages: []agentcore.Message{
		agentcore.UserMessage{Text: "问题"},
		agentcore.AssistantMessage{Content: []agentcore.Block{agentcore.Text{Text: "回答"}}, StopReason: agentcore.StopEnd},
	}}
	firstID, err := first.Append(ctx, 0, turn)
	if err != nil {
		t.Fatal(err)
	}
	secondID, err := second.Append(ctx, 0, turn)
	if err != nil {
		t.Fatal(err)
	}
	if secondID <= firstID {
		t.Fatalf("不同会话行 ID 未前进: first=%d second=%d", firstID, secondID)
	}
	nextID, err := first.Append(ctx, firstID, turn)
	if err != nil {
		t.Fatal(err)
	}
	if nextID <= secondID {
		t.Fatalf("交错写入后版本未取实际行 ID: second=%d next=%d", secondID, nextID)
	}
	if _, err := first.Append(ctx, firstID, turn); err == nil {
		t.Fatal("过期版本不应写入")
	}
	history, version, err := first.Load(ctx)
	if err != nil || len(history) != 2 || version != nextID {
		t.Fatalf("会话状态错误: len=%d version=%d err=%v", len(history), version, err)
	}
}

// TestDecodeLegacyTurn 验证旧数组格式（字符串 content、tool_calls、tool_call_id）
// 可以续接，缺少 is_error 时按未知处理而不是猜测成功。
func TestDecodeLegacyTurn(t *testing.T) {
	data := `[
		{"role":"user","content":"读取"},
		{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]},
		{"role":"tool","content":"文件内容","tool_call_id":"call_1","name":"read_file"}
	]`
	turn, err := decodeTurn(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(turn.Messages) != 3 {
		t.Fatalf("消息数 = %d", len(turn.Messages))
	}
	assistant, ok := turn.Messages[1].(agentcore.AssistantMessage)
	if !ok || len(agentcore.ToolCalls(assistant)) != 1 {
		t.Fatalf("助手消息 = %+v", turn.Messages[1])
	}
	result, ok := turn.Messages[2].(agentcore.ToolResultMessage)
	if !ok || result.CallID != "call_1" || result.IsError || result.Status != "" {
		t.Fatalf("工具结果 = %+v", turn.Messages[2])
	}

	encoded, err := encodeTurn(turn)
	if err != nil {
		t.Fatal(err)
	}
	round, err := decodeTurn(string(encoded))
	if err != nil || len(round.Messages) != len(turn.Messages) {
		t.Fatalf("往返失败: %v %+v", err, round)
	}
}

// TestLoadLegacyTurnWithMultipleCalls 用真实临时 SQLite 验证旧格式中一条助手消息
// 包含多个顺序返回的工具调用仍可续接。
func TestLoadLegacyTurnWithMultipleCalls(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "history.db")
	store, err := Open(ctx, path, "/ws", "ops")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	data := `[
		{"role":"user","content":"读取"},
		{"role":"assistant","content":"","tool_calls":[
			{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}},
			{"id":"call_2","type":"function","function":{"name":"list_dir","arguments":"{}"}}
		]},
		{"role":"tool","content":"a","tool_call_id":"call_1","name":"read_file"},
		{"role":"tool","content":"b","tool_call_id":"call_2","name":"list_dir"},
		{"role":"assistant","content":"完成"}
	]`
	if _, err := store.db.ExecContext(ctx,
		`INSERT INTO cli_turns(workspace, name, messages) VALUES (?, ?, ?)`,
		"/ws", "ops", data); err != nil {
		t.Fatal(err)
	}

	history, version, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if version == 0 || len(history) != 1 {
		t.Fatalf("轮次 = %d version = %d", len(history), version)
	}
	if len(history[0].Messages) != 5 {
		t.Fatalf("消息数 = %d", len(history[0].Messages))
	}
	assistant, ok := history[0].Messages[1].(agentcore.AssistantMessage)
	if !ok || len(agentcore.ToolCalls(assistant)) != 2 {
		t.Fatalf("助手消息 = %+v", history[0].Messages[1])
	}
}

// TestLoadRejectsBrokenLegacyToolPairing 用真实临时 SQLite 验证缺失、孤立、错配
// 以及跨消息串配的旧轮次会被拒绝，而不会被静默丢弃或带病续接。
func TestLoadRejectsBrokenLegacyToolPairing(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "history.db")
	base, err := Open(ctx, path, "/ws", "base")
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()

	const call = `{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{}"}}]}`
	cases := []struct {
		name     string
		messages string
		want     string
	}{
		{
			name:     "缺少结果",
			messages: `[{"role":"user","content":"读取"},` + call + `]`,
			want:     "缺少结果",
		},
		{
			name:     "孤立结果",
			messages: `[{"role":"user","content":"读取"},{"role":"tool","content":"a","tool_call_id":"call_1","name":"read_file"}]`,
			want:     "没有对应的调用",
		},
		{
			name:     "ID 错配",
			messages: `[{"role":"user","content":"读取"},` + call + `,{"role":"tool","content":"a","tool_call_id":"call_2","name":"read_file"}]`,
			want:     "与期望的调用",
		},
		{
			name:     "名称错配",
			messages: `[{"role":"user","content":"读取"},` + call + `,{"role":"tool","content":"a","tool_call_id":"call_1","name":"write_file"}]`,
			want:     "名称",
		},
		{
			name: "跨消息串配",
			messages: `[{"role":"user","content":"读取"},` + call + `,` +
				`{"role":"assistant","content":"","tool_calls":[{"id":"call_2","type":"function","function":{"name":"list_dir","arguments":"{}"}}]},` +
				`{"role":"tool","content":"a","tool_call_id":"call_1","name":"read_file"}]`,
			want: "上一条助手消息的工具调用缺少结果",
		},
		{
			name: "结果次序错配",
			messages: `[{"role":"user","content":"读取"},` +
				`{"role":"assistant","content":"","tool_calls":[` +
				`{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{}"}},` +
				`{"id":"call_2","type":"function","function":{"name":"list_dir","arguments":"{}"}}]},` +
				`{"role":"tool","content":"b","tool_call_id":"call_2","name":"list_dir"},` +
				`{"role":"tool","content":"a","tool_call_id":"call_1","name":"read_file"}]`,
			want: "与期望的调用",
		},
		{
			name:     "用户消息插入未完成批次",
			messages: `[{"role":"user","content":"读取"},` + call + `,{"role":"user","content":"插队"},{"role":"tool","content":"a","tool_call_id":"call_1","name":"read_file"}]`,
			want:     "用户消息出现在未完成的工具调用之前",
		},
		{
			name:     "重复结果",
			messages: `[{"role":"user","content":"读取"},` + call + `,{"role":"tool","content":"a","tool_call_id":"call_1","name":"read_file"},{"role":"tool","content":"a","tool_call_id":"call_1","name":"read_file"}]`,
			want:     "没有对应的调用",
		},
		{
			name:     "调用缺少 ID",
			messages: `[{"role":"user","content":"读取"},{"role":"assistant","content":"","tool_calls":[{"id":"","type":"function","function":{"name":"read_file","arguments":"{}"}}]}]`,
			want:     "缺少 ID",
		},
		{
			name:     "调用缺少名称",
			messages: `[{"role":"user","content":"读取"},{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"arguments":"{}"}}]}]`,
			want:     "缺少名称",
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name := fmt.Sprintf("case-%d", i)
			if _, err := base.db.ExecContext(ctx,
				`INSERT INTO cli_turns(workspace, name, messages) VALUES (?, ?, ?)`,
				"/ws", name, tc.messages); err != nil {
				t.Fatal(err)
			}
			store, err := Open(ctx, path, "/ws", name)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if _, _, err := store.Load(ctx); err == nil {
				t.Fatal("损坏的工具调用配对不应加载")
			} else if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误 = %v，期望包含 %q", err, tc.want)
			}
		})
	}
}
