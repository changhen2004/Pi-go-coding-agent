package runtime

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"

	"Pigo-agent/internal/agentcore"
)

var namePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ToolSet 是启动时冻结的工具索引：声明按名称排序，运行时只读。
type ToolSet struct {
	byName map[string]agentcore.Tool
	defs   []agentcore.ToolDefinition
	names  []string
}

// NewToolSet 校验名称、重复、schema 与执行入口，并建立稳定声明切片与只读索引。
func NewToolSet(tools []agentcore.Tool) (*ToolSet, error) {
	byName := make(map[string]agentcore.Tool, len(tools))
	for _, tool := range tools {
		name := tool.Definition.Name
		if !namePattern.MatchString(name) {
			return nil, fmt.Errorf("工具名称 %q 不合法", name)
		}
		if tool.Definition.Description == "" {
			return nil, fmt.Errorf("工具 %q 缺少描述", name)
		}
		if tool.Prepare == nil {
			return nil, fmt.Errorf("工具 %q 缺少参数准备入口", name)
		}
		if _, exists := byName[name]; exists {
			return nil, fmt.Errorf("工具 %q 已注册", name)
		}
		if len(tool.Definition.Parameters) == 0 {
			tool.Definition.Parameters = json.RawMessage(`{"type":"object","properties":{}}`)
		} else if !json.Valid(tool.Definition.Parameters) {
			return nil, fmt.Errorf("工具 %q 的参数 Schema 不是有效 JSON", name)
		}
		byName[name] = tool
	}

	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)

	defs := make([]agentcore.ToolDefinition, 0, len(names))
	for _, name := range names {
		defs = append(defs, byName[name].Definition)
	}
	return &ToolSet{byName: byName, defs: defs, names: names}, nil
}

// EmptyToolSet 返回不含工具的可复用索引。
func EmptyToolSet() *ToolSet {
	return &ToolSet{byName: map[string]agentcore.Tool{}}
}

// Get 按名称查询冻结的工具。
func (s *ToolSet) Get(name string) (agentcore.Tool, bool) {
	if s == nil {
		return agentcore.Tool{}, false
	}
	tool, ok := s.byName[name]
	return tool, ok
}

// Definitions 返回按名称排序的工具声明副本。
func (s *ToolSet) Definitions() []agentcore.ToolDefinition {
	if s == nil {
		return nil
	}
	out := make([]agentcore.ToolDefinition, len(s.defs))
	copy(out, s.defs)
	return out
}

// Names 返回按名称排序的工具名副本。
func (s *ToolSet) Names() []string {
	if s == nil {
		return nil
	}
	out := make([]string, len(s.names))
	copy(out, s.names)
	return out
}

// Len 返回工具数量。
func (s *ToolSet) Len() int {
	if s == nil {
		return 0
	}
	return len(s.names)
}
