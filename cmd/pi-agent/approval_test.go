package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"Pigo-agent/internal/agentcore"
)

func TestApprovalDefaultsToReject(t *testing.T) {
	for _, input := range []string{"", "yes", "\n", "y\n", "no\n", "yes\n"} {
		var output bytes.Buffer
		h := &cliHooks{input: bufio.NewReader(strings.NewReader(input)), output: &output, allowWrite: true}
		decision, err := h.Before(context.Background(),
			agentcore.ToolCall{Arguments: `{"path":"file","new_text":"\u001b[2J"}`},
			agentcore.Tool{Definition: agentcore.ToolDefinition{Name: "edit_file"}, RequiresApproval: true})
		if input == "yes\n" {
			if err != nil || decision != agentcore.DecisionAllow {
				t.Fatalf("input=%q decision=%v err=%v", input, decision, err)
			}
		} else if err != nil || decision != agentcore.DecisionDeny {
			t.Fatalf("input=%q decision=%v err=%v", input, decision, err)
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
	if _, err := h.Before(ctx, agentcore.ToolCall{}, agentcore.Tool{RequiresApproval: true}); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消=%v", err)
	}
}
