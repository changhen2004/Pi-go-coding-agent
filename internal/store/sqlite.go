// Package store 使用 SQLite 实现本地 HTTP 的会话存储。
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// DB 是会话存储。
type DB struct {
	db *sql.DB
}

// Open 打开数据库并执行迁移。
func Open(path string) (*DB, error) {
	if path == "" {
		return nil, errors.New("数据库路径不能为空")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("创建数据库目录: %w", err)
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		if err := file.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("创建 SQLite 文件: %w", err)
	} else {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("HTTP 会话库必须是普通文件")
		}
	}
	dsnPath := filepath.ToSlash(path)
	if dsnPath[0] != '/' {
		dsnPath = "/" + dsnPath
	}
	dsn := url.URL{Scheme: "file", Path: dsnPath, RawQuery: "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite: %w", err)
	}
	// 单进程单写连接：简化 SQLite 并发语义；查询与写入都很短。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("连接 SQLite: %w", err)
	}
	// 不把原本受账号保护的历史通过免登录接口暴露。
	var legacy bool
	if err := db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM pragma_table_info('conversations') WHERE name IN ('owner', 'owner_kind'))
		    OR EXISTS (SELECT 1 FROM sqlite_schema WHERE type = 'table' AND name IN ('users', 'login_sessions'))
	`).Scan(&legacy); err != nil {
		db.Close()
		return nil, fmt.Errorf("检查数据库结构: %w", err)
	}
	if legacy {
		db.Close()
		return nil, errors.New("检测到旧账号数据库，请为本地 HTTP 服务选择独立数据库文件")
	}
	if _, err := db.ExecContext(ctx, `PRAGMA journal_mode=WAL`); err != nil {
		db.Close()
		return nil, fmt.Errorf("启用 WAL: %w", err)
	}
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化数据库: %w", err)
	}
	return &DB{db: db}, nil
}

// Close 关闭数据库。
func (d *DB) Close() error { return d.db.Close() }

var schema = []string{
	`CREATE TABLE IF NOT EXISTS conversations (
		id         TEXT PRIMARY KEY,
		created_at INTEGER NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS runs (
		id              TEXT PRIMARY KEY,
		conversation_id TEXT NOT NULL REFERENCES conversations(id),
		model           TEXT NOT NULL,
		status          TEXT NOT NULL,
		budget_ms       INTEGER NOT NULL DEFAULT 0,
		reason          TEXT NOT NULL DEFAULT '',
		process_id      TEXT NOT NULL,
		created_at      INTEGER NOT NULL,
		updated_at      INTEGER NOT NULL
	)`,
	// 部分唯一索引由数据库保证同一会话最多一个活动运行。
	`CREATE UNIQUE INDEX IF NOT EXISTS ux_runs_active
		ON runs(conversation_id) WHERE status IN ('running', 'waiting_approval')`,
	`CREATE INDEX IF NOT EXISTS ix_runs_conversation ON runs(conversation_id, created_at)`,
	`CREATE TABLE IF NOT EXISTS messages (
		id              INTEGER PRIMARY KEY AUTOINCREMENT,
		conversation_id TEXT NOT NULL REFERENCES conversations(id),
		run_id          TEXT NOT NULL REFERENCES runs(id),
		seq             INTEGER NOT NULL,
		role            TEXT NOT NULL,
		content         TEXT NOT NULL DEFAULT '',
		tool_calls      TEXT NOT NULL DEFAULT '',
		tool_call_id    TEXT NOT NULL DEFAULT '',
		name            TEXT NOT NULL DEFAULT '',
		status          TEXT NOT NULL DEFAULT 'complete',
		created_at      INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS ix_messages_conversation ON messages(conversation_id, seq)`,
	`CREATE TABLE IF NOT EXISTS tool_executions (
		id                TEXT PRIMARY KEY,
		run_id            TEXT NOT NULL REFERENCES runs(id),
		tool_call_id      TEXT NOT NULL,
		tool_name         TEXT NOT NULL,
		arguments         TEXT NOT NULL,
		requires_approval INTEGER NOT NULL DEFAULT 0,
		status            TEXT NOT NULL,
		result            TEXT NOT NULL DEFAULT '',
		created_at        INTEGER NOT NULL,
		updated_at        INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS ix_tool_executions_run ON tool_executions(run_id)`,
	`CREATE TABLE IF NOT EXISTS approvals (
		id                TEXT PRIMARY KEY,
		tool_execution_id TEXT NOT NULL UNIQUE REFERENCES tool_executions(id),
		run_id            TEXT NOT NULL REFERENCES runs(id),
		status            TEXT NOT NULL,
		expires_at        INTEGER NOT NULL,
		created_at        INTEGER NOT NULL,
		updated_at        INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS ix_approvals_run ON approvals(run_id, status)`,
}

func migrate(ctx context.Context, db *sql.DB) error {
	for _, stmt := range schema {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
