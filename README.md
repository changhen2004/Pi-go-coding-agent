# Pi-go-coding-agent

本机 HTTP Agent 支持会话、运行、SSE 和工具审批。模型通过 OpenAI 兼容接口调用。

Provider 通过 PI_AGENT_BASE_URL、PI_AGENT_MODEL 及可选的 PI_AGENT_API_KEY 配置。

## 本机 HTTP 接口

在 Linux/WSL 中使用同一组 `PI_AGENT_*` 环境变量启动。可用 `-config` 加载具名模型、知识检索和只读运维工具。

```bash
go run ./cmd/agent
curl -X POST http://127.0.0.1:8091/v1/conversations
```

| 用途 | 路径 |
| --- | --- |
| 创建、读取会话 | `POST /v1/conversations`、`GET /v1/conversations/{id}` |
| 提交消息 | `POST /v1/conversations/{id}/messages`，JSON 为 `{"content":"分析告警"}`，可选 `model` |
| 查询、取消运行 | `GET /v1/runs/{id}`、`POST /v1/runs/{id}/cancel` |
| 订阅 SSE | `GET /v1/runs/{id}/events`，先返回快照，再推送实时事件 |
| 查看、决定工具审批 | `GET /v1/runs/{id}/approvals`、`POST /v1/approvals/{id}/decision`，提交 `{"decision":"approve"}` 或 `{"decision":"reject"}` |

接口无需登录或 Token，仅监听回环地址。同一台机器上的进程可访问这些接口，请勿转发到公网。命令默认只注册启用的只读工具，审批流仍可处理注册时标记为需要审批的工具。SSE 断线后可查询已保存的新状态。

HTTP 默认使用 `data/http-agent.db`，可用 `-db` 改路径。旧账号数据库会被拒绝打开，CLI 的 `-session` 数据库也应独立使用。

## 验证

```bash
make build test vet test-race
```
