// Package runtime 实现两层模型/工具循环、预算、上下文裁剪与串行工具执行。
//
// 依赖方向：runtime → agentcore。它不导入装配、工具实现、存储或 HTTP。
package runtime

import (
	"context"
	"errors"
	"fmt"
	"time"

	"Pigo-agent/internal/agentcore"
)

// Config 是一次运行所需的全部输入。
//
// Steering 在每批工具结果回填后非阻塞消费一次；FollowUp 只在模型自然收敛时消费。
type Config struct {
	Input     agentcore.Input
	Stream    agentcore.StreamFunc
	Tools     *ToolSet
	Hooks     agentcore.Hooks
	Emit      agentcore.EventSink
	MaxRounds int
	Budget    time.Duration
	Steering  func() []agentcore.UserMessage
	FollowUp  func() []agentcore.UserMessage
}

// Run 执行一次运行，直到模型正常完成、取消、超时或达到轮数上限。
//
// 普通终态通过 Result.Status 表达；事件接收器或关键回调故障等基础设施问题
// 同时以 error 返回。
func Run(ctx context.Context, cfg Config) (agentcore.Result, error) {
	cfg = withDefaults(cfg)
	tools := cfg.Tools
	if tools == nil {
		tools = EmptyToolSet()
	}
	prepare := cfg.Hooks.Prepare
	if prepare == nil {
		prepare = DefaultPrepare
	}
	messages := append([]agentcore.Message(nil), cfg.Input.Messages...)
	runner := &runner{
		cfg:      cfg,
		budget:   newRunBudget(cfg.Budget),
		prepare:  prepare,
		tools:    tools,
		messages: messages,
		produced: append([]agentcore.Message(nil), messages...),
	}
	defer runner.budget.pause()
	return runner.loop(ctx)
}

type runner struct {
	cfg      Config
	budget   *runBudget
	prepare  agentcore.PrepareFunc
	tools    *ToolSet
	messages []agentcore.Message
	produced []agentcore.Message
	calls    int
	turnOpen bool
}

