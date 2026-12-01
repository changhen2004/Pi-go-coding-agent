# Agent 核心重构设计

**状态：待确认。** 基线为 `906ecc3`，Go 模块沿用 `Pigo-agent`。本次交付止于设计。重构以缩短「用户输入 → 模型流 → 工具审批与执行 → 回填」为目标，保留 CLI、本机 HTTP/SSE、知识导入和评测四个入口。

## 1. 参考实现与本地差距

页码为桌面教程的 **PDF 物理页**。pigo 对照版本为 `91f94e0`。Pi 原型 HEAD 核对为 `d476013`，对照其 TypeScript 仓库中实际驱动循环的 `packages/agent`。

| 教程与上游设计 | 本地现状 | 采用的决定 |
| --- | --- | --- |
| 第 1 章 pp.15–26，入口分派、环境装配、每次运行配置分开 | CLI 的 `main` 已薄，复杂度在 `runWithInput`。它同时校验参数、开资源、装工具、续会话和输出。HTTP 入口也构造 Provider 与工具表 | 将进程级资源和单次运行输入分开，复用装配函数。当前 CLI 必须提供 `-p`，TTY 只用于审批。将来接 REPL 时复用同一配置，本次维持现有入口行为。[pigo 入口](https://github.com/smallnest/pigo/blob/91f94e0/cmd/pigo/main.go) |
| 第 2 章 pp.27–46，消息、内容、事件分别按标签还原具体类型 | `internal/llm.Message` 同时承载协议、领域与存储格式。`tools.Registry.Definitions` 直接构造 OpenAI 的 function 外壳 | 新建只依赖标准库的 `agentcore`。先实现已有的文本与工具调用。系统提示单独传递，协议外壳留给 Provider。[消息](https://github.com/smallnest/pigo/blob/91f94e0/internal/agentcore/message.go) · [内容块](https://github.com/smallnest/pigo/blob/91f94e0/internal/agentcore/content.go) |
| 第 3 章 pp.47–64，工具批次完成后接收 steering，内层自然收敛后才读取 follow-up | `Runner.Run` 只有一个按模型调用次数计数的循环。普通工具失败已能回填，但缺结构化错误标记；模型失败同时返回 Result 和同义 error | 分离两种消费时机，所有模型调用共用轮数和时间预算。异常终止流保留部分文本，禁止执行其中的调用。[pigo 循环](https://github.com/smallnest/pigo/blob/91f94e0/internal/runtime/loop.go) · [Pi 原型循环](https://github.com/badlogic/pi-mono/blob/d4760131efe0740b9b7f7ad1f126734b96a011c0/packages/agent/src/agent-loop.ts) |
| 第 4、5、8 章 pp.65–112、139–150，协议解码、工具准备、授权与执行各有边界 | Runner 同时了解 SSE 收尾、注册表、审批暂停计时与会话写入。当前只在审批前探测 JSON 对象，工具字段多在 Run 内校验 | 保留现有 OpenAI 兼容传输与串行工具顺序。工具先解析参数，再对同一操作逐次审批。沿用项目已有权限模型。[pigo 工具执行](https://github.com/smallnest/pigo/blob/91f94e0/internal/agenttool/tool_executor.go) · [Pi 钩子契约](https://github.com/badlogic/pi-mono/blob/d4760131efe0740b9b7f7ad1f126734b96a011c0/packages/agent/src/types.ts) |
| 第 6、7 章 pp.113–138，上下文切点保护调用与结果，持久化保存可恢复的边界 | `buildInput` 已按完整 Turn 裁剪；CLI 按成功轮次写 SQLite，HTTP 则按执行过程记账 | 把已有裁剪挂到每次请求的 Prepare。持久化维持两种提交粒度；摘要模型、JSONL 会话、插件与子 Agent 均留待独立需求。 |

基线 `go list ./...` 通过，当前 Go 包没有导入环。需要修正的是依赖方向和跨包数据所有权。现有行为依据包括 `docs/spec/coding-agent-spec.md`、README、`internal/agent/core/runner.go`、`internal/session/hooks.go` 和两套 SQLite 实现。

## 2. 目标目录与依赖

```text
cmd/
  pi-agent/             main、flag、dispatch、终端输入输出与逐次审批
  agent/                本机 HTTP 启停、监听、数据库所有权
  knowledgeimport/      显式导入索引
  rageval/              检索评测
configs/                环境变量、YAML 和配置校验
internal/
  agentcore/            消息、内容块、事件、请求、工具与钩子签名
  runtime/              两层循环、预算、上下文裁剪、串行工具执行
  provider/openai/      HTTP/SSE、分片聚合、协议 DTO 和停止原因转换
  tools/workspace/      文件与命令的参数、约束与执行
  tools/ops/            知识与运维工具的模型可见定义
  tools/prometheus/     只读查询客户端
  tools/rabbitmq/       只读查询客户端
  app/                  共享装配、配置到实例的转换、资源关闭
  clisession/           CLI 完整轮次读写和乐观版本控制
  session/              HTTP 会话、活动运行、审批、恢复及 RunStore 契约
  store/                HTTP SQLite 事务及进程锁
  api/agent/            HTTP 路由、公共 DTO、SSE 投影
  knowledge/            现有导入、检索、重排和评测子包
```

箭头表示 import。CLI → app、runtime、clisession；HTTP 命令 → app、api/agent、session、store；api/agent 和 store → session；session → runtime → agentcore。app → configs、runtime、Provider 与具体工具；Provider、clisession、工作区工具 → agentcore。ops 可调用查询客户端与知识接口。导入和评测命令共用 app 中所需的知识配置转换。runtime 不导入 app、工具实现、存储或 HTTP。agentcore 不读取环境、不启动 goroutine、不依赖项目包。依赖由命令入口装配，按关闭顺序释放 SQLite、工作区根句柄和 RAG 资源；中途装配失败也释放已打开资源。

## 3. 核心契约

以下是设计签名，类型归属比文件名更重要。封闭集合使用包内 marker，开放能力使用函数或普通结构体。

```go
type Message interface { isMessage() }
type Block interface { isBlock() }
type Event interface { isEvent() }

type StreamFunc func(context.Context, Request, func(string)) AssistantMessage
type EventSink func(context.Context, Event) error
type ExecuteFunc func(context.Context) (string, error)
type Tool struct {
    Definition ToolDefinition
    RequiresApproval bool
    Prepare func(json.RawMessage) (ExecuteFunc, error)
}
type Hooks struct {
    Prepare func(context.Context, Input) (Request, error)
    Before  func(context.Context, ToolCall, Tool) (Decision, error)
    After   func(context.Context, ToolCall, ToolResultMessage) error
}
```

| 类型 | 内容及不变量 |
| --- | --- |
| Message | `UserMessage{Text}`、`AssistantMessage{Content []Block, StopReason, ErrorMessage, Usage}`、`ToolResultMessage{CallID, Name, Text, IsError, Status}`。Result 与调用按出现次序和 ID 配对。StopReason 描述模型，Status 描述工具或运行，各自独立。 |
| Block | `Text{Text}`、`ToolCall{ID, Name, Arguments string}`。保留模型给出的原始参数字符串，连无效 JSON 都可进入失败回填；仅在 Prepare 解析。工具名和 ID 缺失属于协议错误。 |
| JSON | 核心编码器从具体类型生成固定标签。消息用 `role=user/assistant/toolResult`，块用 `type=text/toolCall`，事件用 `type`。逐层读取 `json.RawMessage` 再 switch。缺标签、未知标签、null 成员、角色不允许的块报含数组位置的错误。未知附加字段容许演进。外部协议与旧数据库各有边界转换。 |
| Input / Request | Input 保留系统提示、完整历史轮次、当前消息、工具声明与预算。Prepare 生成只读 Request，含本轮选中的消息、系统提示、声明及最大输出。ToolDefinition 只有名称、描述、参数 schema。请求快照不修改原历史。 |
| StreamFunc | 每次请求同步推送文本增量，最终返回唯一 AssistantMessage。若 Emit 增量失败，调用方保留首个接收错误并取消本次流，结束时优先返回该错误。协议建连失败、非成功状态、流中失败统一生成 error 终态；取消生成 aborted。增量只供展示，完整工具调用只来自最终消息。适配器负责关闭响应体及检查结束标志。 |
| Event / EventSink | 最小变体为 RunStarted、TurnStarted、TextDelta、MessageEnded、ToolStarted、ToolEnded、TurnEnded、RunEnded。每个变体仅含所需载荷。同步有序交付，运行结束携带 Result；HTTP 在边界映射既有 SSE 事件和订阅缓冲策略。审批请求仍由会话服务发出。 |
| RunConfig / Run | `runtime.Run(ctx, cfg) (Result, error)`。cfg 包含初始 Input、Stream、启动时冻结的工具索引、Hooks、Emit、MaxRounds、Budget，以及可选 `Steering/FollowUp func() []UserMessage`。Result 含状态、原因和本次新增消息（含初始输入，排除旧历史）；CLI 不再额外 prepend 用户消息。普通终态由调用者查看 Status，基础设施失败用 error。 |

**装配。** `setupAgentEnv` 按显式配置创建可复用 Provider、已验证且排序稳定的工具清单和资源关闭函数。CLI 打开工作区；HTTP 仅装配原有只读业务工具。`newRunConfig` 将这些值与本次模型选择、历史、权限钩子和输出目标组合。参数错误仍返回 CLI 退出码 2，正常结束为 0，运行或保存失败为 1。HTTP 保留具名模型配置、回环监听、单会话单活动运行约束。可选钩子的缺省行为在装配时确定；注册副作用工具必须有审批门控。

## 4. 状态机、门控与持久化

1. 发出 RunStarted，注入用户消息。每次模型调用前检查 ctx、剩余时间与总轮数，Prepare 按完整历史轮次裁剪，预留当前输入、工具定义、输出和安全余量。必要输入本身超限即结束；原始历史仍可查询。
2. 内层每轮只收一个助手终态。正常文本进入完成路径，工具请求依次 Prepare → Before → Execute → After → 回填。Before 的 Decision 为允许或拒绝，error 表示审批流程故障。Prepare 解析字段、必填项与取值范围，返回捕获已校验参数的执行函数。Before 展示相同的固定参数，执行时仍检查易变化的文件版本、排他创建和取消状态。
3. 完成本批全部回填后消费一次 steering，按 FIFO 注入下一轮。自然结束且没有 steering 时，外层消费一次 follow-up，有消息就继续。两个队列均为非阻塞取走，空队列立即返回。当前产品入口缺少运行中输入时使用空源。HTTP 的并发提交继续遵循原有冲突语义。整个 run 共用预算，审批等待仅暂停执行计时，父 context 仍可取消。
4. 各退出分支汇入唯一收尾点。已开始的 turn 有相应 TurnEnded，最后一次尝试发出 RunEnded；事件接收器或关键事务故障直接报告调用者，禁止启动下一轮。呈现端与持久化端可独立处理断连。

| 边界 | 数据与后续动作 |
| --- | --- |
| 未知工具、参数错误、拒绝、已知执行失败 | 对应 call 产生一条 IsError=true 的工具结果。拒绝和校验失败执行次数为零，可继续模型轮次。Prepare 失败尚无执行记录，直接存配对消息。 |
| 建流失败、提前 EOF、过滤、长度截断、停止原因与调用不一致 | 助手终态记录原因及已有文本，运行 failed；截断保留 length 原因。部分调用一律不执行。沿用当前截断即停止策略。 |
| 取消、超时、达到轮数 | 保留 canceled / timeout / max_rounds；模型阶段可附 aborted 助手消息。没有产生模型输出时仅记录运行终态。 |
| 写操作启动后结果不确定 | 工具标记 unknown，停止本批后续操作，禁止自动重放。取消或超时同时保留触发原因与工具 unknown；按既有 HTTP 状态映射输出。 |
| 落盘失败 | 助手消息保存失败则工具尚未执行；工具已产生副作用、结果事务失败则报告持久化错误及可能的外部影响，保留执行记录供恢复。草稿保存错误附加到诊断。 |

**提交点。** HTTP 保持 StartRun 原子保存初始用户消息。Before 创建或认领执行记录；After 在原事务内完成执行记录和工具消息，包括已登记的拒绝。MessageEnded 对同一结果仅作通知；无执行记录的校验失败由消息路径写一次。新增 steering/follow-up 仅由其输入路径提交一次。完整助手消息在第一个工具执行前落盘。失败助手文本按草稿处理，排除在 CompletedHistory 外。关键写入使用独立且限时的持久化 context。CLI 仍仅在成功时以版本条件追加整轮，追加冲突报告失败且不重复执行任何工具。

**兼容。** 本轮不改 SQLite 表结构。CLI 存储适配器继续读写旧数组格式（字符串 content、tool_calls、tool_call_id），用可选字段携带新终态和工具错误信息，旧程序可忽略。旧记录缺少 IsError 时视作历史标记未知，保留原文本，不按中文前缀猜测；映射回领域布尔字段用零值，回放不得据此推断操作成功。HTTP 由已有执行状态恢复可知的错误标记，其余保留原文；公共 JSON、状态码、SSE 名称与字段不改。只有整轮调用与结果配对完整的历史才用于下次请求。历史异常应定位到对应记录，禁止静默丢弃。

## 5. 删除与迁移清单

| 现有位置 | 替代及删除条件 |
| --- | --- |
| `internal/llm/provider.go` 的跨层 Message、Request、Response、FunctionDef | 调用方切为 agentcore，OpenAI wire DTO 收入 provider/openai，旧库格式由边界 DTO 读写。完成双向兼容验证后移除旧类型。 |
| `internal/tools/registry.go` 的 Register/Get/Names/List/Definitions 链 | 启动时一次校验名称、重复、schema 和可执行性，建立稳定声明切片与只读索引。取消运行时注册、锁及每次请求重建 OpenAI 定义。 |
| `internal/agent/core/runner.go` 的 messageHooks 类型断言、重复退出路径、callModel | 用显式钩子与事件、单一收尾点及 StreamFunc 替代。迁入 runtime 后删除原包，保留时间预算暂停和工具结果未知语义。 |
| `cmd/pi-agent/main.go`、`cmd/agent/main.go` 的重复装配，以及 `cmd/internal/{toolcfg,knowledgecfg}` | 共享部分迁至 app；CLI 审批、HTTP 启停留入口侧。更新知识导入与评测调用后删除旧胶水目录。 |
| `internal/session/sqlite.go` 中 CLI 的 Store 与 HTTP session 同包 | 移入 clisession，原有 CLI SQLite 测试同行。HTTP RunStore、事务和锁继续独立。 |
| 工作区、RAG、Prometheus、RabbitMQ、已有关键测试 | 保留具体能力与已有资源限制，仅迁工具定义和参数准备。确认引用归零后删过渡适配器，同步 Makefile、CI 中的旧包路径。 |

## 6. 实施顺序与验收

每阶段开始先重读表中教程章节、对应 pigo 源文件和 Pi 的 types/agent-loop，再核对本地调用方。一次只切换一个可验证边界。

| 阶段 | 交付与复读位置 | 必过场景 |
| --- | --- | --- |
| 1 契约 | 第 2、7 章；agentcore/message、content、events；Pi types。建立叶子包和旧格式转换 | 嵌套消息、事件往返；未知标签、错误角色、损坏数组定位；旧 SQLite 成功轮次含多个工具调用可续接，新轮次可由旧格式读出。 |
| 2 Provider | 第 3、4 章；pigo provider 与流式回复；Pi StreamFn。复用现有 HTTP/SSE 解码 | httptest 输出交错的工具参数分片，按原索引组装；流中断、length、建流失败、取消各产生一个终态，部分参数执行次数为零。 |
| 3 工具与循环 | 第 3、5、8 章；runtime/loop、agenttool/tool_executor；Pi runLoop。先迁工具，再切换运行入口 | 正常工具后再回复；非法字段、null、额外 JSON、拒绝都不执行；每个调用仅回填一次；unknown 中止批次；steering 先于 follow-up，预算跨外层有效；取消审批后零执行，RunEnded 一次。 |
| 4 上下文与会话 | 第 6、7 章；pigo compaction、session；Pi 上下文钩子。迁移现有裁剪和事务提交点 | 保留完整最近轮次，必要输入超预算时零请求；真实临时 SQLite 验证旧会话续接、CLI 版本冲突、HTTP 双重认领、结果事务失败、草稿隔离、中断恢复。 |
| 5 入口与清理 | 第 1、8 章；pigo cmd/pigo 与运行装配；Pi coding-agent 入口。统一配置后移除已迁移文件 | 保留现有 CLI、HTTP 集成测试；本地 SSE 替身 + 临时工作区验证只读、逐次审批、精确编辑和真实子进程；HTTP 工具清单不能出现 CLI 写工具；四个命令均可构建。 |

**完成标准。** 每阶段运行受影响包测试；最终执行 `go test ./... -count=1`、更新路径后的 `make test-race`、`go vet ./...`、`make build`。用 `go list -deps ./internal/agentcore` 验证只有标准库依赖，用 `go list -deps ./internal/runtime` 检查没有 Provider、业务工具、存储或 API。复用现有测试覆盖，无需为转发函数和 getter 单独建测。真实模型与外部 RAG/监控服务的联调结果单独记录。

**回退。** 当前仅新增根目录 SPEC.md，可单独移除；工作区已有的 .gitignore 修改独立保留。实现阶段保留每阶段独立差异，依次逆序撤销本次差异；有后续改动时逐块核对。涉及历史读写前先用 SQLite 在线备份生成一致副本，拿副本演练新旧程序读取、追加和回退。还原旧快照会丢失快照后的写入，已执行的文件和命令副作用需独立核对。当前尚未演练实现阶段回退。
