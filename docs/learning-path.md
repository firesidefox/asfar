# Asfar 实现分析与学习路径

> 基于 v0.7.2 源码探索与 `website-docs/` 官方文档整理。
> 配套架构图见 `docs/architecture-diagrams.md`。

---

## 第一部分：实现分析

### 一、项目定位

**Asfar**（基于腾讯开源 WeKnora，MIT 协议）是一个企业级 LLM 知识框架 monorepo，三大核心能力：

1. **RAG 快速问答** —— 文档入库 → 检索 → 生成
2. **ReAct Agent** —— 自主编排知识检索、MCP 工具、Web 搜索的多步推理
3. **Wiki 模式** —— Agent 把原始文档蒸馏成自维护、互链的 Markdown 知识库 + 知识图谱

外围还有：多数据源同步（飞书/Notion/语雀/RSS）、10+ IM 渠道接入、网站嵌入组件、
多工作区 RBAC、CLI/小程序/桌面端/Chrome 扩展等客户端。

### 二、总体架构：三进程 + 两基础设施

```
浏览器/小程序/CLI/MCP客户端/IM
        │ HTTP + SSE
   frontend (NGINX + Vue3 SPA, :80) ──反代 /api──► app (Go 主服务, :8080)
                                                      │ gRPC :50051
                                                 docreader (Python 解析微服务)
   app ──► postgres (ParadeDB: 业务数据 + BM25 + pgvector 三合一)
   app ──► redis (Asynq 任务队列 / SSE 流管理 / PubSub / 限流 / 并发闸门)
   app ──► 可选: neo4j / qdrant / milvus / weaviate / doris / minio / searxng / langfuse
   app ──► sandbox 容器 (docker run, Agent Skills 代码执行隔离)
```

**关键设计决策**：

- 默认用 **ParadeDB**（PG 发行版）一个库同时承担关系数据、BM25 全文、pgvector 向量
  —— 默认部署不需要独立向量库
- **Asynq worker 与 HTTP server 同进程**，任务处理函数复用同一套 Service
- **Lite 模式**：`REDIS_ADDR` 为空时 Asynq 退化为进程内 `SyncTaskExecutor`，
  SQLite + sqlite-vec，前端静态资源内嵌 Go 二进制 —— 一个环境变量切换整套运行形态
- 向量库/存储后端通过 `vector_stores` 表**运行时动态装配**
  （`internal/container/engine_factory.go`），而非启动期静态绑定

**技术栈**：Go 1.26 + Gin + GORM + uber/dig（DI）+ Asynq + gRPC；
Python（docreader，grpcio + 25+ 解析器）；Vue 3.5 + Vite 7 + TDesign + Pinia（前端）；
Wails v2（桌面端）。

### 三、核心子系统实现

#### 1. Go 后端分层（`internal/`）

经典四层 **Handler → Service → Repository → DB**，全部经 `internal/types/interfaces/`
接口解耦，由 dig 容器装配：

| 层 | 位置 | 规模 |
|---|---|---|
| Router/Middleware | `internal/router/`、`internal/middleware/` | 30 个 `RegisterXxxRoutes` + RBAC 守卫矩阵 |
| Handler | `internal/handler/` | 40+，只解析 DTO、调 Service |
| Service | `internal/application/service/` | 160+ 文件，业务编排核心 |
| Repository | `internal/application/repository/` | 60 文件，GORM；检索引擎仓储按引擎分包 `repository/retriever/{postgres,elasticsearch,qdrant,milvus,weaviate,doris,opensearch,tencentvectordb,sqlite,neo4j}` |
| Agent 引擎 | `internal/agent/` | `think.go / act.go / observe.go / finalize.go` + tools/skills/memory/approval |
| 基础设施 | `internal/infrastructure/`（docparser gRPC 客户端）、`internal/models/`（chat/embedding/rerank 适配）、`internal/stream/`、`internal/im/`、`internal/mcp/`、`internal/sandbox/` | 外部系统适配 |

**启动流程**（`cmd/server/main.go` 仅 3 个逻辑文件）：
`BuildContainer`（九阶段 DI 装配，`must()` 失败即 panic）→ best-effort 引导钩子 →
端口重试监听 → **两段式优雅退出**（第一个信号关 listener + Shutdown 排空，
第二个信号强制 Close）。

**RBAC 是路由装配的一等公民**：`router/rbac.go` 的守卫分角色
（viewer/contributor/admin/owner）、所有权（`OwnedKBOrAdmin()`）、
KB 三层访问解析（自有/组织共享/共享 Agent）；API Key 策略与角色正交，
未注册策略的路由对 API Key **fail-closed 拒绝**，
启动时自检策略与路由是否漂移（漂移即 panic）。

