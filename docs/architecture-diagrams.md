# WeKnora 架构图解

> 基于 v0.7.2 源码与 `website-docs/02-architecture/` 官方文档核对整理。
> 图 1 对应《总体架构》，图 3 对应《文档入库流程》，图 4 对应《检索问答全流程》。
> 官方手绘总图见 `docs/images/architecture.png`（README 首屏）。

---

## 1. 总体系统架构（部署视图）

三进程核心（app / frontend / docreader）+ 两基础设施（PostgreSQL / Redis），
其余组件通过 Docker Compose profile 按需启用。

```mermaid
flowchart TB
    subgraph Clients["🖥️ 客户端层"]
        Browser["浏览器<br/>Vue3 SPA"]
        Mini["微信小程序<br/>miniprogram/"]
        CLI["CLI / Go SDK<br/>cli/ · client/"]
        MCPC["MCP 客户端<br/>mcp-server/ (Python, 29 tools)"]
        IM["IM 平台<br/>微信/企微/飞书/钉钉/Slack/TG/QQ..."]
        Embed["第三方网站<br/>Embed Widget"]
    end

    subgraph Core["⚙️ 核心服务（Docker Compose 默认）"]
        FE["frontend :80<br/>NGINX + 静态资源<br/>反代 /api"]
        subgraph APP["app :8080（Go 单进程多角色）"]
            GIN["Gin REST + SSE<br/>handler → service → repository"]
            AGENT["Agent 引擎<br/>internal/agent (ReAct)"]
            WORKER["Asynq Worker ×6 池<br/>core/postprocess/enrichment<br/>maintenance/shared/wiki"]
            PIPE["chat_pipeline<br/>事件驱动插件管线"]
        end
        DR["docreader :50051<br/>Python gRPC 解析微服务<br/>25+ parser → Markdown+图片"]
        PG[("PostgreSQL (ParadeDB)<br/>业务数据 + BM25 + pgvector")]
        RD[("Redis 7<br/>Asynq broker / SSE流管理<br/>PubSub / 限流 / 并发闸门")]
        SBX["sandbox 容器<br/>Agent Skills 隔离执行<br/>(docker run 按需)"]
    end

    subgraph Optional["🧩 可选组件（compose profile）"]
        NEO[("neo4j<br/>GraphRAG")]
        VDB[("qdrant / milvus<br/>weaviate / doris / ES")]
        MINIO[("minio / S3 / COS<br/>OSS / TOS / OBS / KS3")]
        SX["searxng<br/>联网搜索"]
        LF["langfuse<br/>可观测栈"]
        ODL["odl-hybrid<br/>PDF 版面分析"]
    end

    EXT["☁️ 外部服务<br/>LLM API (18+ 提供商) / Embedding / Rerank / ASR / VLM"]

    Browser -->|"HTTP/SSE"| FE
    Mini & CLI & MCPC -->|"HTTP + X-API-Key"| APP
    IM -->|"webhook / 长连接 SDK"| APP
    Embed -->|"publish token + 限流"| APP
    FE -->|"/api"| APP

    GIN --> PIPE
    GIN --> AGENT
    APP <-->|"gRPC ReadStream<br/>TLS + Token"| DR
    APP -->|"GORM"| PG
    APP <-->|"RESP"| RD
    APP -->|"docker run"| SBX
    DR -.->|"共享卷 /tmp/docreader<br/>(解析产物图片)"| APP
    DR -.->|"HTTP :5002"| ODL

    APP -->|"Bolt"| NEO
    APP -->|"各引擎 SDK"| VDB
    APP -->|"S3 API"| MINIO
    APP -->|"HTTP + SSRF白名单"| SX
    APP -.->|"OTLP trace"| LF
    APP -->|"HTTPS"| EXT
```

**要点**

- 默认用 ParadeDB 一个库同时承担关系数据、BM25 全文、pgvector 向量，无需独立向量库
- app 与 docreader 通过共享卷 `docreader-tmp` 传递解析产物图片
- Lite 模式：无 Redis（Asynq 退化为进程内 `SyncTaskExecutor`）+ SQLite/sqlite-vec，单二进制运行

