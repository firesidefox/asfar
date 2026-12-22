# WeKnora 一周学习计划（全景速通 · A+B 混合方案）

> 基于 `docs/learning-path.md`（4-6 周完整路径）压缩而成。
> 目标：一周（每天 4-6 小时，共约 30-40 小时）建立全子系统地图，不深挖任何单点。
> 方法：**请求驱动垂直切片**（每天追踪一条真实用户请求）+ **mini 复刻练习**（每天复刻一个最精华设计，30-100 行）。

---

## 方法论

- **A 主干**：不按文档章节线性推进，而是追 5 条端到端用户旅程：
  1. 一份 PDF 从上传到可检索
  2. 一次提问到流式回答（拆两天）
  3. 一次 Agent 多步任务
  4. 一次 Wiki 蒸馏
  5. 前端/embed/IM 渠道消息流转
- **B 点缀**：每天的练习不是"观察验证"，而是用 Go 复刻当天最精华的设计，
  收集到 `mini-weknora/` 目录，周末拼成一个迷你版。
- **每天节奏**（4-5h）：上午读官方文档建预期（1-1.5h）→ 下午带日志/断点追代码（2h）→ mini 复刻练习（1h）。
- **两个贯穿性数据结构**是防迷路的锚点：
  `ChatManage`（问答状态对象）和 `Knowledge.ParseStatus`（入库 7 态状态机）。

## 环境准备（D1 之前完成，约 0.5-1h）

```bash
cp .env.example .env        # 配置 LLM API Key
docker compose pull && docker compose up -d
open http://localhost       # 上传一份 PDF，观察解析时间线，提问看引用角标
```

- `.env` 中打开 `LLM_DEBUG_LOG=true`（D4 的关键实验依赖它）
- 开发模式：`make dev-app` / `make dev-frontend`（见 `docs/开发指南.md`）
- 准备好 psql 连 ParadeDB（D2 用 SQL 观察状态流转）

---

## 七天安排

### D1 · 整体架构 + 启动链路（地图日）

| | 内容 |
|---|---|
| 读 | `website-docs/02-architecture/01-overview.md` + `docs/architecture-diagrams.md` |
| 追 | `cmd/server/main.go` → `internal/container/container.go`（九阶段 DI 装配，重点第⑥步 Redis 条件分支）→ `internal/router/router.go`（装配顺序即安全语义）→ `internal/router/rbac.go`（fail-closed 守卫矩阵） |
| 练 | 复刻 **TaskEnqueuer 接口 + Redis/内存双实现条件装配**（~50 行，理解 Lite 模式如何一个变量切换运行形态） |
| 验收 | 不看资料画出"三进程两基础设施"图；说清 Lite 模式退化行为和 API Key fail-closed 策略 |

### D2 · 旅程①：一份 PDF 从上传到可检索（入库管线）

| | 内容 |
|---|---|
| 读 | `02-architecture/03-document-pipeline.md` + `05-async-tasks.md` + `docs/CHUNKING.md` |
| 追 | `internal/handler/knowledge.go`（只落库+入队）→ `service/knowledge_create.go` → `service/knowledge_process.go`（五阶段）→ `service/knowledge_post_process.go`（富化扇出）→ `internal/infrastructure/chunker/`（父子分块）→ `docreader/main.py` + 挑 pdf/docx 两个 parser（责任链）→ `repository/retriever/postgres/`（pgvector + BM25 写入） |
| 练 | 复刻 **7 态状态机 + `pending_subtasks_count` 原子计数收敛**骨架（~60 行，含 `context.WithoutCancel` 递减） |
| 验收 | 上传文档后用 SQL 指出 `knowledge`/`chunk` 表每次状态跳变对应的代码位置；说清"子块进索引、父块供回捞"的分工 |

### D3 · 旅程②上半：一次提问到检索完成（RAG 管线 · 检索侧）

| | 内容 |
|---|---|
| 读 | `02-architecture/04-rag-pipeline.md`（全项目最精华文档，精读） |
| 追 | `chat_pipeline/chat_pipeline.go`（Plugin 接口 + 责任链嵌套闭包）→ `session_knowledge_qa.go`（PipelineBuilder 动态组装事件序列）→ `search.go` → `search_parallel.go`（chunk ∥ 图谱 ∥ Web 并发）→ `rerank.go`（720 行：passage 清洗 → 复合打分 0.6+0.3+0.1 → FAQ 加权 → MMR → Wiki boost）→ `knowledgebase_search*.go`（errgroup fan-out + 加权 RRF 融合） |
| 练 | 复刻 **Plugin 接口 + EventManager 责任链**（~80 行，两个插件可前置/后置处理） |
| 验收 | 画出 LOAD_HISTORY → … → FILTER_TOP_K 的事件序列组装图；说清加权 RRF 为什么对分数尺度免疫 |

### D4 · 旅程②下半：融合、生成到流式送达（RAG 管线 · 生成侧）

