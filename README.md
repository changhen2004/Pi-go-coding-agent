# Pi-go-coding-agent

基于现有 Go Agent 核心的本地 coding-agent：读取与搜索源码，经过逐次审批创建或精确修改文件，再执行测试和构建。默认只读，不引入新框架。

## 运行

需要 Go 1.25+ 和支持 SSE 工具调用的 OpenAI 兼容模型。CLI 直接在本机运行，无需注册账号或启动 Agent 服务。命令执行支持 Linux/WSL。按需安全设置 `PI_AGENT_API_KEY`，不要把密钥写入源码。

```bash
export PI_AGENT_BASE_URL='http://127.0.0.1:8000/v1'
export PI_AGENT_MODEL='your-model'

# 默认只读
go run ./cmd/pi-agent -workdir . -p '这个项目的工具调用从哪里进入？请给出文件和行号。'

# 在交互终端中，每次展示修改或命令并输入 yes 才执行
go run ./cmd/pi-agent -workdir . -allow-write -p '修复指定缺陷，并运行相关测试'
```

- 默认提供 `list_directory`、`read_file`、`search_text`。显式开启写权限后增加 `create_file`、`edit_file` 和 `run_command`。
- 编辑要求全文件 SHA-256 一致、旧文本唯一匹配；新建不覆盖。拒绝审批、空输入和 EOF 都不会执行该操作。
- `-max-rounds` 默认 20，`-timeout` 默认 5m（不含审批等待）；命令默认 30 秒、上限 120 秒；`-verbose` 输出工具状态。
- 文件工具跳过隐藏路径、`config.env` 与符号链接，仅处理不超过 256 KiB 的 UTF-8 文本。搜索会报告跳过和截断；目录列表最多检查 64 项。
- 命令以当前用户权限运行，工作目录不是沙箱。任务、选读源码及命令输出会发往模型端点，请使用可信工作区与端点。
- 默认每次运行独立，可用 `-session` 保存并续接对话。退出码 0 表示运行正常结束，具体测试结果请查看工具输出。

Go 模块名为 `Pigo-agent`。本地设计文档位于 `docs/architecture/coding-agent-spec.md`。

## 可选的知识检索

复制 `configs/config.example.env` 到 `configs/config.env`，设置 `rag.enabled: true`，配置 Embedding 模型、Qdrant gRPC 地址和向量维度。本地 Qdrant 可用 `make up` 启动。

```bash
# 首次使用或修改 Runbook 后显式更新索引
go run ./cmd/knowledgeimport -config configs/config.env

# 允许模型按需检索已导入的 Runbook
go run ./cmd/pi-agent -rag-config configs/config.env -p '队列堆积时该查哪些指标？请引用 Runbook。'

# 可选评测，会先更新索引
go run ./cmd/rageval -config configs/config.env
```

`-rag-config` 是显式开关。检索只查已有 Qdrant 索引，不创建集合或写入向量。向量化会把检索词发给配置的 Embedding 服务，启用重排时会把候选片段发给重排服务。`rag.docs_dir` 相对于启动 CLI 的当前目录解析，默认 `docs`。模型凭据仍由 `PI_AGENT_*` 环境变量提供。

## 本地会话与运维工具

```bash
go run ./cmd/pi-agent -session project -p '分析入口文件'
go run ./cmd/pi-agent -session project -p '继续梳理刚才的调用链'
go run ./cmd/pi-agent -ops-config configs/config.env -p '检查当前告警和 orders 队列'
```

- `-session` 将完整轮次写入本地 SQLite，按工作区和名称区分。默认库为用户配置目录下的 `pigo/sessions.db`，可用 `-session-db` 指定路径。续接时最多读取最近 20 轮，再按上下文预算裁剪。旧 HTTP 数据库和容器卷保留原状，CLI 不自动导入旧会话。
- `-ops-config` 仅注册配置中明确启用的 Prometheus 指标、范围与告警查询，以及 RabbitMQ 队列状态查询。填写已有服务地址，通过环境变量提供 RabbitMQ 凭据。工具只发起只读查询。

本地 CLI 无需启动 HTTP 服务或创建账号。

## 可选的本机 HTTP 接口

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
