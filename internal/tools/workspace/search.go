package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"strings"

	"Pigo-agent/internal/agentcore"
)

func searchTool(root *os.Root) agentcore.Tool {
	return agentcore.Tool{
		Definition: agentcore.ToolDefinition{
			Name:        "search_text",
			Description: "递归搜索工作区 UTF-8 文件中的字面文本，返回路径、行号和内容。最多检查 2000 项、返回 40 条；跳过隐藏路径、依赖目录、符号链接和不可读文件。",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"query":{"type":"string","minLength":1}},"required":["path","query"],"additionalProperties":false}`),
		},
		Prepare: func(args json.RawMessage) (agentcore.ExecuteFunc, error) {
			var input struct {
				Path  string `json:"path"`
				Query string `json:"query"`
			}
			if err := decodeArgs(args, &input); err != nil {
				return nil, err
			}
			if input.Query == "" || len(input.Query) > maxLineBytes {
				return nil, errors.New("query 必须为 1 至 1024 字节的字面文本")
			}
			return func(ctx context.Context) (string, error) {
				type match struct {
					Path string `json:"path"`
					Line int    `json:"line"`
					Text string `json:"text"`
				}
				result := struct {
					Matches   []match `json:"matches"`
					Truncated bool    `json:"truncated"`
					Skipped   int     `json:"skipped"`
				}{Matches: []match{}}
				size := 0
				truncated, skipped, err := walkSearchFiles(ctx, root, input.Path, func(name string, content []byte) bool {
					lineNo := 0
					for line := range strings.Lines(string(content)) {
						lineNo++
						line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
						if !strings.Contains(line, input.Query) {
							continue
						}
						if len(line) > maxLineBytes {
							line = strings.ToValidUTF8(line[:maxLineBytes], "") + " [单行已截断]"
						}
						if len(result.Matches) == 40 || size+len(name)+len(line) > maxPageBytes {
							return false
						}
						result.Matches = append(result.Matches, match{name, lineNo, line})
						size += len(name) + len(line)
					}
					return true
				})
				if err != nil {
					return "", err
				}
				result.Truncated, result.Skipped = truncated, skipped
				data, err := json.Marshal(result)
				return string(data), err
			}, nil
		},
	}
}

const maxSearchEntries = 2000

func walkSearchFiles(ctx context.Context, root *os.Root, start string, visit func(string, []byte) bool) (bool, int, error) {
	dirs := []string{start}
	remaining, skipped := maxSearchEntries, 0
	for i := 0; i < len(dirs); i++ {
		if err := ctx.Err(); err != nil {
			return false, skipped, err
		}
		dir, err := openPath(root, dirs[i], true)
		if err != nil {
			if i == 0 {
				return false, skipped, err
			}
			skipped++
			continue
		}
		// 额外读一项用于区分恰好达到预算与结果被截断。
		entries, readErr := dir.ReadDir(remaining + 1)
		dir.Close()
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			if i == 0 {
				return false, skipped, readErr
			}
			skipped++
		}
		truncated := len(entries) > remaining
		for _, entry := range entries[:min(len(entries), remaining)] {
			remaining--
			if err := ctx.Err(); err != nil {
				return false, skipped, err
			}
			name := entry.Name()
			if excludedName(name) || name == "node_modules" || name == "vendor" {
				continue
			}
			child := path.Join(dirs[i], name)
			if entry.IsDir() {
				dirs = append(dirs, child)
			} else if entry.Type().IsRegular() {
				content, err := readText(root, child)
				if err != nil {
					skipped++
				} else if !visit(child, content) {
					return true, skipped, nil
				}
			}
		}
		if truncated || remaining == 0 && i+1 < len(dirs) {
			return true, skipped, nil
		}
	}
	return false, skipped, nil
}
