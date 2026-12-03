// Package clisession 保存本地 CLI 的完整对话轮次，并负责旧数组格式的边界转换。
package clisession

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	_ "modernc.org/sqlite"

	"Pigo-agent/internal/agentcore"
)

// Store 按工作区路径与会话名称隔离对话。
type Store struct {
	db        *sql.DB
	workspace string
	name      string
}

// Open 打开本地会话库，新文件仅授予当前用户读写权限。
func Open(ctx context.Context, path, workspace, name string) (*Store, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		if err := f.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	} else {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("会话数据库必须是普通文件")
		}
	}

	dsnPath := filepath.ToSlash(path)
	if !strings.HasPrefix(dsnPath, "/") {
		dsnPath = "/" + dsnPath
	}
	dsn := url.URL{Scheme: "file", Path: dsnPath, RawQuery: "_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS cli_turns (
			id INTEGER PRIMARY KEY,
			workspace TEXT NOT NULL,
			name TEXT NOT NULL,
			messages TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS cli_turns_session ON cli_turns(workspace, name, id);
	`); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, workspace: workspace, name: name}, nil
}

// Close 释放连接。
func (s *Store) Close() error { return s.db.Close() }

// Load 返回最近的完整轮次与最新版本，供上下文预算进一步裁剪。
func (s *Store) Load(ctx context.Context) ([]agentcore.Turn, int64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, messages FROM cli_turns
		WHERE workspace = ? AND name = ? ORDER BY id DESC LIMIT 20
	`, s.workspace, s.name)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var history []agentcore.Turn
	var latest int64
	for rows.Next() {
		var id int64
		var data string
		if err := rows.Scan(&id, &data); err != nil {
			return nil, 0, err
		}
		if len(history) == 0 {
			latest = id
		}
		turn, err := decodeTurn(data)
		if err != nil {
			return nil, 0, fmt.Errorf("读取会话轮次 %d: %w", id, err)
		}
		history = append(history, turn)
	}
	slices.Reverse(history)
	return history, latest, rows.Err()
}

// Append 仅在会话版本未变化时追加一轮，返回实际插入的行 ID 作为新版本。
//
// 行 ID 在整个数据库中递增，不同会话交错写入时会跳号；调用方必须使用
// 返回值而不是旧版本加一。条件不成立时不插入任何行并返回冲突错误。
func (s *Store) Append(ctx context.Context, version int64, turn agentcore.Turn) (int64, error) {
	data, err := encodeTurn(turn)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.db.QueryRowContext(ctx, `
		INSERT INTO cli_turns(workspace, name, messages)
		SELECT ?, ?, ?
		WHERE COALESCE((SELECT MAX(id) FROM cli_turns WHERE workspace = ? AND name = ?), 0) = ?
		RETURNING id
	`, s.workspace, s.name, string(data), s.workspace, s.name, version).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errors.New("会话已被另一个进程更新，本轮未保存")
	}
	if err != nil {
		return 0, err
	}
	return id, nil
}

// --- 旧数组格式边界 ---
//
// 数据库继续使用 {role, content, tool_calls[], tool_call_id, name} 结构；
// 新终态通过可选的 is_error / status 字段携带，旧程序可忽略。

type legacyMessage struct {
	Role       string           `json:"role,omitempty"`
	Content    string           `json:"content,omitempty"`
	ToolCalls  []legacyToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	Name       string           `json:"name,omitempty"`
	IsError    *bool            `json:"is_error,omitempty"`
	Status     string           `json:"status,omitempty"`
}

type legacyToolCall struct {
	ID       string         `json:"id"`
	Type     string         `json:"type,omitempty"`
	Function legacyFunction `json:"function"`
}

type legacyFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func encodeTurn(turn agentcore.Turn) ([]byte, error) {
	messages := make([]legacyMessage, 0, len(turn.Messages))
	for _, message := range turn.Messages {
		encoded, err := encodeMessage(message)
		if err != nil {
			return nil, err
		}
		messages = append(messages, encoded)
	}
	return json.Marshal(messages)
}

