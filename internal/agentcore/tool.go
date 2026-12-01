package agentcore

import (
	"context"
	"encoding/json"
	"errors"
)

// ExecuteFunc 是已完成参数解析与校验的工具执行入口。
type ExecuteFunc func(context.Context) (string, error)

// Tool 是一个可被模型调用的工具。
//
// RequiresApproval 是静态属性，不受模型参数影响。Prepare 负责解析参数、检查必填项
// 与取值范围，并返回捕获已校验参数的执行函数；执行函数仍需检查易变状态。
type Tool struct {
	Definition       ToolDefinition
	RequiresApproval bool
	Prepare          func(json.RawMessage) (ExecuteFunc, error)
}

// Run 是 Prepare + Execute 的便捷封装，主要供工具自身的单元测试使用。
// 运行时必须按 Prepare → Before → Execute → After 的顺序调用，不能直接使用 Run。
func (t Tool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if t.Prepare == nil {
		return "", errors.New("工具缺少执行入口")
	}
	execute, err := t.Prepare(args)
	if err != nil {
		return "", err
	}
	return execute(ctx)
}

// Decision 是审批结果。
type Decision int

const (
	// DecisionAllow 允许执行本次调用。
	DecisionAllow Decision = iota
	// DecisionDeny 拒绝本次调用，调用方应回填拒绝结果而不执行工具。
	DecisionDeny
)

// ErrResultUnknown 表示外部操作已经开始，但无法确认是否成功。
var ErrResultUnknown = errors.New("外部操作结果未知")

// UnknownError 标记“结果未知”的工具错误。
//
// 上层收到该错误必须停止运行并记录结果未知，不能伪装成普通失败让模型重试。
type UnknownError struct {
	Cause error
}

func (e *UnknownError) Error() string {
	if e.Cause == nil {
		return ErrResultUnknown.Error()
	}
	return ErrResultUnknown.Error() + ": " + e.Cause.Error()
}

func (e *UnknownError) Unwrap() error { return e.Cause }

func (e *UnknownError) Is(target error) bool { return target == ErrResultUnknown }

// Unknown 把错误包装为结果未知。
func Unknown(cause error) error { return &UnknownError{Cause: cause} }

// IsUnknown 判断错误是否为结果未知。
func IsUnknown(err error) bool { return errors.Is(err, ErrResultUnknown) }

var (
	// ErrApprovalExpired 表示工具审批已过期。
	ErrApprovalExpired = errors.New("审批已过期")
	// ErrRunSuperseded 表示运行已取消或失效。
	ErrRunSuperseded = errors.New("运行已失效")
)
