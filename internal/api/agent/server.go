// Package agent 提供通用 Agent 服务的 HTTP/SSE 入口。
package agent

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"Pigo-agent/internal/session"
)

// Server 持有本地会话服务。
type Server struct {
	svc    *session.Service
	logger *slog.Logger
}

// New 注册本地接口。网络请求受回环地址限制，工具审批独立处理。
func New(svc *session.Service, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{svc: svc, logger: logger}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("POST /v1/conversations", s.createConversation)
	mux.HandleFunc("GET /v1/conversations/{id}", s.getConversation)
	mux.HandleFunc("POST /v1/conversations/{id}/messages", s.submitMessage)
	mux.HandleFunc("GET /v1/runs/{id}", s.getRun)
	mux.HandleFunc("POST /v1/runs/{id}/cancel", s.cancelRun)
	mux.HandleFunc("GET /v1/runs/{id}/events", s.streamEvents)
	mux.HandleFunc("GET /v1/runs/{id}/approvals", s.listApprovals)
	mux.HandleFunc("POST /v1/approvals/{id}/decision", s.decideApproval)
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
		host, _, hostErr := net.SplitHostPort(r.Host)
		if hostErr != nil {
			host = strings.Trim(r.Host, "[]")
		}
		// 同时检查 Host，避免浏览器经 DNS 重绑定访问本地接口。
		if err != nil || !net.ParseIP(remoteHost).IsLoopback() ||
			(!strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback()) {
			writeError(w, http.StatusForbidden, "只允许本机访问")
			return
		}
		protected.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := decoder.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是有效 JSON")
		return false
	}
	return true
}

func (s *Server) writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, session.ErrNotFound):
		writeError(w, http.StatusNotFound, "记录不存在")
	case errors.Is(err, session.ErrRunActive):
		writeError(w, http.StatusConflict, "会话已有运行中的任务")
	case errors.Is(err, session.ErrConflict):
		writeError(w, http.StatusConflict, "状态冲突")
	case errors.Is(err, session.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		s.logger.Error("请求处理失败", "error", err)
		writeError(w, http.StatusInternalServerError, "内部错误")
	}
}
