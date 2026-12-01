package session

import (
	"time"

	"Pigo-agent/internal/agentcore"
)

// Role 是持久化消息的角色。外部 JSON 与旧数据库继续使用 user/assistant/tool。
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Conversation 是本地 HTTP 会话。
type Conversation struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
}

// RunStatus 是一次运行的状态。
type RunStatus string

const (
	RunRunning         RunStatus = "running"
	RunWaitingApproval RunStatus = "waiting_approval"
	RunCompleted       RunStatus = "completed"
	RunFailed          RunStatus = "failed"
	RunCanceled        RunStatus = "canceled"
	RunTimeout         RunStatus = "timeout"
	RunInterrupted     RunStatus = "interrupted"
	RunUnknown         RunStatus = "unknown"
)

// Terminal 判断是否终态。
func (s RunStatus) Terminal() bool {
	switch s {
	case RunRunning, RunWaitingApproval:
		return false
	default:
		return true
	}
}

// ActiveRunStatuses 返回会占用会话的状态。
func ActiveRunStatuses() []RunStatus {
	return []RunStatus{RunRunning, RunWaitingApproval}
}

// Run 对应一次用户输入引发的完整执行轮次。
type Run struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversation_id"`
	Model          string    `json:"model"`
	Status         RunStatus `json:"status"`
	BudgetMS       int64     `json:"budget_ms"`
	Reason         string    `json:"reason,omitempty"`
	ProcessID      string    `json:"process_id"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// MessageStatus 区分完整消息与未完成草稿。
type MessageStatus string

const (
	MessageComplete MessageStatus = "complete"
	MessageDraft    MessageStatus = "draft"
)

// FunctionCall 是公共 JSON 与旧数据库中的工具调用参数。
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolCall 是公共 JSON 与旧数据库中的工具调用形态；领域转换见 Core。
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// fromCoreToolCalls 把领域工具调用转换为边界形态。
func fromCoreToolCalls(calls []agentcore.ToolCall) []ToolCall {
	out := make([]ToolCall, 0, len(calls))
	for _, call := range calls {
		out = append(out, ToolCall{
			ID: call.ID, Type: "function",
			Function: FunctionCall{Name: call.Name, Arguments: call.Arguments},
		})
	}
	return out
}

// Message 是持久化的会话消息。
//
// IsError 与 ToolStatus 供内部把 HTTP 历史还原为领域消息，不进入公共 JSON。
type Message struct {
	ID             int64         `json:"id"`
	ConversationID string        `json:"conversation_id"`
	RunID          string        `json:"run_id"`
	Seq            int           `json:"seq"`
	Role           Role          `json:"role"`
	Content        string        `json:"content"`
	ToolCalls      []ToolCall    `json:"tool_calls,omitempty"`
	ToolCallID     string        `json:"tool_call_id,omitempty"`
	Name           string        `json:"name,omitempty"`
	Status         MessageStatus `json:"status"`
	IsError        bool          `json:"-"`
	ToolStatus     string        `json:"-"`
	CreatedAt      time.Time     `json:"created_at"`
}

// Core 转换为模型消息。
func (m Message) Core() agentcore.Message {
	switch m.Role {
	case RoleUser:
		return agentcore.UserMessage{Text: m.Content}
	case RoleAssistant:
		var content []agentcore.Block
		if m.Content != "" {
			content = append(content, agentcore.Text{Text: m.Content})
		}
		for _, call := range m.ToolCalls {
			content = append(content, agentcore.ToolCall{
				ID: call.ID, Name: call.Function.Name, Arguments: call.Function.Arguments,
			})
		}
		stop := agentcore.StopEnd
		if len(m.ToolCalls) > 0 {
			stop = agentcore.StopToolCalls
		}
		return agentcore.AssistantMessage{Content: content, StopReason: stop}
	case RoleTool:
		return agentcore.ToolResultMessage{
			CallID: m.ToolCallID, Name: m.Name, Text: m.Content,
			IsError: m.IsError, Status: agentcore.ToolStatus(m.ToolStatus),
		}
	default:
		return agentcore.UserMessage{Text: m.Content}
	}
}

// ToolExecutionStatus 是工具执行状态。
type ToolExecutionStatus string

const (
	ToolRunning         ToolExecutionStatus = "running"
	ToolPendingApproval ToolExecutionStatus = "pending_approval"
	ToolSucceeded       ToolExecutionStatus = "succeeded"
	ToolFailed          ToolExecutionStatus = "failed"
	ToolRejected        ToolExecutionStatus = "rejected"
	ToolCanceled        ToolExecutionStatus = "canceled"
	ToolUnknown         ToolExecutionStatus = "unknown"
)

// ToolExecution 记录一次工具执行及其固定参数。
type ToolExecution struct {
	ID               string              `json:"id"`
	RunID            string              `json:"run_id"`
	ToolCallID       string              `json:"tool_call_id"`
	ToolName         string              `json:"tool_name"`
	Arguments        string              `json:"arguments"`
	RequiresApproval bool                `json:"requires_approval"`
	Status           ToolExecutionStatus `json:"status"`
	Result           string              `json:"result,omitempty"`
	CreatedAt        time.Time           `json:"created_at"`
	UpdatedAt        time.Time           `json:"updated_at"`
}

// ApprovalStatus 是审批状态。
type ApprovalStatus string

const (
	ApprovalPending  ApprovalStatus = "pending"
	ApprovalApproved ApprovalStatus = "approved"
	ApprovalRejected ApprovalStatus = "rejected"
	ApprovalExpired  ApprovalStatus = "expired"
	ApprovalInvalid  ApprovalStatus = "invalid"
)

// Approval 绑定一次具体的工具执行。
type Approval struct {
	ID              string         `json:"id"`
	ToolExecutionID string         `json:"tool_execution_id"`
	RunID           string         `json:"run_id"`
	Status          ApprovalStatus `json:"status"`
	ExpiresAt       time.Time      `json:"expires_at"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

// InterruptReport 是重启时处理遗留运行的结果统计。
type InterruptReport struct {
	Runs           int64
	Approvals      int64
	ToolExecutions int64
}
