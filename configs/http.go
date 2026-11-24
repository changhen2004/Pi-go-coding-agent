package config

import (
	"fmt"
	"net/url"
	"os"
)

// HTTPConfig 是本机 HTTP 入口的设置。
type HTTPConfig struct {
	ListenAddr             string `yaml:"listen_addr"`
	DBPath                 string `yaml:"db_path"`
	SystemPrompt           string `yaml:"system_prompt"`
	MaxRounds              int    `yaml:"max_rounds"`
	RunBudgetSeconds       int    `yaml:"run_budget_seconds"`
	ApprovalTTLSeconds     int    `yaml:"approval_ttl_seconds"`
	SubscriberBuffer       int    `yaml:"subscriber_buffer"`
	ShutdownTimeoutSeconds int    `yaml:"shutdown_timeout_seconds"`
}

type ModelsConfig struct {
	Default     string                 `yaml:"default"`
	Connections map[string]ModelConfig `yaml:"connections"`
}

type ModelConfig struct {
	BaseURL         string `yaml:"base_url"`
	APIKey          string `yaml:"api_key"`
	APIKeyEnv       string `yaml:"api_key_env"`
	Model           string `yaml:"model"`
	ContextWindow   int    `yaml:"context_window"`
	MaxOutputTokens int    `yaml:"max_output_tokens"`
}

// HTTPModels 保留具名模型配置，未配置时与 CLI 使用相同的环境变量。
func (c *Config) HTTPModels() (map[string]ModelConfig, string, error) {
	connections := c.Models.Connections
	name := c.Models.Default
	if len(connections) == 0 {
		model := c.LLM
		if model.BaseURL == "" {
			model.BaseURL = os.Getenv("PI_AGENT_BASE_URL")
		}
		if model.Model == "" {
			model.Model = os.Getenv("PI_AGENT_MODEL")
		}
		if model.APIKey == "" && model.APIKeyEnv == "" {
			model.APIKey = os.Getenv("PI_AGENT_API_KEY")
		}
		name = "default"
		connections = map[string]ModelConfig{name: model}
	}
	if override := os.Getenv("AGENT_DEFAULT_MODEL"); override != "" {
		name = override
	}
	out := make(map[string]ModelConfig, len(connections))
	for key, model := range connections {
		if len(connections) == 1 && name == "" {
			name = key
		}
		endpoint, err := url.Parse(model.BaseURL)
		if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") ||
			endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" ||
			endpoint.ForceQuery || endpoint.Fragment != "" || model.Model == "" {
			return nil, "", fmt.Errorf("模型连接 %q 需要有效的 HTTP(S) base_url 和 model，可使用 PI_AGENT_BASE_URL 和 PI_AGENT_MODEL", key)
		}
		if model.APIKeyEnv != "" {
			model.APIKey = os.Getenv(model.APIKeyEnv)
			if model.APIKey == "" {
				return nil, "", fmt.Errorf("模型连接 %q 的环境变量 %s 未设置", key, model.APIKeyEnv)
			}
		}
		if model.ContextWindow <= 0 {
			model.ContextWindow = 32768
		}
		if model.MaxOutputTokens <= 0 {
			model.MaxOutputTokens = 2048
		}
		if model.MaxOutputTokens >= model.ContextWindow {
			return nil, "", fmt.Errorf("模型连接 %q 的输出预算必须小于上下文窗口", key)
		}
		out[key] = model
	}
	if _, ok := out[name]; !ok {
		return nil, "", fmt.Errorf("默认模型连接 %q 不存在", name)
	}
	return out, name, nil
}