#### 2. 文档入库管线（异步、状态机驱动）

HTTP Handler 只落库 + 入队，重活全在 Asynq worker
（**6 个硬隔离 worker 池**：core / postprocess / enrichment / maintenance /
shared 弹性池 / wiki 专用池，19 类任务）：

```
POST /knowledge-bases/:id/knowledge/file
 → MD5 去重 → FileService.SaveFile（9 种存储后端）→ Knowledge(pending) → Enqueue
 → Worker: docreader 解析(gRPC, 统一产物=Markdown+图片字节)
        → ImageResolver 图片提取/转存/URL 重写
        → Go 侧分块（chunker，支持父子分块：子块进索引、父块只入库供回捞）
        → CreateChunks 写库 → BatchIndex（Embedding + 向量/BM25 索引）
        → EnableStatus=enabled（此刻已可检索，不等富化）
        → 扇出富化子任务：摘要 / 问题生成(每20块一批) / 图谱抽取(每块) / Wiki / 图片多模态(每图)
        → SetFinalizing(原子计数) → 每个子任务完成 FinalizeSubtask 递减 → 归零即 completed
```

亮点：**7 态状态机** + Span Tracker 逐阶段进度树（前端解析时间线）+
**Housekeeping 自愈**（5 分钟一轮，用「updated_at + span 心跳 + 队列检查」
三重判据回收僵尸任务）+ 索引失败补偿回滚（不留半成品）。

#### 3. RAG 问答管线（事件驱动插件流水线）

`internal/application/service/chat_pipeline/` 是全项目最精华的设计 ——
每个阶段是实现 `Plugin` 接口的插件，注册到 `EventManager`，
**责任链嵌套闭包**（先注册在外层，可 `next()` 前置或后置处理），
按请求特征**动态组装**事件序列：

```
LOAD_HISTORY → QUERY_UNDERSTAND(LLM改写+意图分类+实体抽取)
→ CHUNK_SEARCH_PARALLEL(chunk检索 ∥ Neo4j图谱 ∥ Web搜索, 召回不足本地查询扩展)
→ CHUNK_RERANK(passage清洗 → rerank模型 → 复合打分 0.6模型+0.3基础+0.1来源
              → FAQ加权 → MMR多样性 → Wiki×1.3后置boost)
→ WEB_FETCH(只为进上下文的高分网页抓全文)
→ CHUNK_MERGE(八步融合: 去重/历史引用注入/父子块解析/顺序合并/FAQ填充/邻居扩展)
→ FILTER_TOP_K(确定性排序截断) → [DATA_ANALYSIS(DuckDB)]
→ INTO_CHAT_MESSAGE(上下文模板渲染) → CHAT_COMPLETION_STREAM
```

跨库检索汇聚在 `knowledgebase_search*.go`：按 embedding 模型分组
（查询向量只算一次）→ storeGroup 分组 → errgroup 并发 fan-out →
**加权 RRF 融合**（对分数尺度免疫）→ FAQ 迭代扩召回。

**流式输出解耦**：生成结果不直接写 HTTP 响应，而是
EventBus → AgentStreamHandler → **StreamManager（内存/Redis 双实现，
append-only 事件流 + offset 拉取）** → SSE 100ms 轮询。
天然支持**断线续传**（`continue-stream` 从 offset 0 重放）、
用户停止（stop 事件跨节点传递）、多副本部署。

**引用机制**：`llmreference.Registry` 给来源分配低熵别名（`cN`/`wN`），
内部 ID 不进模型上下文，模型输出 `ref` 标签流式展开为前端角标；
`llmresource` 同理把 `minio://` 等高熵句柄编码为 `res://0001` 防模型篡改 URL。

#### 4. Agent 引擎（`internal/agent/`）

ReAct 循环拆为 `think.go → act.go → observe.go → finalize.go`，
配 tools/（内置工具 + MCP 工具 + Web 搜索 + DuckDB 数据分析）、
skills/（沙箱执行的 Agent Skills）、memory/、approval/（危险 MCP 工具人工审批闸门）、
token/。Wiki 模式也构建在此之上（`prompts_wiki.go`）。

#### 5. docreader（Python gRPC 解析微服务）

