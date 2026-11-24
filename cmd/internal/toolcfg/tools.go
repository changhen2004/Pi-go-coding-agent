// Package toolcfg 组装 CLI 和本地 HTTP 共享的工具。
package toolcfg

import (
	"fmt"
	"net/url"

	"Pigo-agent/cmd/internal/knowledgecfg"
	"Pigo-agent/configs"
	"Pigo-agent/internal/knowledge/rag"
	"Pigo-agent/internal/tools"
	"Pigo-agent/internal/tools/ops"
)

// Ops 返回配置中启用的只读运维工具。
func Ops(cfg *config.Config) ([]tools.Tool, error) {
	var available []tools.Tool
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

// Knowledge 返回只读知识工具和用于释放资源的 Builder。
func Knowledge(cfg *config.Config) (tools.Tool, *rag.Builder, error) {
	if err := cfg.ValidateRAG(); err != nil {
		return tools.Tool{}, nil, err
	}
	builder, err := rag.New(knowledgecfg.From(cfg))
	if err != nil {
		return tools.Tool{}, nil, err
	}
	return ops.NewKnowledgeTool(ops.KnowledgeOptions{
		Provider:       builder.Get,
		TopK:           cfg.RAG.TopK,
		MaxResultBytes: min(cfg.Tool.MaxResultBytes, 8<<10),
		Timeout:        cfg.ToolTimeout(),
	}), builder, nil
}

func validateOpsEndpoint(field, value string) error {
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return fmt.Errorf("%s 必须是有效的 HTTP(S) 服务地址", field)
	}
	return nil
}