| | 内容 |
|---|---|
| 读 | `04-rag-pipeline.md` 后半 + `03-features/06-models.md` + `config/prompt_templates/` |
| 追 | `merge.go`（八步融合）→ `into_chat_message.go`（上下文模板渲染）→ `chat_completion_stream.go` → `internal/stream/`（memory vs redis 双实现，append-only + offset）→ `handler/session/qa.go`（SSE 装配、断线续传、跨节点停止）→ `internal/llmreference/` + `llmresource/`（低熵别名，小而精） |
| 练 | 二选一：复刻 **append-only 事件流 + offset 重放**（~60 行）或 **llmreference 低熵别名注册表**（~50 行） |
| 验收 | 开 `LLM_DEBUG_LOG=true` 提问一次，从日志还原整条管线每阶段的输入输出；解释断线重连后消息为什么不丢 |

### D5 · 旅程③：一次 Agent 多步任务

| | 内容 |
|---|---|
| 读 | `03-features/07-agent.md` + `docs/agent-skills.md` + `docs/sandbox-protocol.md` |
| 追 | `internal/agent/think.go → act.go → observe.go → finalize.go`（ReAct 循环）→ `agent/tools/`（内置 + Web 搜索 + DuckDB）→ `internal/mcp/`（含 OAuth）→ `agent/approval/`（危险工具人工审批闸门）→ `internal/sandbox/`（docker run 隔离执行 Skills） |
| 练 | 复刻 **mini ReAct 循环**（LLM 调用 + 工具注册表 + think/act/observe 三段，~100 行） |
| 验收 | 说清一次完整 think→act→observe 循环中消息如何累积；审批闸门在什么条件下拦截、如何恢复执行 |

### D6 · 旅程④⑤：Wiki 蒸馏 + 前端/embed/IM 生态

| | 内容 |
|---|---|
| 读 | `03-features/14-wiki.md` + `05-clients/01-frontend.md` + `03-features/12-im-integration.md` |
| 追 | Wiki：`service/wiki_ingest*.go` + `agent/prompts_wiki.go`（构建在 Agent 引擎之上）；前端：`frontend/src/api/`（按域拆分）→ `composables/useChatStreamHandler`（SSE 消费与事件分发）→ `views/chat/`（Markdown 渲染链 + 引用角标）→ `embed.html` 双入口；扫地图：`internal/im/`、`cli/`（agent-first 设计）、`mcp-server/`（29 工具）、`miniprogram/` |
| 练 | 跑通 `mcp-server/` 用 Claude Desktop 连自己的部署；或 `make dev-frontend` 改一个组件热重载验证 |
| 验收 | 说清 Wiki 如何从原始文档蒸馏出互链知识库（复用哪些 Agent 机制）；前端 SSE 事件如何分发到 UI 状态 |

### D7 · 专题选修 + 全景复盘

| | 内容 |
|---|---|
| 上午 | 从专题表挑 **1-2 个**兴趣方向速览（各 ~1.5h） |
| 下午 | 复盘：不看资料重写总体架构图 + 两条主链路各阶段输入输出，对照 `docs/architecture-diagrams.md` 标盲区 |
| 产出 | ① 学习笔记 ② `mini-weknora/` 练习合集 ③ "二刷深挖问题清单"（一周中没弄懂的问题，留给下次） |

**专题选修表**（沿用 `learning-path.md` 阶段 6）：

| 专题 | 入口 |
|---|---|
| 多检索引擎适配 | `repository/retriever/*` + `container/engine_factory.go` |
| RBAC/多租户/安全 | `docs/RBAC说明.md` + `middleware/auth.go` |
| 知识图谱 GraphRAG | `03-features/09-knowledge-graph.md` + neo4j retriever |
| 可观测性 | `03-features/16-observability.md` + `internal/tracing/langfuse/` |
| Lite/桌面端 | `Makefile` 的 build-lite/package-mac-app + `cmd/desktop` |
| 效果评测 | `03-features/15-evaluation.md` + `dataset/` |

---

## 学习心法

- **以两条主链路为纲**：其余子系统都是挂在链路上的可插拔件；迷路时回到
  `ChatManage` 和 `Knowledge.ParseStatus` 两个数据结构定位自己。
- **文档 → 源码 → 实验三步循环**：先读文档建预期，再进代码验证，解释不了的行为做实验（日志/SQL/断点）。
- **用 Claude Code 当导师**：随时让它 trace 调用链，例如
  "trace POST /knowledge-bases/:id/knowledge/file 到 BatchIndex 的完整调用链"、
  "解释 rerank.go 的复合打分逻辑"。
- **mini 练习重设计不重完备**：每个练习只复刻核心机制（接口 + 状态流转），
  不做错误处理和生产加固；目标是"能向别人讲清为什么这么设计"。
- **全景速通的纪律**：任何单点超过预算时间就记入"二刷问题清单"继续前进，不恋战。

## 成功标准（周末自查）

- [ ] 能不看资料画出三进程两基础设施架构图
- [ ] 能完整讲述一份 PDF 从上传到可检索的每一步（含状态机跳变）
- [ ] 能完整讲述一次提问从 HTTP 到 SSE 流式回答的每个管线阶段
- [ ] 能解释 5 个以上设计亮点"为什么这么设计"（见 `learning-path.md` 第一部分第四节）
- [ ] `mini-weknora/` 里有 ≥4 个可运行的复刻练习
- [ ] 产出一份"二刷深挖问题清单"
