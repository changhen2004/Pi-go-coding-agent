// Package rag 装配 Runbook 知识库的加载、索引与混合检索。
//
// 检索使用已有索引。只有显式导入才创建集合或写入向量。
package rag

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"Pigo-agent/internal/knowledge/embedding"
	"Pigo-agent/internal/knowledge/loader"
	kmodel "Pigo-agent/internal/knowledge/model"
	"Pigo-agent/internal/knowledge/reranker"
	"Pigo-agent/internal/knowledge/retriever"
	"Pigo-agent/internal/knowledge/splitter"
	"Pigo-agent/internal/knowledge/vectorstore"
)

// EmbeddingConfig 是向量模型配置。
type EmbeddingConfig struct {
	BaseURL string
	APIKey  string
	Model   string
}

// RerankerConfig 是候选重排配置。
type RerankerConfig struct {
	Enabled  bool
	Provider string
	BaseURL  string
	APIKey   string
	Model    string
}

// Config 是知识库装配配置。
type Config struct {
	DocsDir      string
	QdrantURL    string
	Collection   string
	Dim          uint64
	TopK         int
	CandidateK   int
	Embedding    EmbeddingConfig
	Reranker     RerankerConfig
	BuildTimeout time.Duration
}

// Builder 延迟构建检索器并缓存成功结果。
type Builder struct {
	cfg Config

	mu        sync.Mutex
	retriever *retriever.Hybrid
	store     *vectorstore.Qdrant
	chunks    int
}

// New 校验配置形状并创建 Builder；不连接外部服务。
func New(cfg Config) (*Builder, error) {
	if strings.TrimSpace(cfg.DocsDir) == "" {
		cfg.DocsDir = "docs"
	}
	if cfg.Collection == "" {
		cfg.Collection = "gooncall_knowledge"
	}
	if cfg.Dim == 0 {
		cfg.Dim = 768
	}
	if cfg.TopK <= 0 {
		cfg.TopK = 8
	}
	if cfg.CandidateK <= 0 {
		cfg.CandidateK = 20
	}
	if cfg.BuildTimeout <= 0 {
		cfg.BuildTimeout = 2 * time.Minute
	}
	if cfg.Embedding.BaseURL == "" || cfg.Embedding.Model == "" {
		return nil, errors.New("知识库需要 embedding.base_url 和 embedding.model")
	}
	if _, _, err := qdrantAddress(cfg.QdrantURL); err != nil {
		return nil, err
	}
	return &Builder{cfg: cfg}, nil
}

// Get 返回检索器；首次调用或上次构建失败后重试构建。
func (b *Builder) Get(ctx context.Context) (retriever.Retriever, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if err := b.prepare(ctx); err != nil {
		return nil, err
	}
	return b.retriever, nil
}

// Import 构建并索引知识库，返回索引的 Runbook 片段数。
func (b *Builder) Import(ctx context.Context) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, b.cfg.BuildTimeout)
	defer cancel()
	if err := b.prepare(ctx); err != nil {
		return 0, err
	}
	if err := b.store.EnsureCollection(ctx); err != nil {
		return 0, fmt.Errorf("准备 Qdrant 集合: %w", err)
	}
	if err := b.retriever.Index(ctx); err != nil {
		return 0, fmt.Errorf("索引知识库: %w", err)
	}
	return b.chunks, nil
}

// Close 释放已建立的向量库连接。
func (b *Builder) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return nil
	}
	err := b.store.Close()
	b.retriever, b.store = nil, nil
	return err
}

func (b *Builder) prepare(ctx context.Context) error {
	if b.retriever != nil {
		return nil
	}

	load := loader.New(b.cfg.DocsDir, splitter.New(1000))
	all, err := load.Load(ctx)
	if err != nil {
		return fmt.Errorf("加载知识文档: %w", err)
	}
	runbooks := make([]*kmodel.Chunk, 0, len(all))
	for _, chunk := range all {
		if chunk.DocType == "runbook" {
			runbooks = append(runbooks, chunk)
		}
	}
	if len(runbooks) == 0 {
		return fmt.Errorf("%s 下没有 Runbook 文档", b.cfg.DocsDir)
	}

	var candidate retriever.Reranker
	if b.cfg.Reranker.Enabled {
		candidate, err = newReranker(b.cfg.Reranker)
		if err != nil {
			return err
		}
	}
	host, port, err := qdrantAddress(b.cfg.QdrantURL)
	if err != nil {
		return err
	}
	store, err := vectorstore.NewQdrant(host, port, b.cfg.Collection, b.cfg.Dim)
	if err != nil {
		return fmt.Errorf("创建 Qdrant 客户端: %w", err)
	}
	embedder := embedding.NewOpenAIEmbedder(
		b.cfg.Embedding.BaseURL, b.cfg.Embedding.APIKey, b.cfg.Embedding.Model)
	hybrid := retriever.NewHybrid(runbooks, embedder, store, b.cfg.CandidateK)
	if candidate != nil {
		hybrid.WithReranker(candidate, b.cfg.CandidateK)
	}
	b.retriever, b.store, b.chunks = hybrid, store, len(runbooks)
	return nil
}

func newReranker(cfg RerankerConfig) (retriever.Reranker, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Provider)) {
	case "", "tei":
		return reranker.NewTEI(cfg.BaseURL, cfg.APIKey), nil
	case "qwen":
		return reranker.NewQwen(cfg.BaseURL, cfg.APIKey, cfg.Model), nil
	default:
		return nil, errors.New("rag.reranker.provider 必须为 tei 或 qwen")
	}
}

// qdrantAddress 解析 gRPC 地址，省略端口时使用 6334。
func qdrantAddress(rawURL string) (string, int, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", 0, errors.New("知识库需要 qdrant.url")
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "http://" + rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "http" || u.Hostname() == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", 0, errors.New("qdrant.url 必须是 host[:port] 或 http://host[:port]")
	}
	port := 6334
	if u.Port() != "" {
		port, err = strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return "", 0, errors.New("qdrant.url 端口必须在 1-65535 之间")
		}
	}
	return u.Hostname(), port, nil
}
