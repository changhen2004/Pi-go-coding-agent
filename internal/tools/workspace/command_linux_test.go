package workspace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"Pigo-agent/internal/agentcore"
)

func TestCommandResults(t *testing.T) {
	t.Setenv("RABBITMQ_PASSWORD", "test-password")
	run := CommandTool(t.TempDir()).Run
	for _, tc := range []struct {
		args   string
		want   string
		failed bool
	}{
		{`{"program":"printf","args":["%s","hello; echo unexpected"]}`, `"output":"hello; echo unexpected"`, false},
		{`{"program":"sh","args":["-c","echo failed; exit 3"]}`, `"exit_code":3`, true},
		{`{"program":"sh","args":["-c","test -z \"$RABBITMQ_PASSWORD\""]}`, `"exit_code":0`, false},
		{`{"program":"sh","args":["-c","yes x | head -c 20000"]}`, `"truncated":true`, false},
		{`{"program":"printf","args":[],"timeout_seconds":0}`, "", true},
	} {
		out, err := run(context.Background(), json.RawMessage(tc.args))
		if err != nil {
			out = err.Error()
		}
		if (err != nil) != tc.failed || !strings.Contains(out, tc.want) {
			t.Fatalf("out=%s err=%v", out, err)
		}
	}
}

func TestCommandTimeoutStopsChildren(t *testing.T) {
	dir := t.TempDir()
	start := time.Now()
	_, err := CommandTool(dir).Run(context.Background(), json.RawMessage(`{"program":"sh","args":["-c","(sleep 2; echo escaped > marker) & wait"],"timeout_seconds":1}`))
	if !agentcore.IsUnknown(err) || time.Since(start) > 3*time.Second {
		t.Fatalf("取消结果 %v elapsed=%s", err, time.Since(start))
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "marker")); !os.IsNotExist(err) {
		t.Fatal("取消后子进程仍写入文件")
	}
}
