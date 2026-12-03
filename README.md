# Pi-go-coding-agent

用 Go 实现的本地编码 Agent。CLI 默认只读，可检索源码和解释调用链；在交互终端启用写工具后，可逐次审批文件创建、精确编辑和命令执行。CLI 与本机 HTTP/SSE 共用模型和工具循环，可按需接入 Runbook 知识库与只读运维查询。

## 快速开始

需要 Go 1.25+ 和支持工具调用与 SSE 的 OpenAI 兼容端点。CLI 直接在本机运行，命令工具支持 Linux/WSL。端点要求鉴权时，通过环境变量设置 `PI_AGENT_API_KEY`。

```bash
export PI_AGENT_BASE_URL='http://127.0.0.1:8000/v1'
export PI_AGENT_MODEL='your-model'
export PI_AGENT_API_KEY='xxxx'

# 交互式 REPL：在终端启动一次，连续提问；输入 /exit 或 Ctrl+D 退出
go run ./cmd/pi-agent -workdir .

# 命名会话：连续提问并保存成功轮次，重启后继续
go run ./cmd/pi-agent -workdir . -session project

# 单次任务：沿用精简输出，退出码表示本轮结果
go run ./cmd/pi-agent -workdir . -p '这个项目的工具调用从哪里进入？请给出文件和行号。'

# 在交互终端中，每次展示修改或命令并输入 yes 才执行
go run ./cmd/pi-agent -workdir . -allow-write -p '修复指定缺陷，并运行相关测试'
```

| CLI 工具 | 启用方式 |
| --- | --- |
| `list_directory`、`read_file`、`search_text` | 默认注册 |
| `create_file`、`edit_file`、`run_command` | 交互终端传入 `-allow-write`，每次操作输入 `yes` |
| `knowledge_search` | 传入 `-rag-config`，查询已导入的知识索引 |
| `prometheus_query`、`prometheus_range_query`、`prometheus_alerts`、`rabbitmq_queue_status` | 传入 `-ops-config`，按服务配置注册 |

- 文件操作限定在工作区内，跳过隐藏路径、`config.env` 和符号链接。文本文件上限为 256 KiB，目录列表最多检查 64 项。编辑校验全文件 SHA-256 和旧文本的唯一匹配，新建使用排他创建。
- `-max-rounds` 默认 20，`-timeout` 默认 5 分钟（不含审批等待）。单条命令默认 30 秒，上限 120 秒。`-verbose` 将工具状态写入 stderr。
- 命令以当前用户权限运行，`-workdir` 只设置命令工作目录。任务、选读源码和工具输出可能发送到配置的模型端点。
- REPL 把提示符、审批和诊断写入 stderr，助手回答流式写入 stdout；每轮结束回到 `pi>`。空行重新提示，`/exit` 退出。运行或审批期间 Ctrl+C 只取消当前任务，空闲时 Ctrl+C 或 EOF 结束会话。
- 单次模式只在 stdout 输出最终回答。退出码 0 表示运行正常结束，具体测试和构建结果见工具输出。

## 架构总览

```mermaid
flowchart TB
    User["终端用户<br/>本机 HTTP 客户端"]
    subgraph Process["Agent 进程"]
        CLI["cmd/pi-agent<br/>CLI 单次任务<br/>逐次审批"]
        HTTP["cmd/agent<br/>HTTP/SSE<br/>会话与运行管理"]
        Loop["internal/runtime<br/>模型与工具循环<br/>上下文裁剪"]
        Model["provider/openai<br/>协议转换<br/>流式解析"]
        Gate["工具流水线<br/>准备 → 审批 → 执行 → 收尾"]
        Workspace["tools/workspace<br/>仅 CLI 注册"]
        Ops["tools/ops<br/>按配置启用"]
    end
    DB[("本机 SQLite<br/>CLI 与 HTTP 分库")]
    FS["工作区文件 / Linux 命令"]
    subgraph Services["配置的服务端点"]
        LLM["OpenAI 兼容模型"]
        RAG["Embedding / Qdrant<br/>可选 Reranker"]
        Metrics["Prometheus / RabbitMQ"]
    end
    User --> CLI & HTTP
    CLI --> Loop
    HTTP --> Loop
    CLI -.->|完整轮次| DB
    HTTP -.->|会话与执行记录| DB
    Loop <-->|请求 / 助手终态| Model
    Model <-->|Chat Completions / SSE| LLM
    Loop <-->|调用 / 回填| Gate
    Gate --> Workspace & Ops
    Workspace --> FS
    Ops --> RAG & Metrics
```

实线表示调用和回填，虚线表示 SQLite 持久化。分层参考 [pigo 架构总览](https://github.com/smallnest/pigo#架构总览)。

- **共享装配**由 `internal/app` 将配置转换为模型连接和工具集合。`internal/agentcore` 只依赖 Go 标准库，定义消息、事件、工具和钩子契约。
- **运行循环**先按预算选取完整历史轮次，再发起流式模型请求。收到完整工具调用后，逐个校验参数、执行并回填，直到模型结束或触及预算。普通工具失败作为结果回填，副作用结果未知时停止运行，避免自动重放。
- **权限边界**在工具执行前生效。CLI 展示本次工具及参数，只对当前调用授权；HTTP 默认只装配启用的只读业务工具。
- **会话边界**由入口负责。CLI 成功后追加完整轮次；HTTP 记录运行进度、审批和执行结果，通过 SSE 推送增量，并在重启时处理遗留运行。

Go 模块名为 `Pigo-agent`。核心接口、兼容策略和测试计划见 [重构设计](SPEC.md)。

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

运行时只查询已有 Qdrant 索引。检索词会发送给配置的 Embedding 服务，启用重排后，候选片段也会发送给重排服务。`rag.docs_dir` 相对于进程启动目录解析，默认 `docs`。评测配置和指标见 [RAG 评测说明](docs/eval/README.md)。

## 本地会话与运维工具

```bash
# 同一命名会话内连续追问
go run ./cmd/pi-agent -session project

# 分多次启动续接同一会话
go run ./cmd/pi-agent -session project -p '分析入口文件'
go run ./cmd/pi-agent -session project -p '继续梳理刚才的调用链'
go run ./cmd/pi-agent -ops-config configs/config.env -p '检查当前告警和 orders 队列'
```

- `-session` 按工作区和名称保存成功轮次。默认库为用户配置目录下的 `pigo/sessions.db`，可用 `-session-db` 指定路径。续接最多加载最近 20 轮，再按上下文预算裁剪。
- `-ops-config` 读取 [配置模板](configs/config.example.env) 中的 `prometheus` 和 `rabbitmq` 配置。启用所需服务并通过环境变量提供地址与凭据。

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

接口无需登录或 Token，仅监听回环地址。同一台机器上的进程可访问这些接口，请勿转发到公网。审批接口处理标记为需要审批的工具，默认装配的业务工具均为只读。SSE 断线后可查询已保存的状态。

HTTP 默认使用 `data/http-agent.db`，可用 `-db` 改路径。旧账号数据库会被拒绝打开，CLI 的 `-session` 数据库也应独立使用。

## 验证

```bash
make build test vet test-race
```
