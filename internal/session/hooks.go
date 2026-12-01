package session

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"Pigo-agent/internal/agentcore"
)

// runHooks 把运行时事件与工具钩子映射到会话持久化、审批和 SSE。
//
// 所有关键保存都使用独立的、有上限的持久化上下文：客户端断连或运行取消
// 不能丢弃已经产生的完整消息与工具结果。
type runHooks struct {
	svc   *Service
	run   Run
	mu    sync.Mutex
	exec  map[string][]string // tool_call_id -> 执行记录 ID（允许重复 ID）
	saved map[string]bool     // 已由 After 写入结果的调用
}

func newRunHooks(svc *Service, run Run) *runHooks {
	return &runHooks{
		svc:   svc,
		run:   run,
		exec:  make(map[string][]string),
		saved: make(map[string]bool),
	}
}

func (h *runHooks) hooks() agentcore.Hooks {
	return agentcore.Hooks{Before: h.Before, After: h.After}
}

// Before 保存工具执行记录；需要审批时等待决定并取得执行权。
func (h *runHooks) Before(ctx context.Context, call agentcore.ToolCall, tool agentcore.Tool) (agentcore.Decision, error) {
	now := time.Now()
	execution := ToolExecution{
		ID:               uuid.NewString(),
		RunID:            h.run.ID,
		ToolCallID:       call.ID,
		ToolName:         tool.Definition.Name,
		Arguments:        call.Arguments,
		RequiresApproval: tool.RequiresApproval,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	if !tool.RequiresApproval {
		execution.Status = ToolRunning
		if err := h.saveExecution(execution); err != nil {
			return agentcore.DecisionDeny, err
		}
		h.remember(call.ID, execution.ID)
		return agentcore.DecisionAllow, nil
	}

	execution.Status = ToolPendingApproval
	approval := Approval{
		ID:              uuid.NewString(),
		ToolExecutionID: execution.ID,
		RunID:           h.run.ID,
		Status:          ApprovalPending,
		ExpiresAt:       now.Add(h.svc.opts.ApprovalTTL),
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	waiter := &approvalWaiter{approval: approval, decision: make(chan ApprovalStatus, 1)}
	h.svc.registerWaiter(waiter)
	defer h.svc.unregisterWaiter(approval.ID)

	persistCtx, cancel := h.svc.persistContext()
	active, err := h.svc.store.BeginApproval(persistCtx, execution, approval)
	cancel()
	if err != nil {
		return agentcore.DecisionDeny, err
	}
	if !active {
		return agentcore.DecisionDeny, agentcore.ErrRunSuperseded
	}

	h.remember(call.ID, execution.ID)
	h.svc.emit(h.run.ID, Event{
		Type:       "approval_required",
		ToolCallID: call.ID,
		ToolName:   tool.Definition.Name,
		Arguments:  call.Arguments,
		ApprovalID: approval.ID,
		Status:     string(ApprovalPending),
	})

	decision, err := h.svc.awaitApproval(ctx, waiter)
	if err != nil {
		h.abandonExecution(execution.ID, err)
		return agentcore.DecisionDeny, err
	}

	switch decision {
	case ApprovalRejected:
		if err := h.resumeRun(); err != nil {
			return agentcore.DecisionDeny, err
		}
		// 执行记录与拒绝结果由运行时 After 原子保存。
		return agentcore.DecisionDeny, nil

	case ApprovalApproved:
		persistCtx, cancel := h.svc.persistContext()
		claimed, claimErr := h.svc.store.ClaimApproval(persistCtx, approval.ID, time.Now())
		cancel()
		if claimErr != nil {
			return agentcore.DecisionDeny, claimErr
		}
		if !claimed {
			h.updateExecution(execution.ID, ToolCanceled, "审批失效或运行已结束")
			return agentcore.DecisionDeny, agentcore.ErrApprovalExpired
		}
		// 审批绑定校验：执行权对应的必须是保存时的固定工具与参数。
		if call.ID != execution.ToolCallID || tool.Definition.Name != execution.ToolName ||
			call.Arguments != execution.Arguments {
			h.updateExecution(execution.ID, ToolCanceled, "审批绑定不一致")
			return agentcore.DecisionDeny, agentcore.ErrRunSuperseded
		}
		return agentcore.DecisionAllow, nil

	default:
		h.updateExecution(execution.ID, ToolCanceled, "审批状态未知")
		return agentcore.DecisionDeny, agentcore.ErrApprovalExpired
	}
}

// After 在同一事务中保存工具执行结果与对应工具消息。
//
// 外部操作已经成功但本地事务失败时，结果无法确认；UI 与查询接口会看到
// 执行记录停在 running，重启处理会把它标为 unknown，不会伪装成普通失败重试。
func (h *runHooks) After(_ context.Context, call agentcore.ToolCall, result agentcore.ToolResultMessage) error {
	execID, ok := h.takeExecution(call.ID)
	if !ok {
		return fmt.Errorf("未找到工具 %s 的执行记录", call.Name)
	}

	message := h.toolMessage(call, result)
	ctx, cancel := h.svc.persistContext()
	defer cancel()
	if err := h.svc.store.FinishToolExecution(ctx, execID,
		ToolExecutionStatus(result.Status), result.Text, message); err != nil {
		// 外部操作可能已经成功；尽力把执行记录标为结果未知，便于人工核对。
		if result.Status == agentcore.ToolSucceeded {
			h.updateExecution(execID, ToolUnknown, result.Text)
		}
		return err
	}
	h.markSaved(call.ID)
	return nil
}

// emit 把核心事件映射为既有 SSE 事件，并承担助手与校验失败结果的持久化。
func (h *runHooks) emit(_ context.Context, event agentcore.Event) error {
	switch value := event.(type) {
	case agentcore.TextDelta:
		h.svc.emit(h.run.ID, Event{Type: "text_delta", Delta: value.Text})

	case agentcore.MessageEnded:
		return h.saveAssistant(value.Message)

	case agentcore.ToolStarted:
		h.svc.emit(h.run.ID, Event{
			Type:       "tool_start",
			ToolCallID: value.Call.ID,
			ToolName:   value.Call.Name,
			Arguments:  value.Call.Arguments,
			Status:     string(ToolRunning),
		})

	case agentcore.ToolEnded:
		if !h.takeSaved(value.Call.ID) {
			message := h.toolMessage(value.Call, value.Result)
			ctx, cancel := h.svc.persistContext()
			err := h.svc.store.AppendMessage(ctx, message)
			cancel()
			if err != nil {
				return err
			}
		}
		h.svc.emit(h.run.ID, Event{
			Type:       "tool_end",
			ToolCallID: value.Call.ID,
			ToolName:   value.Call.Name,
			Status:     string(value.Result.Status),
			Result:     value.Result.Text,
		})
	}
	return nil
}

// saveAssistant 保存完整助手消息；异常终止的文本按草稿处理，排除在历史之外。
func (h *runHooks) saveAssistant(message agentcore.AssistantMessage) error {
	status := MessageComplete
	switch message.StopReason {
	case agentcore.StopError, agentcore.StopAborted, agentcore.StopLength, agentcore.StopContentFilter:
		status = MessageDraft
	}

	text := agentcore.TextContent(message)
	calls := agentcore.ToolCalls(message)
	if text == "" && len(calls) == 0 {
		return nil
	}

	ctx, cancel := h.svc.persistContext()
	defer cancel()
	return h.svc.store.AppendMessage(ctx, Message{
		ConversationID: h.run.ConversationID,
		RunID:          h.run.ID,
		Role:           RoleAssistant,
		Content:        text,
		ToolCalls:      fromCoreToolCalls(calls),
		Status:         status,
		CreatedAt:      time.Now(),
	})
}

func (h *runHooks) toolMessage(call agentcore.ToolCall, result agentcore.ToolResultMessage) Message {
	return Message{
		ConversationID: h.run.ConversationID,
		RunID:          h.run.ID,
		Role:           RoleTool,
		Content:        result.Text,
		ToolCallID:     call.ID,
		Name:           call.Name,
		Status:         MessageComplete,
		IsError:        result.IsError,
		ToolStatus:     string(result.Status),
		CreatedAt:      time.Now(),
	}
}

func (h *runHooks) saveExecution(execution ToolExecution) error {
	ctx, cancel := h.svc.persistContext()
	defer cancel()
	return h.svc.store.CreateToolExecution(ctx, execution)
}

func (h *runHooks) updateExecution(id string, status ToolExecutionStatus, result string) {
	ctx, cancel := h.svc.persistContext()
	defer cancel()
	if err := h.svc.store.UpdateToolExecution(ctx, id, status, result); err != nil {
		h.svc.logger.Error("更新工具执行记录失败", "execution_id", id, "error", err)
	}
}

func (h *runHooks) abandonExecution(id string, cause error) {
	ctx, cancel := h.svc.persistContext()
	defer cancel()
	_ = h.svc.store.InvalidateApprovals(ctx, h.run.ID)
	_ = h.svc.store.UpdateToolExecution(ctx, id, ToolCanceled, cause.Error())
}

func (h *runHooks) resumeRun() error {
	ctx, cancel := h.svc.persistContext()
	defer cancel()
	active, err := h.svc.store.UpdateRunStatus(ctx, h.run.ID, RunRunning, "", RunWaitingApproval)
	if err != nil {
		return err
	}
	if !active {
		return agentcore.ErrRunSuperseded
	}
	return nil
}

func (h *runHooks) remember(callID, execID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.exec[callID] = append(h.exec[callID], execID)
}

func (h *runHooks) takeExecution(callID string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := h.exec[callID]
	if len(ids) == 0 {
		return "", false
	}
	id := ids[0]
	if len(ids) == 1 {
		delete(h.exec, callID)
	} else {
		h.exec[callID] = ids[1:]
	}
	return id, true
}

func (h *runHooks) markSaved(callID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.saved[callID] = true
}

func (h *runHooks) takeSaved(callID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	saved := h.saved[callID]
	delete(h.saved, callID)
	return saved
}
