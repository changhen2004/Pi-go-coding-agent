// Package app 负责入口共享装配：配置到实例的转换、工具清单与资源关闭。
//
// 依赖方向：app → configs、provider、工具实现与 runtime；它不导入 HTTP 或存储。
package app

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"time"

	"Pigo-agent/configs"
	"Pigo-agent/internal/agentcore"
	"Pigo-agent/internal/knowledge/rag"
	"Pigo-agent/internal/provider/openai"
	"Pigo-agent/internal/runtime"
	"Pigo-agent/internal/tools/ops"
	"Pigo-agent/internal/tools/workspace"
)

// NewStream 创建一个可复用的模型连接。
func NewStream(model config.ModelConfig) agentcore.StreamFunc {
	return openai.NewStream(model.BaseURL, model.APIKey, model.Model)
}

// knowledgeConfig 把应用配置映射为知识库装配配置，供导入、评测与工具复用。
func knowledgeConfig(cfg *config.Config) rag.Config {
	return rag.Config{
		DocsDir:      cfg.RAG.DocsDir,
		QdrantURL:    cfg.Qdrant.URL,
		Collection:   cfg.Qdrant.Collection,
		Dim:          cfg.Qdrant.Dim,
		TopK:         cfg.RAG.TopK,
		CandidateK:   cfg.RAG.CandidateK,
		BuildTimeout: 2 * time.Minute,
		Embedding: rag.EmbeddingConfig{
			BaseURL: cfg.Embedding.BaseURL,
			APIKey:  cfg.Embedding.APIKey,
			Model:   cfg.Embedding.Model,
		},
		Reranker: rag.RerankerConfig{
			Enabled:  cfg.RAG.Reranker.Enabled,
			Provider: cfg.RAG.Reranker.Provider,
			BaseURL:  cfg.RAG.Reranker.BaseURL,
			APIKey:   cfg.RAG.Reranker.APIKey,
			Model:    cfg.RAG.Reranker.Model,
		},
	}
}

// OpsTools 返回配置中启用的只读运维工具。
func OpsTools(cfg *config.Config) ([]agentcore.Tool, error) {
	var available []agentcore.Tool
	if cfg.Prometheus.Enabled {
		if err := validateOpsEndpoint("prometheus.url", cfg.Prometheus.URL); err != nil {
			return nil, err
		}
		available = append(available, ops.NewPrometheusTools(ops.PrometheusOptions{
			URL:            cfg.Prometheus.URL,
			Timeout:        cfg.ToolTimeout(),
			MaxResultBytes: min(cfg.Tool.MaxResultBytes, 8<<10),
		})...)
	}
	if cfg.RabbitMQ.Enabled {
		if err := validateOpsEndpoint("rabbitmq.management_url", cfg.RabbitMQ.ManagementURL); err != nil {
			return nil, err
		}
		available = append(available, ops.NewRabbitMQTool(ops.RabbitMQOptions{
			ManagementURL: cfg.RabbitMQ.ManagementURL,
			Username:      cfg.RabbitMQ.Username,
			Password:      cfg.RabbitMQ.Password,
			Timeout:       cfg.ToolTimeout(),
		}))
	}
	return available, nil
}

// NewKnowledgeBuilder 按应用配置创建已校验的知识库构建器。
func NewKnowledgeBuilder(cfg *config.Config) (*rag.Builder, error) {
	if err := cfg.ValidateRAG(); err != nil {
		return nil, err
	}
	return rag.New(knowledgeConfig(cfg))
}

// KnowledgeTool 返回只读知识工具和用于释放资源的 Builder。
func KnowledgeTool(cfg *config.Config) (agentcore.Tool, io.Closer, error) {
	builder, err := NewKnowledgeBuilder(cfg)
	if err != nil {
		return agentcore.Tool{}, nil, err
	}
	return ops.NewKnowledgeTool(ops.KnowledgeOptions{
		Provider:       builder.Get,
		TopK:           cfg.RAG.TopK,
		MaxResultBytes: min(cfg.Tool.MaxResultBytes, 8<<10),
		Timeout:        cfg.ToolTimeout(),
	}), builder, nil
}

// WorkspaceTools 返回工作区读写工具；写入工具默认不注册。
func WorkspaceTools(root *os.Root, workdir string, allowWrite bool) []agentcore.Tool {
	tools := workspace.ReadOnlyTools(root)
	if allowWrite {
		tools = append(tools, workspace.EditTools(root)...)
		tools = append(tools, workspace.CommandTool(workdir))
	}
	return tools
}

// ReadOnlyTools 装配本机 HTTP 使用的只读业务工具，并返回需要关闭的资源。
func ReadOnlyTools(cfg *config.Config) ([]agentcore.Tool, []io.Closer, error) {
	available, err := OpsTools(cfg)
	if err != nil {
		return nil, nil, err
	}
	var closers []io.Closer
	if cfg.RAG.Enabled {
		tool, builder, err := KnowledgeTool(cfg)
		if err != nil {
			return nil, nil, err
		}
		available = append(available, tool)
		closers = append(closers, builder)
	}
	return available, closers, nil
}

// EnvOptions 是 CLI 进程级装配输入。
type EnvOptions struct {
	Model         config.ModelConfig
	WorkspaceRoot *os.Root
	WorkspacePath string
	AllowWrite    bool
	Ops           *config.Config
	RAG           *config.Config
}

// Env 持有可复用的模型连接、已验证的工具索引和资源关闭函数。
type Env struct {
	Stream        agentcore.StreamFunc
	Tools         *runtime.ToolSet
	WorkspacePath string
	closers       []io.Closer
}

// SetupAgentEnv 按显式配置装配一次进程。中途失败时释放已经打开的资源。
func SetupAgentEnv(opts EnvOptions) (*Env, error) {
	env := &Env{
		Stream:        NewStream(opts.Model),
		WorkspacePath: opts.WorkspacePath,
	}
	if opts.WorkspaceRoot != nil {
		env.closers = append(env.closers, opts.WorkspaceRoot)
	}

	var available []agentcore.Tool
	if opts.WorkspaceRoot != nil {
		available = WorkspaceTools(opts.WorkspaceRoot, opts.WorkspacePath, opts.AllowWrite)
	}
	if opts.Ops != nil {
		monitoring, err := OpsTools(opts.Ops)
		if err != nil {
			_ = env.Close()
			return nil, err
		}
		if len(monitoring) == 0 {
			_ = env.Close()
			return nil, errors.New("运维配置需至少启用 Prometheus 或 RabbitMQ")
		}
		available = append(available, monitoring...)
	}
	if opts.RAG != nil {
		knowledge, builder, err := KnowledgeTool(opts.RAG)
		if err != nil {
			_ = env.Close()
			return nil, err
		}
		env.closers = append(env.closers, builder)
		available = append(available, knowledge)
	}

	tools, err := runtime.NewToolSet(available)
	if err != nil {
		_ = env.Close()
		return nil, err
	}
	env.Tools = tools
	return env, nil
}

// Close 按打开顺序的逆序释放资源。
func (e *Env) Close() error {
	var errs []error
	for i := len(e.closers) - 1; i >= 0; i-- {
		if err := e.closers[i].Close(); err != nil {
			errs = append(errs, err)
		}
	}
	e.closers = nil
	return errors.Join(errs...)
}

func validateOpsEndpoint(field, value string) error {
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return fmt.Errorf("%s 必须是有效的 HTTP(S) 服务地址", field)
	}
	return nil
}
