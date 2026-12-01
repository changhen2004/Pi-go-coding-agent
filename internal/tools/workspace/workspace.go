package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"Pigo-agent/internal/agentcore"
)

const (
	maxEntries   = 64
	maxFileBytes = 256 << 10
	maxPageBytes = 8 << 10
	maxLineBytes = 1024
	maxPageLines = 80
)

// ReadOnlyTools 在调用方持有的根目录上提供只读工具。
func ReadOnlyTools(root *os.Root) []agentcore.Tool {
	return []agentcore.Tool{
		{
			Definition: agentcore.ToolDefinition{
				Name:        "list_directory",
				Description: "列出工作区目录的直接子项，根目录使用点号，目录名以 / 结尾。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`),
			},
			Prepare: func(args json.RawMessage) (agentcore.ExecuteFunc, error) {
				var input struct {
					Path string `json:"path"`
				}
				if err := decodeArgs(args, &input); err != nil {
					return nil, err
				}
				return func(ctx context.Context) (string, error) {
					if err := ctx.Err(); err != nil {
						return "", err
					}
					return listDirectory(root, input.Path)
				}, nil
			},
		},
		{
			Definition: agentcore.ToolDefinition{
				Name:        "read_file",
				Description: "带行号读取工作区内的 UTF-8 文本。start_line 默认从第 1 行开始，按结果中的下一页行号继续。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"start_line":{"type":"integer","minimum":1}},"required":["path"],"additionalProperties":false}`),
			},
			Prepare: func(args json.RawMessage) (agentcore.ExecuteFunc, error) {
				input := struct {
					Path      string `json:"path"`
					StartLine *int   `json:"start_line"`
				}{}
				if err := decodeArgs(args, &input); err != nil {
					return nil, err
				}
				startLine := 1
				if input.StartLine != nil {
					startLine = *input.StartLine
				}
				if startLine < 1 {
					return nil, errors.New("start_line 必须大于等于 1")
				}
				return func(ctx context.Context) (string, error) {
					if err := ctx.Err(); err != nil {
						return "", err
					}
					return readFile(root, input.Path, startLine)
				}, nil
			},
		},
		searchTool(root),
	}
}

func decodeArgs(args json.RawMessage, dest any) error {
	if !agentcore.IsJSONObject(args) {
		return errors.New("工具参数必须是 JSON 对象")
	}
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dest); err != nil {
		return fmt.Errorf("解析工具参数: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("工具参数必须只有一个 JSON 对象")
	}
	return nil
}

func openPath(root *os.Root, path string, directory bool) (*os.File, error) {
	local, err := filepath.Localize(path)
	if err != nil || strings.ContainsAny(path, "\\:") {
		return nil, errors.New("请使用工作区相对路径，路径分隔符使用 /")
	}

	var current string
	var expected os.FileInfo
	for part := range strings.SplitSeq(local, string(filepath.Separator)) {
		if part != "." && excludedName(part) {
			return nil, errors.New("工具不读取隐藏路径或 config.env")
		}
		current = filepath.Join(current, part)
		expected, err = root.Lstat(current)
		if err != nil {
			return nil, err
		}
		if expected.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("工具不跟随符号链接")
		}
	}
	if (directory && !expected.IsDir()) || (!directory && !expected.Mode().IsRegular()) {
		return nil, errors.New("路径类型不匹配，请指定目录或普通文件")
	}

	file, err := root.Open(local)
	if err != nil {
		return nil, err
	}
	actual, err := file.Stat()
	if err == nil && os.SameFile(expected, actual) {
		return file, nil
	}
	file.Close()
	if err != nil {
		return nil, err
	}
	return nil, errors.New("打开期间路径发生变化")
}

func excludedName(name string) bool {
	return strings.HasPrefix(name, ".") || strings.EqualFold(name, "config.env")
}

func listDirectory(root *os.Root, path string) (string, error) {
	dir, err := openPath(root, path, true)
	if err != nil {
		return "", err
	}
	defer dir.Close()

	entries, err := dir.ReadDir(maxEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries[:min(len(entries), maxEntries)] {
		name := entry.Name()
		if excludedName(name) || strings.ContainsAny(name, "\\:") {
			continue
		}
		switch {
		case entry.IsDir():
			names = append(names, name+"/")
		case entry.Type().IsRegular():
			names = append(names, name)
		}
	}
	slices.Sort(names)
	result, err := json.Marshal(struct {
		Entries   []string `json:"entries"`
		Truncated bool     `json:"truncated"`
	}{Entries: names, Truncated: len(entries) > maxEntries})
	return string(result), err
}

func readText(root *os.Root, path string) ([]byte, error) {
	file, err := openPath(root, path, false)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	content, err := io.ReadAll(io.LimitReader(file, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(content) > maxFileBytes {
		return nil, fmt.Errorf("文件大小超过 %d KiB", maxFileBytes>>10)
	}
	if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
		return nil, errors.New("仅支持 UTF-8 文本文件")
	}
	return content, nil
}

func readFile(root *os.Root, path string, startLine int) (string, error) {
	content, err := readText(root, path)
	if err != nil {
		return "", err
	}

	var output strings.Builder
	fmt.Fprintf(&output, "sha256=%x\n", sha256.Sum256(content))
	lineNumber := 0
	for line := range strings.Lines(string(content)) {
		lineNumber++
		if lineNumber < startLine {
			continue
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if len(line) > maxLineBytes {
			end := maxLineBytes
			for !utf8.RuneStart(line[end]) {
				end--
			}
			line = line[:end] + " [单行已截断]"
		}
		if lineNumber-startLine >= maxPageLines || output.Len()+len(line)+32 > maxPageBytes {
			fmt.Fprintf(&output, "下一页 start_line=%d", lineNumber)
			break
		}
		fmt.Fprintf(&output, "%d: %s\n", lineNumber, line)
	}
	if lineNumber < startLine {
		output.WriteString("指定行起没有内容")
	}
	return output.String(), nil
}
