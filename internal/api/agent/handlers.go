package agent

import (
	"net/http"
	"time"

	"Pigo-agent/internal/session"
)

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) createConversation(w http.ResponseWriter, r *http.Request) {
	conversation, err := s.svc.CreateConversation(r.Context())
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, conversation)
}

func (s *Server) getConversation(w http.ResponseWriter, r *http.Request) {
	conversation, messages, runs, err := s.svc.Conversation(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"conversation": conversation,
		"messages":     messages,
		"runs":         runs,
	})
}

func (s *Server) submitMessage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Content string `json:"content"`
		Model   string `json:"model"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}

	run, err := s.svc.Submit(r.Context(), r.PathValue("id"), body.Content, body.Model)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{
		"run_id": run.ID,
		"status": string(run.Status),
		"model":  run.Model,
	})
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	detail, err := s.svc.RunDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"run":               detail.Run,
		"tool_executions":   detail.Tools,
		"pending_approvals": approvalViews(detail),
	})
}

func (s *Server) cancelRun(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.Cancel(r.Context(), r.PathValue("id")); err != nil {
		s.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": string(session.RunCanceled)})
}

func (s *Server) listApprovals(w http.ResponseWriter, r *http.Request) {
	detail, err := s.svc.RunDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"approvals": approvalViews(detail)})
}

func (s *Server) decideApproval(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Decision string `json:"decision"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	approve := false
	switch body.Decision {
	case "approve":
		approve = true
	case "reject":
	default:
		writeError(w, http.StatusBadRequest, `decision 必须是 "approve" 或 "reject"`)
		return
	}

	if err := s.svc.Decide(r.Context(), r.PathValue("id"), approve); err != nil {
		s.writeServiceError(w, err)
		return
	}
	status := string(session.ApprovalRejected)
	if approve {
		status = string(session.ApprovalApproved)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": status})
}

// approvalView 把审批与对应工具执行的固定参数一起展示；
// 审批只对这条工具执行有效，参数变化或新调用必须重新审批。
type approvalView struct {
	ID         string    `json:"id"`
	Status     string    `json:"status"`
	ExpiresAt  time.Time `json:"expires_at"`
	ToolCallID string    `json:"tool_call_id"`
	ToolName   string    `json:"tool_name"`
	Arguments  string    `json:"arguments"`
}

func approvalViews(detail *session.RunDetail) []approvalView {
	executions := make(map[string]session.ToolExecution, len(detail.Tools))
	for _, execution := range detail.Tools {
		executions[execution.ID] = execution
	}

	out := make([]approvalView, 0, len(detail.Approvals))
	for _, approval := range detail.Approvals {
		view := approvalView{
			ID:        approval.ID,
			Status:    string(approval.Status),
			ExpiresAt: approval.ExpiresAt,
		}
		if execution, ok := executions[approval.ToolExecutionID]; ok {
			view.ToolCallID = execution.ToolCallID
			view.ToolName = execution.ToolName
			view.Arguments = execution.Arguments
		}
		out = append(out, view)
	}
	return out
}
