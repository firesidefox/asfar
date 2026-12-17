# 售后机器人 V1.7 隔离回放

用于验证 P0 的收件、会话和回执，以及 P1 的多产品检索、版本管理和兼容性核验。请从 WeKnora 仓库根目录执行。需要仓库指定的 Go 工具链、SQLite 构建环境和 Node.js 18 或以上版本。

## P1 多产品回放

```sh
go run -mod=readonly ./cmd/aftersales -multi
```

命令独立加载[示例产品档案](multi-products.json)、[审核后的示例资料](multi-catalog.json)和[五条群消息](multi-replay.jsonl)。这些数据仅用于测试，不能用于判断真实产品兼容性。无需向业务库导入产品。

| 回放输入 | 应观察到的行为 |
| --- | --- |
| NSAG 现场 7.0.28、目标 7.0.29.2，CA 现场 5.1.0 | 同一条回复分别给出两组证书登录核验结果。现场有信任链条件，目标有排除报告 |
| 同群其他成员询问 AISG 日志 | 只引用 AISG 资料 |
| NSAG 7.x 与 CA 5.1.0 | 因系列内有例外，只追问 NSAG 补丁号 |
| CA 证书申请、NSAG 7.0.28 诊断日志 | 分别使用 CA 资料和 NSAG 对应版本的说明 |

### 在 WeKnora 维护产品并验证

1. 迁移测试库后，以空间管理员打开「产品中心」(`/platform/products`)。先建 CA，再建 NSAG 和 AISG。填写唯一编码、名称、别名和型号并启用。产品共用售后智能体和工具，群默认产品只参与消歧。
2. 在「版本」维护系列、版本号、构建、分支、变更、发布日期和依据标识。需要源码时，先在「工单与源码」登记仓库，再给每个发布模块填写标签和完整提交 SHA。已发布的版本身份和已有模块快照锁定，历史版本可标为停止维护。
3. 在原有「知识库」维护文档、Wiki 和 FAQ。进入产品的「关联知识库」，选择用途和绑定范围，再在「审核资料」逐项确认内容和适用范围。绑定与条目两个范围都要满足，排除项优先。旧审核页面遇到并发更改会返回 409。解除绑定不删原文，重新绑定须重新审核。绑定中的库受删除保护。
4. Wiki 页需要同时审核本库来源文档。当前审核页只为单段、单来源的页面登记直接引用，其他页面用于导航。FAQ 的答案、相似问、反例或索引策略变更后需重审。不同版本同问异答时，先在标准问中注明版本，再分别设定范围。
5. 在「兼容关系」从使用方登记对端、用途、两端范围、验证日期、依据和条件。客户端证书登录用 `client_certificate_login`，HTTPS 用 `https`。在「检索测试」切换版本和 A–D 组，核对资料与各路结果。兼容核验单独选两端角色，不能将反向关系、普通 FAQ 或 Wiki 排名当作验证报告。

后台接口位于 `/api/v1/support/products`。产品列表和详情使用 GET，新增使用 POST，更新使用带当前 `revision` 的 PUT。产品下的 `/:id/review` 使用 POST 读取审核清单、PUT 提交完整选择。空数组表示撤回该绑定的全部已审核条目。`/:id/search` 和 `/:id/compatibility` 使用 POST 验证当前配置。

**导入售后 FAQ 时**，已绑定产品的库会在提交和后台处理时检查标准问、相似问和旧答案。追加遇到同问异答、替换会删除旧条目时，整批阻止并提示冲突。保留原条目、仅增加带版本限定的新问题时，旧条目保留原 ID。未绑定产品的库沿用原生导入流程。

### 从产品中心的离线副本回放

```sh
go run -mod=readonly ./cmd/aftersales -center-db /path/to/offline.sqlite -tenant 42 -group D -input cmd/aftersales/multi-replay.jsonl
```

只使用已完成迁移、不再写入、无 WAL 和恢复日志的独立 SQLite 副本。将 42 换成实际测试租户。该模式不指定群默认产品，也不加载示例产品和资料。可用 `-input -` 从标准输入读取脱敏消息。自备 JSON 档案和资料时另用 `-products`、`-catalog`，不能与 `-center-db` 混用。

回放使用本地决策脚本和实际的回环 MCP。脚本中的证书登录示例专门针对 NSAG 和 CA。服务端按来源、设备和角色核验版本，发布目录不证明现场安装。明确补充版本号时只更新被追问的一端。纠正如“刚才 NSAG 目标版本说错了，是 7.0.28”会在干净线程重查原用途。多个设备存在歧义时需先确认对象。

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
- [catalog.json](catalog.json) 是产品知识快照数组。文档和 Wiki 位于同一绑定，FAQ 单独绑定。未提供产品档案时保留 P0 通用检索。启用 P1 产品档案后，同一套工具按对象、版本角色和已审核范围执行。未知版本只使用通用资料。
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

### 隔离比较手册全文与审核摘录

用同一份离线产品中心副本、同一租户、相同输入回放两次。第一轮省略 `-manual`，只使用已发布资料。第二轮显式指定一个启用产品和它已绑定的通用答疑文档库。手册模式仅允许 D 组，读取该库草稿中的文档正文，可能包含未发布内容。它不会更改发布记录、常驻进程或群配置。

以下示例使用腾讯 Token Plan。先在进程环境中设置 `WEKNORA_CODEX_MODEL`、`WEKNORA_CODEX_API_KEY`。只有允许向所选模型发送问题、图片及检出资料时才运行。

```sh
go run -mod=readonly ./cmd/aftersales \
  -center-db /path/to/offline.sqlite -tenant 42 -group D \
  -manual nsag:knowledge-base-id -input /path/to/questions.jsonl \
  -provider tencent-token-plan \
  -sdk "$PWD/cmd/aftersales/node_modules/@openai/codex-sdk/dist/index.js"
```