func (r *runner) loop(ctx context.Context) (agentcore.Result, error) {
	if err := r.emit(ctx, agentcore.RunStarted{}); err != nil {
		return r.finish(ctx, agentcore.StatusFailed, "事件交付失败: "+err.Error(), err)
	}

	for {
		if ctx.Err() != nil {
			return r.finish(ctx, agentcore.StatusCanceled, "运行已取消", nil)
		}
		if r.budget.expired() {
			return r.finish(ctx, agentcore.StatusTimeout, "执行超时", nil)
		}
		if r.calls >= r.cfg.MaxRounds {
			return r.finish(ctx, agentcore.StatusMaxRounds,
				fmt.Sprintf("达到最大模型调用轮数 %d", r.cfg.MaxRounds), nil)
		}
		r.calls++

		if err := r.emit(ctx, agentcore.TurnStarted{Round: r.calls}); err != nil {
			return r.finish(ctx, agentcore.StatusFailed, "事件交付失败: "+err.Error(), err)
		}
		r.turnOpen = true

		request, err := r.prepare(ctx, r.input())
		if err != nil {
			return r.finish(ctx, agentcore.StatusFailed, err.Error(), nil)
		}
		assistant, emitErr := r.stream(ctx, request)
		if emitErr != nil {
			return r.finish(ctx, agentcore.StatusFailed, "事件交付失败: "+emitErr.Error(), emitErr)
		}

		terminal, reason := classifyAssistant(ctx, r.budget, assistant)
		// 取消且没有任何模型输出时只记录运行终态。
		if terminal != "" && assistant.StopReason == agentcore.StopAborted && len(assistant.Content) == 0 {
			return r.finish(ctx, terminal, reason, nil)
		}
		if err := r.appendAssistant(ctx, assistant); err != nil {
			return r.finish(ctx, agentcore.StatusFailed, "保存模型消息失败: "+err.Error(), err)
		}
		if terminal != "" {
			return r.finish(ctx, terminal, reason, nil)
		}

		calls := agentcore.ToolCalls(assistant)
		if len(calls) == 0 {
			if assistant.StopReason == agentcore.StopToolCalls {
				return r.finish(ctx, agentcore.StatusFailed, "模型声明了工具调用但没有返回完整调用", nil)
			}
			// 自然收敛：先看 steering，再消费一次 follow-up。
			if steering := take(r.cfg.Steering); len(steering) > 0 {
				r.inject(steering)
				if err := r.endTurn(ctx); err != nil {
					return r.finish(ctx, agentcore.StatusFailed, "事件交付失败: "+err.Error(), err)
				}
				continue
			}
			if followUp := take(r.cfg.FollowUp); len(followUp) > 0 {
				r.inject(followUp)
				if err := r.endTurn(ctx); err != nil {
					return r.finish(ctx, agentcore.StatusFailed, "事件交付失败: "+err.Error(), err)
				}
				continue
			}
			if err := r.endTurn(ctx); err != nil {
				return r.finish(ctx, agentcore.StatusFailed, "事件交付失败: "+err.Error(), err)
			}
			return r.finish(ctx, agentcore.StatusCompleted, "", nil)
		}

		if assistant.StopReason != agentcore.StopToolCalls {
			if err := r.endTurn(ctx); err != nil {
				return r.finish(ctx, agentcore.StatusFailed, "事件交付失败: "+err.Error(), err)
			}
			return r.finish(ctx, agentcore.StatusFailed, "停止原因与工具调用不一致", nil)
		}

		for _, call := range calls {
			outcome := r.executeTool(ctx, call)
			if outcome.infra != nil {
				return r.finish(ctx, agentcore.StatusFailed, outcome.infra.Error(), outcome.infra)
			}
			if outcome.result != nil {
				if err := r.recordResult(ctx, call, *outcome.result, outcome.persist); err != nil {
					return r.finish(ctx, agentcore.StatusFailed, "保存工具结果失败: "+err.Error(), err)
				}
			}
			if outcome.abort != "" {
				return r.finish(ctx, outcome.abort, outcome.reason, nil)
			}
		}

		if err := r.endTurn(ctx); err != nil {
			return r.finish(ctx, agentcore.StatusFailed, "事件交付失败: "+err.Error(), err)
		}
		if steering := take(r.cfg.Steering); len(steering) > 0 {
			r.inject(steering)
		}
	}
}

func (r *runner) input() agentcore.Input {
	input := r.cfg.Input
	input.Messages = append([]agentcore.Message(nil), r.messages...)
	input.Tools = r.tools.Definitions()
	return input
}

func (r *runner) stream(ctx context.Context, request agentcore.Request) (agentcore.AssistantMessage, error) {
	if r.cfg.Stream == nil {
		return agentcore.AssistantMessage{StopReason: agentcore.StopError, ErrorMessage: "未配置模型连接"}, nil
	}
	streamCtx, cancel := r.budget.context(ctx)
	var emitErr error
	message := r.cfg.Stream(streamCtx, request, func(delta string) {
		if emitErr != nil {
			return
		}
		if err := r.emit(streamCtx, agentcore.TextDelta{Text: delta}); err != nil {
			emitErr = err
			cancel()
		}
	})
	cancel()
	return message, emitErr
}

func (r *runner) appendAssistant(ctx context.Context, assistant agentcore.AssistantMessage) error {
	if err := r.emit(ctx, agentcore.MessageEnded{Message: assistant}); err != nil {
		return err
	}
	r.messages = append(r.messages, assistant)
	r.produced = append(r.produced, assistant)
	return nil
}

type toolOutcome struct {
	result  *agentcore.ToolResultMessage
	persist bool
	abort   agentcore.Status
	reason  string
	infra   error
}