---

## 2. 后端逻辑分层（代码视图）

Handler → Service → Repository 四层，接口集中于 `internal/types/interfaces/`，
由 uber/dig 容器在启动期装配（`internal/container/container.go`）。

```mermaid
flowchart TB
    REQ["客户端请求"] --> MW["中间件链 internal/middleware<br/>CORS → RequestID → Logger → Recovery → ErrorHandler<br/>→ Auth(JWT/API Key/OIDC) → APIKeyGate(fail-closed) → RBAC守卫"]
    MW --> H["Handler 层 internal/handler (40+)<br/>只做 DTO 解析，不含业务逻辑"]
    H --> S["Service 层 internal/application/service (160+)<br/>知识库/会话/Agent/模型/Wiki/数据源/审计..."]

    S --> CP["chat_pipeline/<br/>15 个插件自注册 EventManager"]
    S --> AGE["internal/agent<br/>think → act → observe → finalize<br/>tools · skills · memory · approval"]
    S --> Q["TaskEnqueuer 接口"]
    Q -->|"有 Redis"| ASYNQ["Asynq Client → 6 worker 池"]
    Q -->|"Lite 模式"| SYNC["SyncTaskExecutor<br/>进程内 goroutine"]
    ASYNQ --> S

    S --> R["Repository 层 internal/application/repository (60)<br/>GORM 统一数据访问"]
    R --> DB[("PostgreSQL / SQLite")]
    R --> RET["retriever/ 多引擎仓储<br/>postgres · ES · qdrant · milvus<br/>weaviate · doris · opensearch<br/>tencentvectordb · sqlite · neo4j"]

    S --> INF["基础设施适配<br/>infrastructure/docparser(gRPC)<br/>models/(chat·embed·rerank·VLM·ASR)<br/>stream/ · mcp/ · im/ · sandbox/"]

    DI["internal/container (uber/dig)<br/>九阶段装配 · 接口绑定 · 条件分支<br/>EngineFactory: 按 vector_stores 表运行时建引擎"] -.->|"启动期装配一切"| H & S & R & INF
```

**要点**

- Asynq worker 与 HTTP server 同进程，任务处理函数复用同一套 Service
- Redis 有无是全仓库最重要的条件分支（container 装配第⑥步），决定运行形态
- API Key 策略与 RBAC 角色守卫正交；未注册策略的路由对 API Key fail-closed 拒绝，
  启动期自检策略与路由漂移（漂移即 panic）

---

## 3. 文档入库管线（写路径，异步状态机）

HTTP Handler 只落库 + 入队；解析、分块、向量化、富化全部由 worker 池消费完成。
状态机：`pending → processing → finalizing → completed`（另有 failed / cancelled / deleting）。

```mermaid
flowchart TD
    A["POST /knowledge-bases/:id/knowledge/file | url | manual"] --> B["MD5 去重 → FileService.SaveFile<br/>(local/minio/s3/cos/oss/tos/obs/ks3)"]
    B --> C["Knowledge 落库 parse_status=pending<br/>→ Asynq Enqueue document:process"]
    C -->|"HTTP 202 立即返回"| U["前端轮询/订阅进度"]

    C ==> W["Core Worker（knowledge_process.go 五阶段）"]
    W --> S1["① docreader 阶段<br/>gRPC 调 Python 解析 → Markdown + 图片字节<br/>引擎: builtin/simple/anydoc/mineru/paddleocr...<br/>ASR 转写音频 · ImageResolver 转存图片重写 URL"]
    S1 --> S2["② chunking 阶段<br/>Go chunker 分块（支持父子分块）<br/>子块进索引 · 父块只入库供回捞"]
    S2 --> S3["③ embedding 阶段<br/>BatchIndex: Embedding + 向量索引 + BM25<br/>失败→补偿回滚(删chunks+清索引)"]
    S3 --> EN["EnableStatus=enabled ✅ 此刻已可检索"]
    EN --> S4["④ multimodal 阶段<br/>每图一个任务: OCR + VLM Caption<br/>→ image_ocr / image_caption 子chunk 入索引"]
    S4 --> S5["⑤ postprocess 编排器<br/>SetFinalizing(原子写 pending_subtasks_count)"]

    S5 --> F1["摘要生成<br/>(summary 队列)"]
    S5 --> F2["问题生成<br/>每20块一批 (question 队列)"]
    S5 --> F3["图谱实体抽取<br/>每块一任务 → Neo4j (graph 队列)"]
    S5 --> F4["Wiki 页面生成<br/>防抖批量 (wiki 池硬隔离)"]

    F1 & F2 & F3 & F4 --> DEC["FinalizeSubtask 原子递减<br/>(WithoutCancel 脱离上下文)"]
    DEC -->|"计数归零"| DONE["parse_status=completed 🎉"]

    HK["Housekeeping 自愈 (5min/轮)<br/>updated_at + span心跳 + 队列检查 三重判据"] -.->|"回收僵尸任务→failed, 可 reparse(attempt+1)"| W
```

