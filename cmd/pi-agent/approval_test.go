package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"Pigo-agent/internal/agent/core"
	"Pigo-agent/internal/llm"
	"Pigo-agent/internal/tools"
)

func TestApprovalDefaultsToReject(t *testing.T) {
	for _, input := range []string{"", "yes", "\n", "y\n", "no\n", "yes\n"} {
		var output bytes.Buffer
		h := &cliHooks{input: bufio.NewReader(strings.NewReader(input)), output: &output, allowWrite: true}
		err := h.BeginTool(context.Background(), llm.ToolCall{}, tools.Tool{Name: "edit_file", RequiresApproval: true}, json.RawMessage(`{"path":"file","new_text":"\u001b[2J"}`))
		if input == "yes\n" {
			if err != nil {
				t.Fatal(err)
			}
		} else if !errors.Is(err, core.ErrToolRejected) {
			t.Fatalf("input=%q err=%v", input, err)
		}
		if strings.Contains(output.String(), "\x1b") {
			t.Fatal("审批输出包含活动控制字符")
		}
	}
	var stdout, stderr bytes.Buffer
	if code := runWithInput(context.Background(), []string{"-p", "test", "-allow-write"}, func(string) string { return "" }, strings.NewReader("yes\n"), false, &stdout, &stderr); code != 2 {
		t.Fatal("非终端批准未拒绝")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h := &cliHooks{input: bufio.NewReader(strings.NewReader("yes\n")), output: &stderr, allowWrite: true}
	if err := h.BeginTool(ctx, llm.ToolCall{}, tools.Tool{RequiresApproval: true}, json.RawMessage(`{}`)); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消=%v", err)
	}
}
