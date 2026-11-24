// Package session 使用 SQLite 保存本地 CLI 的完整对话轮次。
package session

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

	"Pigo-agent/internal/agent/core"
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
func (s *Store) Load(ctx context.Context) ([]core.Turn, int64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, messages FROM cli_turns
		WHERE workspace = ? AND name = ? ORDER BY id DESC LIMIT 20
	`, s.workspace, s.name)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var history []core.Turn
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
		var turn core.Turn
		if err := json.Unmarshal([]byte(data), &turn.Messages); err != nil {
			return nil, 0, fmt.Errorf("读取会话轮次 %d: %w", id, err)
		}
		history = append(history, turn)
	}
	slices.Reverse(history)
	return history, latest, rows.Err()
}

// Append 仅在会话版本未变化时追加一轮，避免两个终端覆盖或交错写入。
func (s *Store) Append(ctx context.Context, version int64, turn core.Turn) error {
	data, err := json.Marshal(turn.Messages)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO cli_turns(workspace, name, messages)
		SELECT ?, ?, ?
		WHERE COALESCE((SELECT MAX(id) FROM cli_turns WHERE workspace = ? AND name = ?), 0) = ?
	`, s.workspace, s.name, string(data), s.workspace, s.name, version)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err == nil && rows == 0 {
		return errors.New("会话已被另一个进程更新，本轮未保存")
	}
	return err
}