**源码索引**

| 环节 | 位置 |
|------|------|
| HTTP 入口 | `internal/handler/knowledge.go` |
| 创建与入队 | `internal/application/service/knowledge_create.go` |
| 主处理管线 | `internal/application/service/knowledge_process.go` |
| 富化编排 | `internal/application/service/knowledge_post_process.go` |
| 图片多模态 | `internal/application/service/image_multimodal.go` |
| 进度追踪 | `internal/application/service/knowledge_span_tracker.go` |
| 自愈 | `internal/application/service/knowledge_housekeeping.go` |
| Python 解析服务 | `docreader/main.py` · `docreader/parser/` · `docreader/proto/` |

---

## 4. RAG 问答管线 + 流式输出（读路径，事件驱动插件）

每个阶段是实现 `Plugin` 接口的插件，注册到 `EventManager`，责任链嵌套闭包串联；
`PipelineBuilder` 按请求特征动态组装事件序列。生成与传输经 StreamManager 解耦，
天然支持断线续传与多副本部署。

```mermaid
flowchart TD
    Q["POST /sessions/:id/knowledge-qa (SSE)"] --> SETUP["装配: 创建 user/assistant 消息<br/>每请求独立 EventBus · 订阅 AgentStreamHandler<br/>异步生成会话标题"]
    SETUP --> PB["PipelineBuilder 按请求特征动态组装事件序列"]

    PB --> P0["LOAD_HISTORY<br/>按 RequestID 配对多轮历史"]
    P0 --> P1["QUERY_UNDERSTAND<br/>LLM 改写 + 意图分类 + 图片描述<br/>(链内层: 图谱实体抽取)"]
    P1 -->|"greeting/chitchat"| P8
    P1 -->|"kb_search 等"| P2["CHUNK_SEARCH_PARALLEL"]

    subgraph P2X["并行检索"]
        P2a["chunk_search: 按 embedding 模型分组<br/>整库合并一次 HybridSearch<br/>召回不足→本地查询扩展(jieba)"]
        P2b["entity_search: Neo4j 图节点"]
        P2c["web_search: 搜索 Provider"]
    end
    P2 --> P2X --> DEDUP["去重 (ID + 内容签名)"]
    DEDUP --> P3["CHUNK_RERANK<br/>passage清洗 → rerank模型 → 阈值过滤/降级/top1兜底<br/>复合分 0.6模型+0.3基础+0.1来源 → FAQ boost<br/>→ MMR(λ=0.7) → WikiBoost ×1.3(后置)"]
    P3 --> P4["WEB_FETCH<br/>前N个网页抓全文"]
    P4 --> P5["CHUNK_MERGE 八步融合<br/>历史引用注入 · 父子块解析 · 顺序合并<br/>FAQ答案填充 · 短块邻居扩展 · 跨库近重删除"]
    P5 --> P6["FILTER_TOP_K 确定性排序截断"]
    P6 --> P7["DATA_ANALYSIS (可选)<br/>DuckDB + LLM 生成 SQL 分析表格"]
    P7 --> P8["INTO_CHAT_MESSAGE<br/>上下文模板渲染 + 引用别名注册 (cN/wN)"]
    P8 --> REF["references 事件先行推送"]
    REF --> P9["CHAT_COMPLETION_STREAM<br/>thinking/answer 双解码流<br/>(资源别名还原 + ref标签展开)"]

    P3 -.->|"ErrSearchNothing"| FB["Fallback: 固定文案 或 模型自由回答"]

    subgraph STREAM["流式输出（生成与传输解耦）"]
        EB["EventBus (每请求)"] --> ASH["AgentStreamHandler<br/>事件→StreamEvent + 累积答案落库"]
        ASH --> SM["StreamManager<br/>memory: map+RWMutex<br/>redis: List RPUSH/LRANGE+TTL"]
        SM --> SSE["SSE 100ms 轮询推送<br/>agent_query/thinking/answer/<br/>references/tool_call/complete..."]
    end
    P9 --> EB
    SSE --> C1["客户端"]
    SM -.->|"GET continue-stream<br/>offset 0 重放"| C2["断线续传 ✅"]
    SM -.->|"POST stop 事件<br/>跨节点传递"| C3["用户停止 ✅"]
```

