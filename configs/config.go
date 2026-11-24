// Package config 加载本地 HTTP、知识检索与运维工具的 YAML 配置。
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config 是配置文件根结构。
type Config struct {
	Embedding    EmbeddingConfig   `yaml:"embedding"`
	Qdrant       QdrantConfig      `yaml:"qdrant"`
	VectorStore  VectorStoreConfig `yaml:"vector_store"`
	RAG          RAGConfig         `yaml:"rag"`
	Tool         ToolConfig        `yaml:"tool"`
	Prometheus   PrometheusConfig  `yaml:"prometheus"`
	RabbitMQ     RabbitMQConfig    `yaml:"rabbitmq"`
	LLM          ModelConfig       `yaml:"llm"`
	Models       ModelsConfig      `yaml:"models"`
	AgentService HTTPConfig        `yaml:"agent_service"`
}

// PrometheusConfig 配置只读指标与告警查询。
type PrometheusConfig struct {
	Enabled bool   `yaml:"enabled"`
	URL     string `yaml:"url"`
}

// RabbitMQConfig 配置只读队列状态查询。
type RabbitMQConfig struct {
	Enabled       bool   `yaml:"enabled"`
	ManagementURL string `yaml:"management_url"`
	Username      string `yaml:"username"`
	Password      string `yaml:"password"`
}

// EmbeddingConfig 是向量模型配置。
type EmbeddingConfig struct {
	Provider string `yaml:"provider"`
	BaseURL  string `yaml:"base_url"`
	APIKey   string `yaml:"api_key"`
	Model    string `yaml:"model"`
}

// QdrantConfig 是向量库配置。
type QdrantConfig struct {
	URL        string `yaml:"url"`
	Collection string `yaml:"collection"`
	Dim        uint64 `yaml:"dim"`
}

// VectorStoreConfig 是向量存储类型；首版仅支持 qdrant。
type VectorStoreConfig struct {
	Provider string `yaml:"provider"`
}

// RAGConfig 是 Runbook 混合检索配置。
type RAGConfig struct {
	Enabled    bool           `yaml:"enabled"`
	TopK       int            `yaml:"top_k"`
	CandidateK int            `yaml:"candidate_k"`
	DocsDir    string         `yaml:"docs_dir"`
	Reranker   RerankerConfig `yaml:"reranker"`
}

// RerankerConfig 是可选候选重排配置。
type RerankerConfig struct {
	Enabled  bool   `yaml:"enabled"`
	Provider string `yaml:"provider"`
	BaseURL  string `yaml:"base_url"`
	APIKey   string `yaml:"api_key"`
	Model    string `yaml:"model"`
}

// 重排服务类型。
const (
	RerankerProviderTEI  = "tei"
	RerankerProviderQwen = "qwen"
)

// ToolConfig 是业务工具执行限制。
type ToolConfig struct {
	TimeoutSeconds int `yaml:"timeout_seconds"`
	MaxResultBytes int `yaml:"max_result_bytes"`
}

// Load 读取并校验配置。path 为空时依次尝试 AGENT_CONFIG、configs/config.env。
func Load(path string) (*Config, error) {
	if path == "" {
		path = os.Getenv("AGENT_CONFIG")
	}
	if path == "" {
		path = "configs/config.env"
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件 %s: %w", path, err)
	}

	var cfg Config
	if err := yaml.Unmarshal([]byte(os.ExpandEnv(string(raw))), &cfg); err != nil {
		return nil, fmt.Errorf("解析配置文件 %s: %w", path, err)
	}

	cfg.applyEnv()
	cfg.applyDefaults()
	return &cfg, nil
}

// ValidateRAG 只校验知识检索相关配置，供导入与评测命令复用。
func (c *Config) ValidateRAG() error {
	if !c.RAG.Enabled {
		return errors.New("rag.enabled=true 后才能使用知识检索或导入命令")
	}
	if strings.TrimSpace(c.Embedding.BaseURL) == "" || strings.TrimSpace(c.Embedding.Model) == "" {
		return errors.New("rag.enabled=true 时必须配置 embedding.base_url 和 embedding.model")
	}
	if strings.TrimSpace(c.Qdrant.URL) == "" || c.Qdrant.Dim == 0 {
		return errors.New("rag.enabled=true 时必须配置 qdrant.url 和 qdrant.dim")
	}
	if c.VectorStore.Provider != "qdrant" {
		return errors.New("rag.enabled=true 时 vector_store.provider 必须为 qdrant")
	}
	if c.RAG.Reranker.Enabled {
		switch strings.ToLower(strings.TrimSpace(c.RAG.Reranker.Provider)) {
		case "", RerankerProviderTEI:
			if strings.TrimSpace(c.RAG.Reranker.BaseURL) == "" {
				return errors.New("启用 TEI 重排时必须配置 rag.reranker.base_url")
			}
		case RerankerProviderQwen:
			if strings.TrimSpace(c.RAG.Reranker.BaseURL) == "" ||
				strings.TrimSpace(c.RAG.Reranker.Model) == "" ||
				strings.TrimSpace(c.RAG.Reranker.APIKey) == "" {
				return errors.New("启用 Qwen 重排时必须配置 rag.reranker.base_url、model 和 api_key")
			}
		default:
			return errors.New("rag.reranker.provider 必须为 tei 或 qwen")
		}
	}
	return nil
}

// ToolTimeout 返回单次业务工具调用超时。
func (c *Config) ToolTimeout() time.Duration {
	return time.Duration(c.Tool.TimeoutSeconds) * time.Second
}

func (c *Config) applyEnv() {
	if v := os.Getenv("AGENT_TOOL_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.Tool.TimeoutSeconds = int(d.Seconds())
		}
	}
	if v := os.Getenv("AGENT_RAG_ENABLED"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.RAG.Enabled = b
		}
	}
	setString(&c.Embedding.BaseURL, os.Getenv("EMBEDDING_BASE_URL"))
	setString(&c.Embedding.APIKey, os.Getenv("EMBEDDING_API_KEY"))
	setString(&c.Embedding.Model, os.Getenv("EMBEDDING_MODEL"))
	setString(&c.Qdrant.URL, os.Getenv("QDRANT_URL"))
	setString(&c.RAG.Reranker.BaseURL, os.Getenv("RERANK_BASE_URL"))
	setString(&c.RAG.Reranker.APIKey, os.Getenv("RERANK_API_KEY"))
	setString(&c.RAG.Reranker.Model, os.Getenv("RERANK_MODEL"))
}

func (c *Config) applyDefaults() {
	if c.Tool.TimeoutSeconds <= 0 {
		c.Tool.TimeoutSeconds = 30
	}
	if c.Tool.MaxResultBytes <= 0 {
		c.Tool.MaxResultBytes = 256 << 10
	}
	if c.RAG.TopK <= 0 {
		c.RAG.TopK = 8
	}
	if c.RAG.CandidateK <= 0 {
		c.RAG.CandidateK = 20
	}
	if c.RAG.DocsDir == "" {
		c.RAG.DocsDir = "docs"
	}
	if c.Qdrant.Collection == "" {
		c.Qdrant.Collection = "gooncall_knowledge"
	}
	if c.Qdrant.Dim == 0 {
		c.Qdrant.Dim = 768
	}
	if c.VectorStore.Provider == "" {
		c.VectorStore.Provider = "qdrant"
	}
}

func setString(dst *string, value string) {
	if value != "" {
		*dst = value
	}
}
