package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"Pigo-agent/internal/agentcore"
)

// CommandTool 运行用户批准的本地进程；工作目录不是安全沙箱。
func CommandTool(dir string) agentcore.Tool {
	return agentcore.Tool{
		Definition: agentcore.ToolDefinition{
			Name: "run_command", Description: "在工作区运行程序与参数数组，默认不经过 shell。返回退出码和合并输出。以当前用户权限执行，可访问工作区外资源；必须逐次审批。最长 120 秒。",
			Parameters: json.RawMessage(`{"type":"object","properties":{"program":{"type":"string"},"args":{"type":"array","items":{"type":"string"}},"timeout_seconds":{"type":"integer","minimum":1,"maximum":120}},"required":["program","args"],"additionalProperties":false}`),
		},
		RequiresApproval: true,
		Prepare: func(args json.RawMessage) (agentcore.ExecuteFunc, error) {
			in := struct {
				Program string    `json:"program"`
				Args    *[]string `json:"args"`
				Timeout int       `json:"timeout_seconds"`
			}{Timeout: 30}
			if err := decodeArgs(args, &in); err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.Program) == "" || in.Args == nil || in.Timeout < 1 || in.Timeout > 120 {
				return nil, errors.New("program、args 必须提供，timeout_seconds 必须为 1 至 120")
			}
			return func(ctx context.Context) (string, error) {
				ctx, cancel := context.WithTimeout(ctx, time.Duration(in.Timeout)*time.Second)
				defer cancel()
				if err := ctx.Err(); err != nil {
					return "", err
				}
				cmd := exec.CommandContext(ctx, in.Program, (*in.Args)...)
				cmd.Dir = dir
				// 这些凭据由 Agent 使用，命令无需继承。
				cmd.Env = []string{}
				for _, value := range os.Environ() {
					key, _, _ := strings.Cut(value, "=")
					switch key {
					case "PI_AGENT_API_KEY", "RABBITMQ_PASSWORD":
					default:
						cmd.Env = append(cmd.Env, value)
					}
				}
				output := &boundedOutput{}
				cmd.Stdout = output
				cmd.Stderr = output
				cmd.WaitDelay = time.Second
				if err := configureCommand(cmd); err != nil {
					return "", err
				}
				if err := cmd.Start(); err != nil {
					return "", err
				}
				err := cmd.Wait()
				cleanupCommand(cmd)
				if ctx.Err() != nil {
					return "", agentcore.Unknown(fmt.Errorf("命令被中断，可能已产生副作用：%w", ctx.Err()))
				}
				var exitErr *exec.ExitError
				if err != nil && !errors.As(err, &exitErr) {
					return "", agentcore.Unknown(err)
				}
				result := struct {
					ExitCode  int    `json:"exit_code"`
					Output    string `json:"output"`
					Truncated bool   `json:"truncated"`
				}{cmd.ProcessState.ExitCode(), strings.ToValidUTF8(output.buffer.String(), "�"), output.truncated}
				data, marshalErr := json.Marshal(result)
				if err != nil {
					return "", fmt.Errorf("命令失败: %s", data)
				}
				return string(data), marshalErr
			}, nil
		},
	}
}

type boundedOutput struct {
	mu        sync.Mutex
	buffer    bytes.Buffer
	truncated bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	remaining := maxPageBytes - b.buffer.Len()
	if n > remaining {
		b.truncated = true
		p = p[:remaining]
	}
	b.buffer.Write(p)
	return n, nil
}