func (r *runner) executeTool(ctx context.Context, call agentcore.ToolCall) toolOutcome {
	tool, ok := r.tools.Get(call.Name)
	if !ok {
		return backfill(call, "工具不存在: "+call.Name, agentcore.ToolFailed)
	}

	args := []byte(call.Arguments)
	if len(trimmed(args)) == 0 {
		args = []byte(`{}`)
	}
	if !agentcore.IsJSONObject(args) {
		return backfill(call, "工具参数不是有效的 JSON 对象", agentcore.ToolFailed)
	}
	execute, err := tool.Prepare(args)
	if err != nil {
		return backfill(call, "工具参数无效: "+err.Error(), agentcore.ToolFailed)
	}

	// 审批门控不能被缺省值绕过：需要审批但没有审批钩子时零执行，
	// 也不能调用 After 伪造一条已登记的执行记录。
	if tool.RequiresApproval && r.cfg.Hooks.Before == nil {
		return backfill(call, "工具需要审批，但未配置审批钩子，已拒绝执行。", agentcore.ToolRejected)
	}
	if tool.RequiresApproval {
		r.budget.pause()
	}
	decision := agentcore.DecisionAllow
	var beforeErr error
	if r.cfg.Hooks.Before != nil {
		decision, beforeErr = r.cfg.Hooks.Before(ctx, call, tool)
	}
	if tool.RequiresApproval {
		r.budget.resume()
	}
	if beforeErr != nil {
		status, reason := classify(ctx, r.budget, beforeErr)
		return toolOutcome{abort: status, reason: reason}
	}
	switch decision {
	case agentcore.DecisionAllow:
		// 显式允许（无需审批的工具在缺省时也走这里）。
	case agentcore.DecisionDeny:
		outcome := backfill(call, "用户拒绝了该操作，工具未执行。", agentcore.ToolRejected)
		outcome.persist = true
		return outcome
	default:
		// 未知决策按拒绝处理：不执行，也不伪造执行记录。
		return backfill(call, "审批返回未知决策，已拒绝执行。", agentcore.ToolRejected)
	}

	if err := r.emit(ctx, agentcore.ToolStarted{Call: call}); err != nil {
		return toolOutcome{infra: err}
	}

	toolCtx, cancel := r.budget.context(ctx)
	text, runErr := execute(toolCtx)
	toolCtxErr := toolCtx.Err()
	cancel()

	switch {
	case runErr == nil:
		return toolOutcome{
			result:  &agentcore.ToolResultMessage{CallID: call.ID, Name: call.Name, Text: text, Status: agentcore.ToolSucceeded},
			persist: true,
		}
	case agentcore.IsUnknown(runErr):
		return toolOutcome{
			result: &agentcore.ToolResultMessage{
				CallID: call.ID, Name: call.Name, Text: "工具执行结果未知: " + runErr.Error(),
				IsError: true, Status: agentcore.ToolUnknown,
			},
			persist: true,
			abort:   agentcore.StatusUnknown,
			reason:  runErr.Error(),
		}
	case toolCtxErr != nil:
		status := agentcore.StatusTimeout
		reason := "执行超时"
		if ctx.Err() != nil {
			status = agentcore.StatusCanceled
			reason = "运行已取消"
		}
		execStatus := agentcore.ToolCanceled
		if tool.RequiresApproval {
			execStatus = agentcore.ToolUnknown
			reason += "，外部操作结果未知"
		}
		return toolOutcome{
			result: &agentcore.ToolResultMessage{
				CallID: call.ID, Name: call.Name, Text: "工具执行未正常完成: " + runErr.Error(),
				IsError: true, Status: execStatus,
			},
			persist: true,
			abort:   status,
			reason:  reason,
		}
	default:
		// 工具已经开始执行，普通失败也必须经过 After 恰好一次：
		// HTTP 在同一事务中保存 failed 执行记录和配对消息，随后继续回填。
		outcome := backfill(call, "工具执行失败: "+runErr.Error(), agentcore.ToolFailed)
		outcome.persist = true
		return outcome
	}
}

func backfill(call agentcore.ToolCall, text string, status agentcore.ToolStatus) toolOutcome {
	return toolOutcome{
		result: &agentcore.ToolResultMessage{
			CallID: call.ID, Name: call.Name, Text: text, IsError: true, Status: status,
		},
	}
}

