package workspace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOnlyTools(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}

	files := map[string]string{
		filepath.Join(dir, "code.go"):        strings.Repeat("源码\r\n", maxPageLines+1),
		filepath.Join(dir, ".env"):           "secret",
		filepath.Join(dir, "config.env"):     "secret",
		filepath.Join(dir, "binary"):         "a\x00b",
		filepath.Join(dir, "large.txt"):      strings.Repeat("a", maxFileBytes+1),
		filepath.Join(parent, "outside.txt"): "outside",
	}
	for path, data := range files {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	list, read := ReadOnlyTools(root)[0].Run, ReadOnlyTools(root)[1].Run
	ctx := context.Background()

	got, err := list(ctx, json.RawMessage(`{"path":"."}`))
	if err != nil || got != `{"entries":["binary","code.go","large.txt"],"truncated":false}` {
		t.Fatalf("目录结果=%q, err=%v", got, err)
	}
	got, err = read(ctx, json.RawMessage(`{"path":"code.go"}`))
	if err != nil || !strings.Contains(got, "1: 源码\n") || !strings.HasSuffix(got, "下一页 start_line=81") {
		t.Fatalf("第一页结果=%q, err=%v", got, err)
	}
	got, err = read(ctx, json.RawMessage(`{"path":"code.go","start_line":81}`))
	if err != nil || !strings.HasSuffix(got, "81: 源码\n") {
		t.Fatalf("第二页结果=%q, err=%v", got, err)
	}

	for _, invalid := range []string{
		`{"path":"../outside.txt"}`, `{"path":"/outside.txt"}`, `{"path":".env"}`, `{"path":"config.env"}`,
		`{"path":"binary"}`, `{"path":"large.txt"}`, `{"path":"."}`,
		`{"path":"code.go","start_line":0}`, `{"path":"code.go","offset":1}`,
	} {
		if _, err := read(ctx, json.RawMessage(invalid)); err == nil {
			t.Errorf("应拒绝读取 %s", invalid)
		}
	}

	t.Run("拒绝符号链接", func(t *testing.T) {
		if err := os.Symlink("../outside.txt", filepath.Join(dir, "outside-link")); err != nil {
			t.Skipf("无法创建符号链接: %v", err)
		}
		if err := os.Symlink("code.go", filepath.Join(dir, "inside-link")); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"outside-link", "inside-link"} {
			args, err := json.Marshal(map[string]string{"path": path})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := read(ctx, args); err == nil {
				t.Errorf("应拒绝读取符号链接 %s", path)
			}
		}
	})
}
