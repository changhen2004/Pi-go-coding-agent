package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchText(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{"code.go": "package main\n// needle\n", ".env": "needle", "binary": "needle\x00", "many": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	run := searchTool(root).Run
	got, err := run(context.Background(), json.RawMessage(`{"path":".","query":"needle"}`))
	if err != nil || !strings.Contains(got, `"path":"code.go","line":2`) || strings.Contains(got, `"path":".env"`) || !strings.Contains(got, `"skipped":1`) {
		t.Fatalf("result=%s err=%v", got, err)
	}
	got, err = run(context.Background(), json.RawMessage(`{"path":".","query":"absent"}`))
	if err != nil || !strings.Contains(got, `"matches":[]`) {
		t.Fatalf("result=%s err=%v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "many"), []byte(strings.Repeat("needle\n", 50)), 0600); err != nil {
		t.Fatal(err)
	}
	got, err = run(context.Background(), json.RawMessage(`{"path":".","query":"needle"}`))
	if err != nil || !strings.Contains(got, `"truncated":true`) {
		t.Fatalf("result=%s err=%v", got, err)
	}
	for _, args := range []string{`{"path":"..","query":"x"}`, `{"path":".","query":""}`, `{"path":".","query":"x"} {}`} {
		if _, err := run(context.Background(), json.RawMessage(args)); err == nil {
			t.Fatalf("应拒绝 %s", args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := run(ctx, json.RawMessage(`{"path":".","query":"needle"}`)); err == nil {
		t.Fatal("取消未生效")
	}
}

func TestSearchDirectoryBudget(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i <= maxSearchEntries; i++ {
		name := filepath.Join(dir, fmt.Sprintf("file-%04d", i))
		if err := os.WriteFile(name, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	visited := 0
	truncated, skipped, err := walkSearchFiles(context.Background(), root, ".", func(string, []byte) bool {
		visited++
		return true
	})
	if err != nil || !truncated || skipped != 0 || visited != maxSearchEntries {
		t.Fatalf("visited=%d truncated=%v skipped=%d err=%v", visited, truncated, skipped, err)
	}
}