func (r *runner) recordResult(ctx context.Context, call agentcore.ToolCall, result agentcore.ToolResultMessage, persist bool) error {
	if persist && r.cfg.Hooks.After != nil {
		if err := r.cfg.Hooks.After(ctx, call, result); err != nil {
			return err
		}
	}
	if err := r.emit(ctx, agentcore.ToolEnded{Call: call, Result: result}); err != nil {
		return err
	}
	r.messages = append(r.messages, result)
	r.produced = append(r.produced, result)
	return nil
}

func (r *runner) inject(messages []agentcore.UserMessage) {
	for _, message := range messages {
		r.messages = append(r.messages, message)
		r.produced = append(r.produced, message)
	}
}

func (r *runner) endTurn(ctx context.Context) error {
	if !r.turnOpen {
		return nil
	}
	r.turnOpen = false
	return r.emit(ctx, agentcore.TurnEnded{})
}

func (r *runner) finish(ctx context.Context, status agentcore.Status, reason string, infra error) (agentcore.Result, error) {
	var firstErr error
	if err := r.endTurn(ctx); err != nil {
		firstErr = err
	}
	result := agentcore.Result{
		Status:   status,
		Reason:   reason,
		Messages: append([]agentcore.Message(nil), r.produced...),
	}
	if err := r.emit(ctx, agentcore.RunEnded{Result: result}); err != nil && firstErr == nil {
		firstErr = err
	}
	if infra != nil && firstErr == nil {
		firstErr = infra
	}
	return result, firstErr
}

func (r *runner) emit(ctx context.Context, event agentcore.Event) error {
	if r.cfg.Emit == nil {
		return nil
	}
	return r.cfg.Emit(ctx, event)
}

func classifyAssistant(ctx context.Context, budget *runBudget, message agentcore.AssistantMessage) (agentcore.Status, string) {
	switch message.StopReason {
	case agentcore.StopError:
		if ctx.Err() != nil {
			return agentcore.StatusCanceled, "运行已取消"
		}
		if budget.expired() {
			return agentcore.StatusTimeout, "执行超时"
		}
		reason := message.ErrorMessage
		if reason == "" {
			reason = "模型调用失败"
		}
		return agentcore.StatusFailed, reason
	case agentcore.StopAborted:
		switch {
		case ctx.Err() != nil:
			return agentcore.StatusCanceled, "运行已取消"
		case budget.expired():
			return agentcore.StatusTimeout, "执行超时"
		default:
			return agentcore.StatusFailed, "模型流已中止"
		}
	case agentcore.StopLength:
		return agentcore.StatusFailed, "模型输出因长度限制被截断"
	case agentcore.StopContentFilter:
		return agentcore.StatusFailed, "模型输出被内容策略截断"
	default:
		return "", ""
	}
}

func classify(ctx context.Context, budget *runBudget, err error) (agentcore.Status, string) {
	switch {
	case errors.Is(err, agentcore.ErrApprovalExpired):
		return agentcore.StatusFailed, "审批已过期，运行终止"
	case errors.Is(err, agentcore.ErrRunSuperseded):
		return agentcore.StatusCanceled, "运行已失效"
	case errors.Is(err, context.Canceled) || ctx.Err() != nil:
		return agentcore.StatusCanceled, "运行已取消"
	case errors.Is(err, context.DeadlineExceeded) || budget.expired():
		return agentcore.StatusTimeout, "执行超时"
	default:
		return agentcore.StatusFailed, err.Error()
	}
}

func take(source func() []agentcore.UserMessage) []agentcore.UserMessage {
	if source == nil {
		return nil
	}
	return source()
}

func trimmed(raw []byte) []byte {
	start, end := 0, len(raw)
	for start < end && isSpace(raw[start]) {
		start++
	}
	for end > start && isSpace(raw[end-1]) {
		end--
	}
	return raw[start:end]
}

func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func withDefaults(cfg Config) Config {
	if cfg.MaxRounds <= 0 {
		cfg.MaxRounds = 8
	}
	if cfg.Budget <= 0 {
		if cfg.Input.Budget > 0 {
			cfg.Budget = cfg.Input.Budget
		} else {
			cfg.Budget = 3 * time.Minute
		}
	}
	return cfg
}