- 在单产品的 `room` 群里，服务会预取最多 6 个段落。检索按中文双字、技术标识和标题进行 BM25 排序，再用倒数排名融合不同查询。模型可通过产品知识工具继续检索。最近 10 分钟内同一会话的至多 3 条用户消息只帮助理解续问，不确认版本或授权转研。
- 需要交付资料链接时，附加 `-manual-links /path/to/resources.json`。文件为人工核对的数组，例如 `[{"title":"部署手册","text":"部署前提和验证流程","url":"https://docs.example.org/install"}]`。检索仅提供标题、说明和引用编号。服务按被引用的条目补上地址，不访问这些网址。
- 检索按文档标识区分同名文件，命中后补充同文档的相邻片段。若整篇和逐段脱敏的结果不一致，回放将跳过这篇文档。Git 同步只处理变更过的文件，验证新脱敏逻辑时请从同一提交重建独立副本。
- 片段返回 `document_id` 时，模型可用 `read_document` 和这个编号续读同一文档，方向为 `previous` 或 `next`。模型不能指定文件路径，续读不能跨过过滤掉的内容。文档编号只供续读，答复仍用本轮的 `evidence_id`。跨产品兼容结论须通过兼容性工具核验。
- 回放在收到手册答复后核对本轮引用、敏感信息及版本承诺。校验不能保证所有说明都与原文相符，仍要核验操作条件和结论。未使用工具或只查询手册和工单时，结构化回答出错至多再组织一次，使用新线程且关闭工具。转研等业务动作不会重放。腾讯手册模式固定推理档位为 `none`，与其他设置比较时应单列这一变量。

### 在隔离副本里按文件查证

已有 `-manual` 的命令可再加上以下参数。Git 目录必须在本机，提交号须为完整的 40 位 SHA。首次构建索引需要核对各篇文档及分块的指纹。

```sh
-manual-git /path/to/knowledge.git \
-manual-commit "$COMMIT" \
-manual-links /path/to/resources.json
```

- 文件工具只在当前产品中心唯一的启用产品与群默认产品相同、绑定库覆盖所选设备版本时开放。普通回放使用 `room` 群。每次调用在预先构建的只读内存索引中执行。模型不接触本机路径、Git 凭据或命令行。
- 文件索引只收录与该租户、知识库、路径及 Git 对象一致的启用正文。根目录的 AGENTS.md、README.md、技能说明及其文本参考来自同一提交，仅用于指导查找，不能证明产品行为。原有产品知识工具仍按产品中心绑定的资料范围运行。手册全文可能含未经逐段审核的内容。
- `search_files` 搜索关键词，`list_files` 浏览目录，`read_file` 从指定行阅读正文并取得本轮的证据编号。单次读取上限为 200 行、12,000 个字符。文件查证模式的单次处理时限为 6 分钟。转研和兼容性核验继续使用原有工具和结构化决议。
- 普通正文末行附 `SOURCES: H1,H2`。编号仅在当前轮内有效。经核对的链接用 `[[L1]]` 等标记代替，必须引用实际读取了对应标记的正文或资料目录。服务端核对后恢复链接。目录单独作为证据时只交付条目标题与网址。
- 文件模式允许在只读产品目录、版本或 Wiki 查询后，基于本轮已读的手册正文重新整理一次未通过校验的回答。重写使用新线程且关闭工具。源码定位、兼容性核验和转研不走这条路径。
- 同一群内同一提问人的最近消息及上一次已送达的指引可以帮助理解续问。更换提问人、产品或资料快照后不复用这些指引。多题回放应给每个独立用例设置不同的模拟提问人，同题各轮保持一致。

## 接入边界与迁移

- `internal/aftersales` 的 `Receive`、`Process`、`Deliver` 分别负责事务收件、领取执行和单次投递。运行时依赖独立密钥、固定的频道绑定和资料快照。多个实例须共享密钥并在产品、知识、回图、模型或策略发生变化时更换快照标识。只有已受理的纯追问才可能续接线程。工具调用之后默认使用干净线程。投递结果未知时不自动重发。
- 回放在临时库建立 `after_sales` 频道及一个当前租户的非内置 `smart-reasoning` 智能体，直接使用显式注入的 Codex 运行时。普通 IM 接口拒绝显式创建售后频道。回放不向真实群发信，回图交接用受控字节和模拟接收端验证。真实群试点、排班和转研处置见 [P2 钉钉售后专用进程](../aftersales-bot/README.md)。
- P1 新增 SQLite 61、PostgreSQL 147 迁移，保存产品历史、当前绑定及资料审核记录。回滚会删除这些记录。产品中心模式按租户重读原生资料并核对快照，在工具读取前后、生成答复后和投递前拦截失效内容。该方案适合小规模验证，尚未进行生产规模压测。
- `Config.ImageText`、`ReadSource`、`ReadIssues` 是可信适配入口。回放不访问真实 OCR、代码或工单系统。源码仅按唯一现场发布和模块的已登记 SHA 读取。工单适配器必须限定项目与版本，并且只返回脱敏结果。正式接入还需验证真实数据的脱敏、索引同步、外部模型、留存清理和转研投递。
- 仓库新增 SQLite 59–60、PostgreSQL 145–146 迁移。普通频道的用户会话也按频道隔离，无法确定所属频道的旧会话不自动挂到新机器人。迁移前备份，先验证副本，避免新旧服务混用。升级冲突会阻止创建唯一索引。降级前先核查同租户、平台、群、用户、智能体是否存在跨频道的多个有效用户会话，旧索引不能容纳这些记录。回滚收件迁移会删除售后三张表，应先停服并备份，勿直接在业务库回退。
