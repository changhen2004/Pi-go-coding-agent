package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"Pigo-agent/internal/agentcore"
)

// EditTools 提供有审批标记的创建和精确替换；调用方必须通过审批钩子执行。
func EditTools(root *os.Root) []agentcore.Tool {
	return []agentcore.Tool{
		{
			Definition: agentcore.ToolDefinition{
				Name: "create_file", Description: "创建不存在的 UTF-8 文件，父目录必须存在；不覆盖已有文件。需要逐次审批。",
				Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"],"additionalProperties":false}`),
			},
			RequiresApproval: true,
			Prepare: func(args json.RawMessage) (agentcore.ExecuteFunc, error) {
				var in struct {
					Path    string  `json:"path"`
					Content *string `json:"content"`
				}
				if err := decodeArgs(args, &in); err != nil {
					return nil, err
				}
				if in.Content == nil {
					return nil, errors.New("缺少 content")
				}
				if err := writablePath(root, in.Path); err != nil {
					return nil, err
				}
				if err := validText([]byte(*in.Content)); err != nil {
					return nil, err
				}
				return func(ctx context.Context) (string, error) {
					if err := ctx.Err(); err != nil {
						return "", err
					}
					f, err := root.OpenFile(in.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
					if err != nil {
						return "", err
					}
					_, writeErr := f.WriteString(*in.Content)
					closeErr := f.Close()
					if err := errors.Join(writeErr, closeErr); err != nil {
						return "", agentcore.Unknown(err)
					}
					return fmt.Sprintf("已创建 %s，sha256=%x", in.Path, sha256.Sum256([]byte(*in.Content))), nil
				}, nil
			},
		},
		{
			Definition: agentcore.ToolDefinition{
				Name: "edit_file", Description: "先读取文件取得 sha256，再用唯一匹配的 old_text 精确替换为 new_text；哈希不符或匹配不唯一时拒绝。需要逐次审批。",
				Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"expected_sha256":{"type":"string"},"old_text":{"type":"string","minLength":1},"new_text":{"type":"string"}},"required":["path","expected_sha256","old_text","new_text"],"additionalProperties":false}`),
			},
			RequiresApproval: true,
			Prepare: func(args json.RawMessage) (agentcore.ExecuteFunc, error) {
				var in struct {
					Path string  `json:"path"`
					Hash string  `json:"expected_sha256"`
					Old  string  `json:"old_text"`
					New  *string `json:"new_text"`
				}
				if err := decodeArgs(args, &in); err != nil {
					return nil, err
				}
				if in.Old == "" || in.New == nil {
					return nil, errors.New("old_text 不能为空，new_text 必须提供")
				}
				if in.Old == *in.New {
					return nil, errors.New("旧文本和新文本相同，无需修改")
				}
				if err := writablePath(root, in.Path); err != nil {
					return nil, err
				}
				return func(ctx context.Context) (string, error) {
					before, err := readText(root, in.Path)
					if err != nil {
						return "", err
					}
					if fmt.Sprintf("%x", sha256.Sum256(before)) != in.Hash {
						return "", errors.New("文件版本变化或哈希缺失，请重新读取后再编辑")
					}
					old := []byte(in.Old)
					first := bytes.Index(before, old)
					if first < 0 || bytes.Contains(before[first+1:], old) {
						return "", errors.New("old_text 必须且只能匹配一次")
					}
					after := bytes.Replace(before, old, []byte(*in.New), 1)
					if err := validText(after); err != nil {
						return "", err
					}
					info, err := root.Lstat(in.Path)
					if err != nil {
						return "", err
					}
					tmp := path.Join(path.Dir(in.Path), ".pi-edit-"+rand.Text())
					f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
					if err != nil {
						return "", err
					}
					defer root.Remove(tmp)
					_, writeErr := f.Write(after)
					modeErr := f.Chmod(info.Mode().Perm())
					syncErr := f.Sync()
					closeErr := f.Close()
					if err := errors.Join(writeErr, modeErr, syncErr, closeErr); err != nil {
						return "", err
					}
					current, err := readText(root, in.Path)
					if err != nil {
						return "", err
					}
					if !bytes.Equal(before, current) {
						return "", errors.New("写入前文件已变化，请重新读取")
					}
					if err := ctx.Err(); err != nil {
						return "", err
					}
					if err := root.Rename(tmp, in.Path); err != nil {
						return "", err
					}
					return fmt.Sprintf("已修改 %s，sha256=%x；请运行相关验证", in.Path, sha256.Sum256(after)), nil
				}, nil
			},
		},
	}
}

func validText(content []byte) error {
	if len(content) > maxFileBytes || !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
		return errors.New("内容必须为不超过 256 KiB 的 UTF-8 文本，不能包含 NUL")
	}
	return nil
}

func writablePath(root *os.Root, name string) error {
	if _, err := filepath.Localize(name); err != nil || name == "." ||
		strings.ContainsAny(name, "\\:") || excludedName(path.Base(name)) {
		return errors.New("请使用非隐藏的工作区相对文件路径")
	}
	f, err := openPath(root, path.Dir(name), true)
	if err != nil {
		return err
	}
	return f.Close()
}
