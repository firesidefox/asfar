# 售后机器人 V1.7 隔离回放

用于验证 P0 的收件、会话、模型输入、产品检索和回执。请从 WeKnora 仓库根目录执行。需要仓库指定的 Go 工具链、SQLite 构建环境和 Node.js 18 或以上版本。

## 运行默认样例

```sh
go run -mod=readonly ./cmd/aftersales
```

命令使用独立临时 SQLite 数据库和随机加密密钥，退出时清理。默认通过 [offline.mjs](offline.mjs) 模拟模型的决策，在本机实际调用 MCP 检索。它不读取登录凭据，不发钉钉消息。输入是合成数据，手册和 FAQ 仅供流程验证。

[replay.jsonl](replay.jsonl) 中的五条群消息按序回放。每条输出一行 JSON，`receipt` 表示收件时的状态，`simulated_reply` 表示模拟发送的正文，`simulated_at_ms` 是模拟受理时间。迁移日志写入标准错误。

| 消息 | 预期 |
| --- | --- |
| NSAG 怎么导出诊断日志 | D 组展示示例手册和 FAQ 的审核原文与出处。Wiki 回溯同一手册后合并 |
| 两张设备截图 | 保留图序，追问第一台还是第二台 |
| 引用已受理追问并回复“第二台” | 恢复问题和选中的图 2，重新查询依据 |
| `/clear` | 清空当前群里这位提问人与该机器人的上下文。`/new` 同义 |
| `/stop` | 没有运行任务时提示无任务。执行中停止由并发测试验证 |

### 换数据或检索策略

```sh
go run -mod=readonly ./cmd/aftersales -group B -catalog cmd/aftersales/catalog.json -input cmd/aftersales/replay.jsonl
```

- A 为文档向量和关键词混合检索，B 为 Wiki，C 为 A 加 Wiki，D 为 C 加独立 FAQ。一次运行绑定一个组。默认使用本地词项向量和覆盖率重排，可通过 `retrieval.NewWithModels` 接入 WeKnora 的模型接口。
- [catalog.json](catalog.json) 是产品数组。文档和 Wiki 位于同一绑定，FAQ 单独绑定。启用产品、审核条目并声明适用范围后才允许回答。Wiki 段落必须可追溯到本库有效原文。首期 MCP 只接收 `product_id` 和 `query`，只返回适用于未知版本的通用证据。版本精确匹配和范围排除在检索包内测试，未接入用户现场版本确认。
- `-input -` 从标准输入读取每行一条原始回调 JSON。请使用脱敏样例。企业固定为 `corp`，机器人固定为 `bot`，群 `room` 默认候选为 `nsag`，其余群无默认产品。成员需有 `senderCorpId` 和 `senderStaffId`。只识别合成图代号 `image-1` 和 `image-2`。忽略输入里的 Webhook，绝不按输入下载外部资源。
- 最多处理前四个图位，缺图不重排。服务只接受已脱敏的 PNG 和 JPEG，每张不超过 5 MiB 和 1200 万像素。回放采用一小时的会话图片有效期。图片重编码用于移除元数据，无法自动遮盖图像中的敏感字段。

### 从已有知识库准备草案

```sh
go run -mod=readonly ./cmd/aftersales-draft -db /path/to/offline.sqlite -tenant 42 -kb knowledge-base-id
```

只接受独立、静止且无 WAL 或待恢复日志的 SQLite 副本。命令按租户和库只读查询，输出一个待审核的 `Binding`。人工检查文本脱敏、产品和版本范围、原文修订、Wiki 段落来源与 FAQ 反例后，放进对应产品的 `bindings`，逐条设置 `approved`。不要将整个草案直接标为发布。暂不导入随机多答案 FAQ。不要提交包含客户数据的快照。

## 验证 Codex 适配器

默认回放无需 npm 安装。要测试与 demo 相同的 SDK 和 CLI 0.170.0，可安装当前目录的锁定依赖。集成测试把模型端点指向本机模拟的 Responses 服务，使用虚拟密钥，验证实际工具调用和双图线程续接。没有安装依赖时这两项会显示 `SKIP`。

```sh
npm --prefix cmd/aftersales ci --ignore-scripts --no-audit --no-fund
go test -mod=readonly ./cmd/aftersales -run TestPinnedSDK -v -count=1
go test -mod=readonly ./internal/aftersales/... ./internal/agentruntime/codex ./internal/im ./internal/im/dingtalk ./internal/database ./internal/handler ./cmd/aftersales ./cmd/aftersales-draft
```

只有显式提供 `-sdk` 才会加载指定模块。下面的命令会把模型输入发给实际模型服务并可能产生费用。只使用经批准的脱敏数据、可信的 SDK 文件及专用密钥。在进程环境里设置 `WEKNORA_CODEX_API_KEY` 和 `WEKNORA_CODEX_MODEL` 后执行。

```sh
go run -mod=readonly ./cmd/aftersales -sdk "$PWD/cmd/aftersales/node_modules/@openai/codex-sdk/dist/index.js"
```

## 接入边界与迁移

- `internal/aftersales` 的 `Receive`、`Process`、`Deliver` 分别负责事务收件、领取执行和单次投递。运行时依赖独立密钥、固定的频道绑定和资料快照。多个实例须共享密钥并在产品、知识、回图、模型或策略发生变化时更换快照标识。只有已受理的纯追问才可能续接线程。工具调用之后默认使用干净线程。投递结果未知时不自动重发。
- 回放在临时库建立 `after_sales` 频道及一个当前租户的非内置 `smart-reasoning` 智能体，直接使用显式注入的 Codex 运行时。普通 IM 接口拒绝显式创建售后频道。专用 Stream 回调、Webhook 单次发送和按产品合并值班名单已有独立测试，未在常驻服务中启用或实际通知研发。回图交接用受控字节和模拟接收端验证。
- 发布环境仍需完成产品版本确认、多对象纠错、权威事实核验、实时撤稿、敏感信息处理和留存清理、转研登记与持久化投递。现阶段不发送未核验关键结论或转研指令。
- 仓库新增 SQLite 59–60、PostgreSQL 145–146 迁移。普通频道的用户会话也按频道隔离，无法确定所属频道的旧会话不自动挂到新机器人。迁移前备份，先验证副本，避免新旧服务混用。升级冲突会阻止创建唯一索引。降级前先核查同租户、平台、群、用户、智能体是否存在跨频道的多个有效用户会话，旧索引不能容纳这些记录。回滚收件迁移会删除售后三张表，应先停服并备份，勿直接在业务库回退。