func encodeMessage(message agentcore.Message) (legacyMessage, error) {
	switch value := message.(type) {
	case agentcore.UserMessage:
		return legacyMessage{Role: "user", Content: value.Text}, nil
	case agentcore.AssistantMessage:
		calls := make([]legacyToolCall, 0, len(agentcore.ToolCalls(value)))
		for _, call := range agentcore.ToolCalls(value) {
			calls = append(calls, legacyToolCall{
				ID: call.ID, Type: "function",
				Function: legacyFunction{Name: call.Name, Arguments: call.Arguments},
			})
		}
		return legacyMessage{
			Role: "assistant", Content: agentcore.TextContent(value), ToolCalls: calls,
		}, nil
	case agentcore.ToolResultMessage:
		isError := value.IsError
		return legacyMessage{
			Role: "tool", Content: value.Text, ToolCallID: value.CallID,
			Name: value.Name, IsError: &isError, Status: string(value.Status),
		}, nil
	default:
		return legacyMessage{}, fmt.Errorf("未知消息类型 %T", message)
	}
}

func decodeTurn(data string) (agentcore.Turn, error) {
	var messages []legacyMessage
	if err := json.Unmarshal([]byte(data), &messages); err != nil {
		return agentcore.Turn{}, err
	}
	turn := agentcore.Turn{Messages: make([]agentcore.Message, 0, len(messages))}
	for i, message := range messages {
		decoded, err := decodeMessage(message)
		if err != nil {
			return agentcore.Turn{}, fmt.Errorf("消息 %d: %w", i, err)
		}
		turn.Messages = append(turn.Messages, decoded)
	}
	if err := validatePairing(turn.Messages); err != nil {
		return agentcore.Turn{}, err
	}
	return turn, nil
}

// validatePairing 校验一轮历史中的工具调用与结果是否严格配对。
//
// 结果必须按调用的出现次序紧跟在同一助手消息之后：缺失、孤立、ID 或名称
// 错配，以及在补全本批调用前插入新的助手消息（跨消息串配）都视为损坏历史。
// 旧格式中一条助手消息包含多个顺序返回的调用仍然合法。
func validatePairing(messages []agentcore.Message) error {
	type pendingCall struct {
		id   string
		name string
	}
	var pending []pendingCall
	for i, message := range messages {
		switch value := message.(type) {
		case agentcore.UserMessage:
			if len(pending) > 0 {
				return fmt.Errorf("消息 %d: 用户消息出现在未完成的工具调用之前", i)
			}
		case agentcore.AssistantMessage:
			if len(pending) > 0 {
				return fmt.Errorf("消息 %d: 上一条助手消息的工具调用缺少结果", i)
			}
			for _, call := range agentcore.ToolCalls(value) {
				if call.ID == "" {
					return fmt.Errorf("消息 %d: 工具调用缺少 ID", i)
				}
				if call.Name == "" {
					return fmt.Errorf("消息 %d: 工具调用 %q 缺少名称", i, call.ID)
				}
				pending = append(pending, pendingCall{id: call.ID, name: call.Name})
			}
		case agentcore.ToolResultMessage:
			if len(pending) == 0 {
				return fmt.Errorf("消息 %d: 工具结果 %q 没有对应的调用", i, value.CallID)
			}
			expected := pending[0]
			if value.CallID != expected.id {
				return fmt.Errorf("消息 %d: 工具结果 %q 与期望的调用 %q 不匹配", i, value.CallID, expected.id)
			}
			if value.Name != "" && value.Name != expected.name {
				return fmt.Errorf("消息 %d: 工具结果名称 %q 与调用 %q 不匹配", i, value.Name, expected.name)
			}
			pending = pending[1:]
		}
	}
	if len(pending) > 0 {
		return fmt.Errorf("工具调用 %q 缺少结果", pending[0].id)
	}
	return nil
}

func decodeMessage(message legacyMessage) (agentcore.Message, error) {
	switch message.Role {
	case "user":
		return agentcore.UserMessage{Text: message.Content}, nil
	case "assistant":
		var content []agentcore.Block
		if message.Content != "" {
			content = append(content, agentcore.Text{Text: message.Content})
		}
		for _, call := range message.ToolCalls {
			content = append(content, agentcore.ToolCall{
				ID: call.ID, Name: call.Function.Name, Arguments: call.Function.Arguments,
			})
		}
		stop := agentcore.StopEnd
		if len(message.ToolCalls) > 0 {
			stop = agentcore.StopToolCalls
		}
		return agentcore.AssistantMessage{Content: content, StopReason: stop}, nil
	case "tool", "toolResult":
		// 旧记录缺少 IsError 时保持零值，不按文本猜测，也不据此推断操作成功。
		isError := message.IsError != nil && *message.IsError
		return agentcore.ToolResultMessage{
			CallID: message.ToolCallID, Name: message.Name, Text: message.Content,
			IsError: isError, Status: agentcore.ToolStatus(message.Status),
		}, nil
	default:
		return nil, fmt.Errorf("未知消息角色 %q", message.Role)
	}
}
