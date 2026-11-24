package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestEditAndCreate(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	create, edit := EditTools(root)[0], EditTools(root)[1]
	if !create.RequiresApproval || !edit.RequiresApproval {
		t.Fatal("写工具必须审批")
	}
	call := func(index int, args map[string]any) error {
		b, _ := json.Marshal(args)
		_, err := EditTools(root)[index].Run(context.Background(), b)
		return err
	}
	if err := call(0, map[string]any{"path": "main.go", "content": "package old\n"}); err != nil {
		t.Fatal(err)
	}
	if err := call(0, map[string]any{"path": "main.go", "content": "overwrite"}); err == nil {
		t.Fatal("覆盖未被拒绝")
	}
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("package old\n")))
	if runtime.GOOS == "linux" {
		if err := root.Chmod("main.go", 0664); err != nil {
			t.Fatal(err)
		}
	}
	for _, arg := range []map[string]any{
		{"path": "main.go", "expected_sha256": "stale", "old_text": "old", "new_text": "new"},
		{"path": "main.go", "expected_sha256": hash, "old_text": "absent", "new_text": "new"},
		{"path": "main.go", "expected_sha256": hash, "old_text": "old", "new_text": "old"},
		{"path": "../outside", "expected_sha256": hash, "old_text": "old", "new_text": "new"},
	} {
		if err := call(1, arg); err == nil {
			t.Fatalf("应拒绝 %v", arg)
		}
	}
	if err := call(1, map[string]any{"path": "main.go", "expected_sha256": hash, "old_text": "old", "new_text": "main"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "main.go"))
	if err != nil || string(got) != "package main\n" {
		t.Fatalf("%q %v", got, err)
	}
	if runtime.GOOS == "linux" {
		info, err := root.Stat("main.go")
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0664 {
			t.Fatalf("权限被修改: %o", info.Mode().Perm())
		}
	}
	for _, p := range []string{"../escape", ".env", "config.env", "missing/file", "/absolute"} {
		if err := call(0, map[string]any{"path": p, "content": "x"}); err == nil {
			t.Fatalf("应拒绝 %s", p)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "repeat"), []byte("aaa"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := call(1, map[string]any{"path": "repeat", "expected_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte("aaa"))), "old_text": "aa", "new_text": "b"}); err == nil {
		t.Fatal("多匹配未拒绝")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := create.Run(ctx, json.RawMessage(`{"path":"cancel","content":"x"}`)); err == nil {
		t.Fatal("取消未生效")
	}
	if _, err := root.Stat("cancel"); !os.IsNotExist(err) {
		t.Fatal("取消仍创建文件")
	}
}