`docreader/main.py` 为 gRPC 服务端，`parser/` 下 25+ 解析器
（pdf/docx/doc/excel/pptx/epub/html/mhtml/图片/网页/xmind…），
责任链模式（`chain_parser.py`）+ 注册表（`registry.py`）；
可选挂载 markitdown、OpenDataLoader（Java 版面分析）引擎，
Go 侧通过 `ListEngines` **自发现远程引擎**。
大文件走流式 `ReadStream`（首帧 meta + 每图一帧），支持 TLS/mTLS + Token。
产物统一为 `Markdown + ImageRefs`。
Go 侧另有 simple（原生）和 anydoc（Rust cgo）引擎可绕过 docreader。

#### 6. 客户端生态

- **frontend/**：Vue3 SPA，双入口（主站 + `embed.html` 第三方嵌入），
  `api/` 按域拆分，SSE 用 `@microsoft/fetch-event-source`，
  Markdown 渲染链 marked+KaTeX+mermaid+DOMPurify，含 Wails 桥接层
- **cli/**：Go + cobra，agent-first 设计（默认 JSON 信封、
  `weknora mcp serve` 自身可作为 MCP server）
- **mcp-server/**：Python 独立 PyPI 包 `tencent-weknora-mcp`，
  29 个工具，stdio/SSE/HTTP 三传输
- **miniprogram/**：原生微信小程序（客户端手写 SSE 解析）
- **client/**：Go SDK；**部署**：docker-compose（profile 按需启用可选组件）/
  Helm / Lite 单二进制 + systemd / macOS .app

### 四、值得学习的设计亮点

1. **事件驱动插件管线**（chat_pipeline）：动态组装 + 责任链 + 前置/后置处理，
   RAG 各阶段可独立替换
2. **状态机 + 原子计数器收敛**（parse_status 7 态 + `pending_subtasks_count` +
   `context.WithoutCancel` 脱离上下文递减）
3. **生成与传输解耦**（StreamManager append-only + offset 重放 → 断线续传/多副本）
4. **接口 + DI 条件装配**（Redis 有无切换整套执行形态；
   同一 `TaskEnqueuer` 接口两种实现）
5. **低熵别名注册表**（llmreference/llmresource，解决"内部 ID 泄漏进上下文"和
   "模型篡改 URL"两类真实问题）
6. **fail-closed 安全默认**（API Key 未注册即拒绝、启动期策略-路由一致性自检 panic、
   SSRF 三重防线、AES-256-GCM 静态加密）
7. **worker 池治理**（保障容量 + shared 弹性借用 + wiki 硬隔离防饿死）
8. **检索质量工程细节**：rerank 前的 passage 清洗（保留代码/公式正文只脱围栏）、
   复合打分、MMR 去冗、父子分块回捞、加权 RRF

---

## 第二部分：学习路径（建议 4~6 周）

项目自带文档质量极高（`website-docs/` 六章 ~50 页，覆盖 ~360 个 API），
**先读文档建立地图，再进代码验证**，效率最高。

### 阶段 0：跑起来（0.5~1 天）

1. `cp .env.example .env && docker compose pull && docker compose up -d`，
   访问 http://localhost
2. 上传一份 PDF → 观察解析进度时间线 → 建会话提问 → 看引用角标
3. 读 `website-docs/01-getting-started/`（4 篇）
4. 开发模式：`make dev-start` / `make dev-app` / `make dev-frontend`
   （见 `docs/开发指南.md`）

### 阶段 1：架构地图 + 启动链路（2~3 天）

1. 精读 `website-docs/02-architecture/01-overview.md`
   （系统组成、进程通信、目录导览）
2. 顺启动链路读代码：`cmd/server/main.go` → `internal/container/container.go`
   （九阶段装配，重点看第⑥步 Redis 条件分支）→ `internal/router/router.go`
   （装配顺序即安全语义）→ `internal/router/rbac.go`
3. 读 `02-backend-design.md` 对照源码验证分层与中间件清单
4. **练习**：画出 dig 容器中一个 Service 从 Provide 到被 Handler 使用的完整依赖链

### 阶段 2：文档入库管线（3~5 天）—— 理解"知识怎么进来"

1. 读 `02-architecture/03-document-pipeline.md` + `05-async-tasks.md`
2. 顺代码走一遍：`internal/handler/knowledge.go` → `service/knowledge_create.go`
   → `service/knowledge_process.go`（五阶段）→ `service/knowledge_post_process.go`
   （富化编排）
3. 分块机制：`internal/infrastructure/chunker/` + `docs/CHUNKING.md`
   （父子分块是重点）
4. Python 侧：`docreader/main.py` → `docreader/proto/docreader.proto` →
   挑 2~3 个 parser（pdf/docx/web）看责任链如何组装
5. 索引写入：`repository/retriever/postgres/`（pgvector + BM25）
6. **练习**：上传文档后用 SQL 观察 `knowledge`/`chunk` 表的状态流转；
   或给 docreader 加一个玩具格式解析器

### 阶段 3：RAG 问答管线（4~6 天）—— 全项目精华

1. 精读 `02-architecture/04-rag-pipeline.md`
   （配合源码，这篇文档精确到每个插件的行为）
2. 插件框架：`chat_pipeline/chat_pipeline.go`（Plugin 接口 + 责任链）→
   `session_knowledge_qa.go`（PipelineBuilder 动态组装 + KnowledgeQAByEvent 编排）
3. 逐插件读：`search.go` → `search_parallel.go` → `rerank.go`
   （720 行，检索质量工程浓缩）→ `merge.go`（八步融合）→
   `into_chat_message.go` → `chat_completion_stream.go`
4. 跨库检索：`knowledgebase_search*.go` 四个文件
   （归一化/storeGroup/fanout/RRF 融合）
5. 流式机制：`internal/stream/`（memory vs redis 实现）+
   `handler/session/qa.go`（SSE 装配、续传、停止）
6. Prompt 模板：`config/prompt_templates/` 与 `03-features/06-models.md`
7. **练习**：开 `LLM_DEBUG_LOG=true`，提问一次，从日志还原整条管线每阶段的输入输出；
   或写一个自己的 Plugin 挂进 EventManager

### 阶段 4：Agent 引擎与扩展生态（3~5 天）

1. `03-features/07-agent.md` → `internal/agent/think.go / act.go / observe.go /
   finalize.go`（ReAct 循环）
2. 工具系统：`internal/agent/tools/`、MCP 接入 `internal/mcp/`
   （含 OAuth、审批闸门 `agent/approval/`）
3. Skills 沙箱：`docs/agent-skills.md`、`docs/sandbox-protocol.md`、`internal/sandbox/`
4. Wiki 模式：`03-features/14-wiki.md` + `service/wiki_ingest*.go` +
   `agent/prompts_wiki.go`
5. 引用机制深读：`internal/llmreference/`、`internal/llmresource/`
   （小而精，各几百行）
6. **练习**：跑通 `mcp-server/`（29 个工具），用 Claude Desktop 连上自己的部署

### 阶段 5：前端（2~3 天，前端向可加深）

1. `05-clients/01-frontend.md` → `frontend/src/api/`（按域拆分）→
   `composables/useChatStreamHandler`（SSE 消费与事件分发）
2. 聊天视图 `views/chat/` + Markdown 渲染链 + 引用角标组件
3. embed 双入口：`embed.html` + `views/embed/`
4. **练习**：`make dev-frontend` 改一个组件热重载验证

### 阶段 6：专题深挖（按兴趣选修）

| 专题 | 入口 |
|---|---|
| 多检索引擎适配 | `repository/retriever/*` + `container/engine_factory.go` + `docs/使用其他向量数据库.md` |
| RBAC/多租户/安全 | `03-features/01-tenant-auth.md`、`docs/RBAC说明.md`、`middleware/auth.go` |
| 知识图谱 GraphRAG | `03-features/09-knowledge-graph.md`、`docs/KnowledgeGraph.md`、neo4j retriever |
| 可观测性 | `03-features/16-observability.md`、`internal/tracing/langfuse/` |
| IM 渠道接入 | `03-features/12-im-integration.md`、`internal/im/`、`docs/IM集成开发文档.md` |
| 数据源同步 | `03-features/10-datasource.md`、`internal/datasource/` |
| Lite/桌面端 | `06-development/`、`Makefile` 的 build-lite/package-mac-app、`cmd/desktop` |
| 效果评测 | `03-features/15-evaluation.md`、`dataset/`（BLEU/ROUGE/召回命中率 E2E） |

### 学习心法

- **以两条主链路为纲**（入库管线、问答管线），其余子系统都是挂在链路上的可插拔件；
  抓住 `ChatManage`（问答状态对象）和 `Knowledge.ParseStatus`（入库状态机）
  两个"贯穿性数据结构"，代码就不会迷路
- 文档 → 源码 → 实验（日志/SQL/断点）三步循环，每个阶段配一个动手练习
- 按目标裁剪：
  - **自己搭 RAG 系统** → 重点阶段 2 + 3
  - **学 Go 工程化** → 重点阶段 1 + 4（DI、分层、错误信封、优雅退出、fail-closed 安全）
  - **Agent 方向** → 重点阶段 4 + `03-features/07、08、14`
