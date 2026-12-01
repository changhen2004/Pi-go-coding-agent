SHELL := /bin/bash
.DEFAULT_GOAL := help

BINARY_AGENT := bin/pi-agent
BINARY_HTTP := bin/agent-http
BINARY_KNOWLEDGE := bin/knowledgeimport
BINARY_RAGEVAL := bin/rageval

.PHONY: help build run-agent knowledge-import rag-eval test test-race vet fmt lint tidy up down clean

help: ## 显示帮助
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-20s\033[0m %s\n", $$1, $$2}'

build: ## 构建 CLI、本机 HTTP、知识导入与评测命令
	@mkdir -p bin
	go build -buildvcs=false -o $(BINARY_AGENT) ./cmd/pi-agent
	go build -buildvcs=false -o $(BINARY_HTTP) ./cmd/agent
	go build -buildvcs=false -o $(BINARY_KNOWLEDGE) ./cmd/knowledgeimport
	go build -buildvcs=false -o $(BINARY_RAGEVAL) ./cmd/rageval

run-agent: ## 启动本机 HTTP 服务
	go run ./cmd/agent

knowledge-import: ## 导入 Runbook 知识库（需启用 RAG）
	go run ./cmd/knowledgeimport

rag-eval: ## 运行 Runbook 检索评测（需启用 RAG）
	go run ./cmd/rageval

test: ## 运行全部测试
	go test ./... -count=1

test-race: ## 运行关键并发测试
	go test -race ./cmd/pi-agent ./internal/agentcore ./internal/runtime ./internal/provider/openai ./internal/clisession ./internal/api/agent ./internal/session ./internal/store ./internal/tools/... -count=1

vet: ## go vet
	go vet ./...

fmt: ## gofmt 格式化
	gofmt -w $$(find . -name '*.go' -not -path './vendor/*')

lint: ## golangci-lint（如已安装）
	@golangci-lint run 2>/dev/null || echo "golangci-lint not installed"

tidy: ## 整理依赖
	go mod tidy

up: ## 启动 RAG 使用的本地 Qdrant
	docker compose up -d qdrant

down: ## 停止本地 Qdrant
	docker compose down

clean: ## 清理构建产物
	rm -rf bin coverage.out
