package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.env")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestValidateRAGEnablement(t *testing.T) {
	t.Setenv("AGENT_RAG_ENABLED", "")
	t.Setenv("EMBEDDING_BASE_URL", "")
	t.Setenv("EMBEDDING_MODEL", "")
	cfg, err := Load(writeConfig(t, "rag: {enabled: false}"))
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.ValidateRAG(); err == nil || !strings.Contains(err.Error(), "rag.enabled") {
		t.Fatalf("未启用 RAG 的错误 = %v", err)
	}

	cfg, err = Load(writeConfig(t, "rag: {enabled: true}"))
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.ValidateRAG(); err == nil || !strings.Contains(err.Error(), "embedding") {
		t.Fatalf("RAG 配置错误 = %v", err)
	}
}

func TestDefaultsAndEnvironmentOverrides(t *testing.T) {
	t.Setenv("AGENT_RAG_ENABLED", "true")
	t.Setenv("AGENT_TOOL_TIMEOUT", "2s")
	t.Setenv("EMBEDDING_BASE_URL", "http://embedding.test/v1")
	t.Setenv("EMBEDDING_MODEL", "test-model")
	t.Setenv("QDRANT_URL", "127.0.0.1:6334")
	cfg, err := Load(writeConfig(t, "rag: {enabled: false}"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Tool.TimeoutSeconds != 2 || cfg.Embedding.BaseURL != "http://embedding.test/v1" {
		t.Fatal("环境变量覆盖未生效")
	}
	if cfg.Qdrant.Dim != 768 || cfg.RAG.TopK != 8 {
		t.Fatal("默认值未生效")
	}
	if err := cfg.ValidateRAG(); err != nil {
		t.Fatal(err)
	}
}
