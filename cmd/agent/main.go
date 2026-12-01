// 本机 HTTP/SSE 入口，与终端 CLI 共用模型循环和只读业务工具。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"

	"Pigo-agent/configs"
	agentapi "Pigo-agent/internal/api/agent"
	"Pigo-agent/internal/app"
	"Pigo-agent/internal/runtime"
	"Pigo-agent/internal/session"
	"Pigo-agent/internal/store"
)

func main() {
	configPath := flag.String("config", os.Getenv("AGENT_CONFIG"), "可选模型与只读工具 YAML 配置")
	addr := flag.String("listen", os.Getenv("AGENT_LISTEN_ADDR"), "本机回环监听地址，默认 127.0.0.1:8091")
	dbPath := flag.String("db", os.Getenv("AGENT_DB_PATH"), "本地 HTTP 会话库，默认 data/http-agent.db")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *configPath, *addr, *dbPath); err != nil {
		slog.Error("本地 HTTP 服务退出", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, configPath, listenAddr, dbPath string) error {
	cfg := &config.Config{}
	if configPath != "" {
		var err error
		cfg, err = config.Load(configPath)
		if err != nil {
			return err
		}
	}
	settings := cfg.AgentService
	if listenAddr == "" {
		listenAddr = settings.ListenAddr
		if listenAddr == "" {
			listenAddr = "127.0.0.1:8091"
		}
	}
	if dbPath == "" {
		dbPath = settings.DBPath
		if dbPath == "" {
			dbPath = "data/http-agent.db"
		}
	}
	address, err := loopbackAddress(listenAddr)
	if err != nil {
		return err
	}
	connections, defaultModel, err := cfg.HTTPModels()
	if err != nil {
		return err
	}
	models := make(map[string]session.Model, len(connections))
	for name, model := range connections {
		models[name] = session.Model{
			Provider:        app.NewStream(model),
			ContextWindow:   model.ContextWindow,
			MaxOutputTokens: model.MaxOutputTokens,
		}
	}

	available, closers, err := app.ReadOnlyTools(cfg)
	if err != nil {
		return err
	}
	for i := len(closers) - 1; i >= 0; i-- {
		defer closers[i].Close()
	}
	toolSet, err := runtime.NewToolSet(available)
	if err != nil {
		return err
	}

	lock, err := store.Lock(dbPath)
	if err != nil {
		return err
	}
	defer lock.Close()
	db, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	recoveryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, err = db.InterruptStale(recoveryCtx, time.Now())
	cancel()
	if err != nil {
		return fmt.Errorf("处理遗留运行: %w", err)
	}
	svc, err := session.New(db, session.Options{
		Models:           models,
		DefaultModel:     defaultModel,
		MaxRounds:        settings.MaxRounds,
		RunBudget:        time.Duration(settings.RunBudgetSeconds) * time.Second,
		ApprovalTTL:      time.Duration(settings.ApprovalTTLSeconds) * time.Second,
		SystemPrompt:     settings.SystemPrompt,
		Tools:            toolSet,
		ProcessID:        uuid.NewString(),
		SubscriberBuffer: settings.SubscriberBuffer,
	})
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           agentapi.New(svc, nil),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(listener) }()
	slog.Info("本地 HTTP 服务启动", "addr", listener.Addr(), "tools", toolSet.Names())
	var serveErr error
	select {
	case serveErr = <-errCh:
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
	case <-ctx.Done():
	}

	timeout := time.Duration(settings.ShutdownTimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	shutdownCtx, stop := context.WithTimeout(context.Background(), timeout)
	defer stop()
	runsErr := svc.Shutdown(shutdownCtx)
	httpErr := srv.Shutdown(shutdownCtx)
	if httpErr != nil {
		_ = srv.Close()
	}
	return errors.Join(serveErr, runsErr, httpErr)
}

func loopbackAddress(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", fmt.Errorf("监听地址必须包含回环地址和端口: %w", err)
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	if !net.ParseIP(host).IsLoopback() {
		return "", errors.New("免登录 HTTP 服务仅允许监听回环地址")
	}
	return net.JoinHostPort(host, port), nil
}