**源码索引**

| 环节 | 位置 |
|------|------|
| SSE 装配 / 续传 / 停止 | `internal/handler/session/qa.go` · `stream.go` |
| Pipeline 编排 | `internal/application/service/session_knowledge_qa.go` |
| 插件框架与全部阶段插件 | `internal/application/service/chat_pipeline/` |
| 跨库混合检索 + RRF 融合 | `internal/application/service/knowledgebase_search*.go` |
| 流管理器 | `internal/stream/`（memory / redis 双实现） |
| 引用别名与展开 | `internal/llmreference/` · `internal/llmresource/` |
| Prompt 模板 | `config/prompt_templates/` |

---

## 5. 速记版（核心数据流）

```
        ┌──────────── 写路径（异步）────────────┐   ┌────────── 读路径（同步 SSE）──────────┐
上传 → 存储后端 → Asynq队列 → docreader解析 → 分块     提问 → 查询理解 → 并行检索(向量+BM25+图谱+Web)
     → Embedding → 向量/BM25索引 → 富化(摘要/问题        → Rerank+MMR → 融合合并 → 上下文组装
     /图谱/Wiki/多模态) → completed                     → LLM流式生成 → StreamManager → SSE(可续传)
                        │                                              ▲
                        └────── PostgreSQL(ParadeDB) + 可选向量库 ──────┘
```

两条链路在**向量/BM25 索引**处汇合：

- 写路径的"贯穿性数据结构"是 `Knowledge.ParseStatus` 七态状态机 + `pending_subtasks_count` 原子计数
- 读路径的"贯穿性数据结构"是 `ChatManage`（PipelineRequest 不可变配置 + PipelineState 中间态 + PipelineContext 运行时句柄）

---

## 附：进程间通信方式一览

| 链路 | 协议 | 说明 |
|------|------|------|
| 浏览器 → frontend(NGINX) → app | HTTP/HTTPS（REST + SSE） | NGINX 反代 `/api`；聊天走 SSE 流式 |
| app → docreader | gRPC（:50051，TLS/mTLS + Token） | proto 在 `docreader/proto/`；大文件走流式 `ReadStream` |
| app → postgres | PostgreSQL wire（GORM/pgx） | 业务数据 + BM25 + pgvector |
| app ↔ redis | RESP（支持 TLS） | Asynq 队列 / SSE 流管理 / system_settings PubSub / 限流 / per-model 并发闸门 |
| app → neo4j | Bolt（:7687） | GraphRAG 实体/关系存取 |
| app → searxng / 搜索 provider | HTTP | SSRF 白名单校验 |
| app → 向量库/对象存储/LLM | 各自 SDK | Doris 走 MySQL 协议 + Stream Load HTTP |
| app → sandbox | 本地 `docker run` | Agent Skills 代码执行隔离 |
| app ↔ IM 平台 | HTTP webhook / 长连接 SDK | `internal/im/` |
