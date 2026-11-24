package tools

import (
	"context"
	"encoding/json"
	"testing"
)

func TestRegistryRegisterAndLookup(t *testing.T) {
	registry := NewRegistry()
	tool := Tool{
		Name:        "echo",
		Description: "回显参数",
		Run: func(_ context.Context, args json.RawMessage) (string, error) {
			return string(args), nil
		},
	}
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := registry.Register(tool); err == nil {
		t.Fatal("重复注册应当失败")
	}

	if got, ok := registry.Get("echo"); !ok || got.Description != tool.Description {
		t.Fatalf("未找到注册的工具: %+v", got)
	}
	if _, ok := registry.Get("missing"); ok {
		t.Fatal("不应找到未注册的工具")
	}
}
